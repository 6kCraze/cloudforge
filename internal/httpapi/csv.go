package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/6kCraze/cloudforge/internal/csvjobs"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func (a *API) createCSVJob(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Idempotency-Key")) != 1 || len(r.Header.Values("X-Required-Columns")) > 1 {
		writeError(w, 400, "invalid_request", "provide one Idempotency-Key and at most one X-Required-Columns header", "")
		return
	}
	if media := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); media != "text/csv" {
		writeError(w, 415, "unsupported_media_type", "send a text/csv body", "Content-Type")
		return
	}
	if r.Header.Get("Content-Encoding") != "" {
		writeError(w, 415, "unsupported_encoding", "send uncompressed CSV", "")
		return
	}
	var required []string
	if raw := r.Header.Get("X-Required-Columns"); raw != "" {
		required = strings.Split(raw, ",")
	}
	job, replay, err := a.csv.Accept(r.Context(), r.Header.Get("Idempotency-Key"), http.MaxBytesReader(w, r.Body, csvjobs.MaxInputBytes), required)
	if err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "csv_too_large", "CSV source exceeds 1 MiB", "")
		case errors.Is(err, csvjobs.ErrInvalid):
			writeError(w, 400, "invalid_csv", err.Error(), "")
		case errors.Is(err, csvjobs.ErrConflict):
			writeError(w, 409, "idempotency_conflict", err.Error(), "")
		case errors.Is(err, csvjobs.ErrFull):
			writeError(w, 507, "storage_full", "CSV storage reservation is full", "")
		default:
			a.logger.Error("CSV job acceptance failed", "error", err)
			writeError(w, 500, "internal_error", "CSV acceptance could not be confirmed; check the same key before retrying", "")
		}
		return
	}
	status := http.StatusCreated
	if replay {
		status = http.StatusOK
	}
	w.Header().Set("Location", "/v1/jobs/"+job.ID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"id": job.ID, "status": job.Status, "normalized_url": "/v1/jobs/" + job.ID + "/csv/normalized", "errors_url": "/v1/jobs/" + job.ID + "/csv/errors"})
}

func (a *API) downloadCSVOutput(w http.ResponseWriter, r *http.Request) {
	id, kind := r.PathValue("id"), r.PathValue("kind")
	u, err := uuid.Parse(id)
	if err != nil || u.String() != id {
		writeError(w, 400, "invalid_job_id", "job ID must be a canonical UUID", "id")
		return
	}
	if kind != "normalized" && kind != "errors" {
		writeError(w, 404, "output_not_found", "unknown CSV output", "")
		return
	}
	job, err := a.jobs.Get(r.Context(), id)
	if errors.Is(err, jobs.ErrNotFound) {
		writeError(w, 404, "job_not_found", "job was not found", "")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "unable to retrieve job", "")
		return
	}
	if job.Type != jobs.TypeCSVValidate {
		writeError(w, 404, "output_not_found", "job has no CSV output", "")
		return
	}
	if job.Status != jobs.StatusSucceeded {
		writeError(w, 409, "job_not_succeeded", "output requires a succeeded job", "")
		return
	}
	var result csvjobs.Result
	if json.Unmarshal(job.Result, &result) != nil || job.AttemptID == nil || result.OutputID != id || result.AttemptID != *job.AttemptID || result.RowsTotal != result.RowsValid+result.RowsInvalid || result.RowsTotal < 0 || result.RowsTotal > csvjobs.MaxRows {
		writeError(w, 409, "incomplete_result", "invalid winning CSV metadata", "")
		return
	}
	file, err := a.csv.OpenOutput(id, result.AttemptID, kind)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, 404, "output_missing", "CSV output file is missing", "")
		return
	}
	if err != nil {
		writeError(w, 500, "storage_error", "unable to open CSV output", "")
		return
	}
	defer file.Close()
	wantBytes, wantHash := result.NormalizedBytes, result.NormalizedSHA
	if kind == "errors" {
		wantBytes, wantHash = result.ErrorsBytes, result.ErrorsSHA
	}
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != wantBytes || wantBytes < 1 || wantBytes > csvjobs.MaxOutputBytes || len(wantHash) != 64 {
		writeError(w, 409, "incomplete_output", "CSV output metadata does not match", "")
		return
	}
	h := sha256.New()
	if _, err = io.Copy(h, io.LimitReader(file, csvjobs.MaxOutputBytes+1)); err != nil || hex.EncodeToString(h.Sum(nil)) != wantHash {
		writeError(w, 409, "incomplete_output", "CSV output checksum does not match", "")
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		writeError(w, 500, "storage_error", "unable to read CSV output", "")
		return
	}
	name := kind + "-" + id + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	http.ServeContent(w, r, name, stat.ModTime(), file)
}
