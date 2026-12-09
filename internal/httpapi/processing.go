package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/6kCraze/cloudforge/internal/images"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func (a *API) processingError(w http.ResponseWriter, err error) {
	var validation *jobs.ValidationError
	switch {
	case errors.As(err, &validation):
		writeError(w, 400, "invalid_request", validation.Message, validation.Field)
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, 404, "processing_batch_or_item_not_found", "batch or item was not found", "")
	case errors.Is(err, jobs.ErrProcessingConflict), errors.Is(err, images.ErrInputConflict):
		writeError(w, 409, "content_or_manifest_conflict", "the key or item already identifies different content", "")
	case errors.Is(err, jobs.ErrProcessingSealed):
		writeError(w, 409, "batch_sealed", "the batch is already sealed", "")
	case errors.Is(err, jobs.ErrProcessingIncomplete):
		writeError(w, 409, "batch_incomplete", "upload every manifest item before sealing", "")
	default:
		a.logger.Error("processing batch operation failed", "error", err)
		writeError(w, 500, "processing_batch_error", "outcome could not be confirmed; retrieve the batch and retry the same key or item", "")
	}
}
func processingIDs(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	batchID, itemID := r.PathValue("batch_id"), r.PathValue("item_id")
	for _, id := range []string{batchID, itemID} {
		if id == "" {
			continue
		}
		u, err := uuid.Parse(id)
		if err != nil || u.String() != id {
			writeError(w, 400, "invalid_identifier", "use canonical UUIDs", "")
			return "", "", false
		}
	}
	return batchID, itemID, true
}
func (a *API) createProcessingBatch(w http.ResponseWriter, r *http.Request) {
	var manifest jobs.ProcessingManifest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		writeError(w, 400, "invalid_manifest", "send one bounded JSON manifest", "")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, 400, "invalid_manifest", "send one JSON object", "")
		return
	}
	if len(r.Header.Values("Idempotency-Key")) != 1 {
		writeError(w, 400, "invalid_request", "provide one Idempotency-Key header", "Idempotency-Key")
		return
	}
	batch, replay, err := a.processing.CreateProcessingBatch(r.Context(), r.Header.Get("Idempotency-Key"), manifest)
	if err != nil {
		a.processingError(w, err)
		return
	}
	w.Header().Set("Location", "/v1/processing-batches/"+batch.ID)
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusCreated
	if replay {
		status = http.StatusOK
	}
	writeJSON(w, status, batch)
}
func (a *API) getProcessingBatch(w http.ResponseWriter, r *http.Request) {
	id, _, ok := processingIDs(w, r)
	if !ok {
		return
	}
	batch, err := a.processing.GetProcessingBatch(r.Context(), id)
	if err != nil {
		a.processingError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, batch)
}
func (a *API) listProcessingItems(w http.ResponseWriter, r *http.Request) {
	id, _, ok := processingIDs(w, r)
	if !ok {
		return
	}
	limit := 20
	query := r.URL.Query()
	for key, values := range query {
		if (key != "limit" && key != "after") || len(values) != 1 {
			writeError(w, 400, "invalid_pagination", "use one limit and one optional after cursor", "")
			return
		}
	}
	if value, exists := query["limit"]; exists {
		n, err := strconv.Atoi(value[0])
		if err != nil {
			writeError(w, 400, "invalid_pagination", "limit must be an integer", "limit")
			return
		}
		limit = n
	}
	page, err := a.processing.ListProcessingItems(r.Context(), id, limit, query.Get("after"))
	if err != nil {
		a.processingError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, page)
}
func (a *API) sealProcessingBatch(w http.ResponseWriter, r *http.Request) {
	id, _, ok := processingIDs(w, r)
	if !ok {
		return
	}
	batch, err := a.processing.SealProcessingBatch(r.Context(), id)
	if err != nil {
		a.processingError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, batch)
}
func (a *API) rejectProcessingUpload(r *http.Request, batchID, itemID, code string) {
	// An invalid request must never downgrade a concurrently accepted item.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	if err := a.processing.RejectProcessingItem(ctx, batchID, itemID, code); err != nil && !errors.Is(err, jobs.ErrProcessingSealed) {
		a.logger.Error("unable to record upload rejection", "batch_id", batchID, "item_id", itemID, "error", err)
	}
}
func (a *API) uploadProcessingItem(w http.ResponseWriter, r *http.Request) {
	batchID, itemID, ok := processingIDs(w, r)
	if !ok {
		return
	}
	item, err := a.processing.GetProcessingItem(r.Context(), batchID, itemID)
	if err != nil {
		a.processingError(w, err)
		return
	}
	if item.State != "accepted" && item.SubmissionState == "sealed" {
		a.processingError(w, jobs.ErrProcessingSealed)
		return
	}
	if r.ContentLength > images.MaxInputBytes {
		a.rejectProcessingUpload(r, batchID, itemID, "image_too_large")
		a.writeUploadError(w, images.ErrTooLarge)
		return
	}
	digest := ""
	if item.SHA256 != nil {
		digest = *item.SHA256
	}
	r.Body = http.MaxBytesReader(w, r.Body, images.MaxInputBytes)
	input, err := a.images.SaveProcessingInput(r.Context(), r.Body, item.InputID, digest, item.Operation)
	if err != nil {
		if errors.Is(err, images.ErrInputConflict) {
			a.processingError(w, err)
			return
		}
		var maxBody *http.MaxBytesError
		code := ""
		switch {
		case errors.Is(err, images.ErrTooLarge), errors.As(err, &maxBody):
			code = "image_too_large"
		case errors.Is(err, images.ErrDimensions):
			code = "image_dimensions"
		case errors.Is(err, images.ErrUnsupported):
			code = "unsupported_image"
		case errors.Is(err, images.ErrInvalid), errors.Is(err, io.ErrUnexpectedEOF):
			code = "invalid_image"
		}
		if code != "" {
			a.rejectProcessingUpload(r, batchID, itemID, code)
		}
		a.writeUploadError(w, err)
		return
	}
	// The file is immutable and finalized before the short row-locked commit.
	// Any failure retains it: a replay can reconcile it without another job.
	item, replay, err := a.processing.AcceptProcessingItem(r.Context(), batchID, itemID, jobs.ProcessingContent{
		InputID: input.ID, SHA256: input.SHA256, Format: input.Format, Bytes: input.Bytes, Width: input.Width, Height: input.Height,
	})
	if err != nil {
		a.processingError(w, err)
		return
	}
	w.Header().Set("Location", "/v1/processing-batches/"+batchID+"/items")
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusAccepted
	if replay {
		status = http.StatusOK
	}
	writeJSON(w, status, item)
}
