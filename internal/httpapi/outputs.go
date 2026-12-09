package httpapi

import (
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"os"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func (a *API) downloadImageOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		writeError(w, 400, "invalid_job_id", "job ID must be a canonical UUID", "id")
		return
	}
	job, err := a.jobs.Get(r.Context(), id)
	if errors.Is(err, jobs.ErrNotFound) {
		writeError(w, 404, "job_not_found", "job was not found", "")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "unable to retrieve output", "")
		return
	}
	if job.Type == jobs.TypeImageThumbnail {
		a.downloadThumbnail(w, r)
		return
	}
	if !jobs.IsImageOperation(job.Type) {
		writeError(w, 404, "output_not_available", "job has no image output", "")
		return
	}
	if job.Status != jobs.StatusSucceeded {
		writeError(w, 409, "job_not_succeeded", "output requires a succeeded job", "")
		return
	}
	var result jobs.ImageResult
	if json.Unmarshal(job.Result, &result) != nil || jobs.ValidateImageResult(job, result) != nil {
		writeError(w, 409, "incomplete_result", "invalid winning output metadata", "")
		return
	}
	file, err := a.images.OpenImageOutput(job.ID, result.AttemptID, result.OutputRef)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, 404, "output_missing", "output file was not found", "")
		return
	}
	if err != nil {
		writeError(w, 500, "storage_error", "unable to open output", "")
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != result.Bytes {
		writeError(w, 409, "incomplete_output", "output file size does not match", "")
		return
	}
	cfg, format, err := image.DecodeConfig(io.LimitReader(file, jobs.ImageOutputLimit(job.Type)+1))
	if err != nil || format != result.Format || cfg.Width != result.Width || cfg.Height != result.Height {
		writeError(w, 409, "incomplete_output", "output metadata does not match", "")
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		writeError(w, 500, "storage_error", "unable to read output", "")
		return
	}
	if _, actual, err := image.Decode(io.LimitReader(file, jobs.ImageOutputLimit(job.Type)+1)); err != nil || actual != result.Format {
		writeError(w, 409, "incomplete_output", "output does not decode completely", "")
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		writeError(w, 500, "storage_error", "unable to read output", "")
		return
	}
	ext := "png"
	if result.Format == "jpeg" {
		ext = "jpg"
	}
	name := "output-" + job.ID + "." + ext
	w.Header().Set("Content-Type", result.MIMEType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, stat.ModTime(), file)
}
