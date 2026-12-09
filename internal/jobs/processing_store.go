package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ProcessingBatchStore interface {
	CreateProcessingBatch(context.Context, string, ProcessingManifest) (ProcessingBatch, bool, error)
	GetProcessingBatch(context.Context, string) (ProcessingBatch, error)
	GetProcessingItem(context.Context, string, string) (ProcessingItem, error)
	ListProcessingItems(context.Context, string, int, string) (ProcessingItemsPage, error)
	AcceptProcessingItem(context.Context, string, string, ProcessingContent) (ProcessingItem, bool, error)
	RejectProcessingItem(context.Context, string, string, string) error
	SealProcessingBatch(context.Context, string) (ProcessingBatch, error)
}

func (s *Service) ProcessingStore() ProcessingBatchStore {
	v, _ := s.store.(ProcessingBatchStore)
	return v
}
func (s *Service) ImageAdmission() func(context.Context) (map[string]string, func(), error) {
	v, ok := s.store.(interface {
		AcquireImageAdmission(context.Context) (map[string]string, func(), error)
	})
	if !ok {
		return nil
	}
	return v.AcquireImageAdmission
}

func (s *Store) CreateProcessingBatch(ctx context.Context, key string, m ProcessingManifest) (ProcessingBatch, bool, error) {
	m, digest, err := ValidateProcessingManifest(key, m)
	if err != nil {
		return ProcessingBatch{}, false, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProcessingBatch{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	id := uuid.NewString()
	var inserted string
	err = tx.QueryRow(ctx, `INSERT INTO cloudforge.processing_batches (id,idempotency_key,manifest_sha256,operation,options,expected_items)
        VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (idempotency_key) DO NOTHING RETURNING id::text`, id, key, digest, m.Operation, m.Options, len(m.Items)).Scan(&inserted)
	replay := errors.Is(err, pgx.ErrNoRows)
	if replay {
		var existing string
		if err = tx.QueryRow(ctx, `SELECT id::text,manifest_sha256 FROM cloudforge.processing_batches WHERE idempotency_key=$1`, key).Scan(&id, &existing); err != nil {
			return ProcessingBatch{}, false, err
		}
		if existing != digest {
			return ProcessingBatch{}, false, ErrProcessingConflict
		}
	} else if err != nil {
		return ProcessingBatch{}, false, err
	} else {
		for position, item := range m.Items {
			_, err = tx.Exec(ctx, `INSERT INTO cloudforge.processing_batch_items (batch_id,item_id,position,original_name,input_id) VALUES ($1,$2,$3,$4,$5)`, id, item.ID, position, item.Name, uuid.NewString())
			if err != nil {
				return ProcessingBatch{}, false, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return ProcessingBatch{}, false, fmt.Errorf("create processing manifest (retry same key): %w", err)
	}
	batch, err := s.GetProcessingBatch(ctx, id)
	return batch, replay, err
}

func (s *Store) GetProcessingBatch(ctx context.Context, id string) (ProcessingBatch, error) {
	var b ProcessingBatch
	err := s.pool.QueryRow(ctx, `SELECT b.id::text,b.operation,b.options,b.created_at,b.sealed_at,b.submission_state,b.expected_items,
        count(*) FILTER (WHERE i.state='accepted'),count(*) FILTER (WHERE i.state='rejected'),count(*) FILTER (WHERE i.state='missing'),
        count(*) FILTER (WHERE j.status='queued'),count(*) FILTER (WHERE j.status='running'),count(*) FILTER (WHERE j.status='retry_wait'),
        count(*) FILTER (WHERE j.status='succeeded'),count(*) FILTER (WHERE j.status='failed')
        FROM cloudforge.processing_batches b JOIN cloudforge.processing_batch_items i ON i.batch_id=b.id
        LEFT JOIN cloudforge.jobs j ON j.id=i.job_id WHERE b.id=$1 GROUP BY b.id`, id).Scan(&b.ID, &b.Operation, &b.Options, &b.CreatedAt, &b.SealedAt, &b.SubmissionState, &b.Expected, &b.Accepted, &b.Rejected, &b.Missing, &b.Queued, &b.Running, &b.RetryWait, &b.Succeeded, &b.Failed)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrNotFound
	}
	if err == nil {
		b.summarize()
	}
	return b, err
}

const processingItemColumns = `i.item_id::text,i.position,i.original_name,i.state,i.rejection_code,i.input_id::text,i.content_sha256,i.job_id::text,
    j.status,j.attempt_count,j.error_code,i.format,i.bytes,i.width,i.height,i.accepted_at,b.submission_state,b.operation,b.options,j.result`

func scanProcessingItem(row rowScanner) (ProcessingItem, error) {
	var i ProcessingItem
	var result json.RawMessage
	err := row.Scan(&i.ID, &i.Position, &i.Name, &i.State, &i.RejectionCode, &i.InputID, &i.SHA256, &i.JobID, &i.JobStatus, &i.AttemptCount, &i.ErrorCode, &i.Format, &i.Bytes, &i.Width, &i.Height, &i.AcceptedAt, &i.SubmissionState, &i.Operation, &i.Options, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return i, ErrNotFound
	}
	if err == nil && i.JobStatus != nil && *i.JobStatus == StatusSucceeded {
		var output ProcessingOutput
		if json.Unmarshal(result, &output) == nil && output.Width > 0 && output.Height > 0 && output.Bytes > 0 && (output.Format == "jpeg" || output.Format == "png") {
			i.Output = &output
		}
		i.OutputURL = "/v1/jobs/" + *i.JobID + "/thumbnail"
		if i.Operation != TypeImageThumbnail {
			i.OutputURL = "/v1/jobs/" + *i.JobID + "/output"
		}
	}
	return i, err
}
func (s *Store) GetProcessingItem(ctx context.Context, batchID, itemID string) (ProcessingItem, error) {
	return scanProcessingItem(s.pool.QueryRow(ctx, `SELECT `+processingItemColumns+` FROM cloudforge.processing_batch_items i
        JOIN cloudforge.processing_batches b ON b.id=i.batch_id LEFT JOIN cloudforge.jobs j ON j.id=i.job_id WHERE i.batch_id=$1 AND i.item_id=$2`, batchID, itemID))
}
func (s *Store) ListProcessingItems(ctx context.Context, id string, limit int, after string) (ProcessingItemsPage, error) {
	page := ProcessingItemsPage{Items: []ProcessingItem{}}
	if limit < 1 || limit > MaxProcessingItems {
		return page, &ValidationError{Field: "limit", Message: "limit must be between 1 and 25"}
	}
	position, err := ParseProcessingCursor(id, after)
	if err != nil {
		return page, err
	}
	if _, err = s.GetProcessingBatch(ctx, id); err != nil {
		return page, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+processingItemColumns+` FROM cloudforge.processing_batch_items i
        JOIN cloudforge.processing_batches b ON b.id=i.batch_id LEFT JOIN cloudforge.jobs j ON j.id=i.job_id
        WHERE i.batch_id=$1 AND i.position>$2 ORDER BY i.position LIMIT $3`, id, position, limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		item, e := scanProcessingItem(rows)
		if e != nil {
			return page, e
		}
		page.Items = append(page.Items, item)
	}
	if err = rows.Err(); err != nil {
		return page, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.Next = processingCursor(id, page.Items[limit-1].Position)
	}
	return page, nil
}

func lockProcessingBatch(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var state string
	err := tx.QueryRow(ctx, `SELECT submission_state FROM cloudforge.processing_batches WHERE id=$1 FOR UPDATE`, id).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return state, err
}
func (s *Store) AcceptProcessingItem(ctx context.Context, batchID, itemID string, c ProcessingContent) (ProcessingItem, bool, error) {
	if err := validateProcessingContent(c); err != nil {
		return ProcessingItem{}, false, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProcessingItem{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	state, err := lockProcessingBatch(ctx, tx, batchID)
	if err != nil {
		return ProcessingItem{}, false, err
	}
	item, err := scanProcessingItem(tx.QueryRow(ctx, `SELECT `+processingItemColumns+` FROM cloudforge.processing_batch_items i
        JOIN cloudforge.processing_batches b ON b.id=i.batch_id LEFT JOIN cloudforge.jobs j ON j.id=i.job_id
        WHERE i.batch_id=$1 AND i.item_id=$2 FOR UPDATE OF i`, batchID, itemID))
	if err != nil {
		return item, false, err
	}
	if item.InputID != c.InputID {
		return item, false, ErrProcessingConflict
	}
	if item.State == "accepted" {
		if *item.SHA256 != c.SHA256 {
			return item, false, ErrProcessingConflict
		}
		return item, true, nil
	}
	if state == "sealed" {
		return item, false, ErrProcessingSealed
	}
	var payload any = ThumbnailPayload{InputID: c.InputID}
	if item.Operation != TypeImageThumbnail {
		if _, err := NormalizeImageOptions(item.Operation, item.Options); err != nil {
			return item, false, err
		}
		payload = ImagePayload{InputID: c.InputID, InputWidth: c.Width, InputHeight: c.Height, Options: json.RawMessage(item.Options)}
	}
	job, err := insertJob(ctx, tx, item.Operation, payload)
	if err != nil {
		return item, false, err
	}
	_, err = tx.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET state='accepted',rejection_code=NULL,job_id=$3,content_sha256=$4,
        format=$5,bytes=$6,width=$7,height=$8,accepted_at=clock_timestamp() WHERE batch_id=$1 AND item_id=$2`, batchID, itemID, job.ID, c.SHA256, c.Format, c.Bytes, c.Width, c.Height)
	if err != nil {
		return item, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		if commitOutcomeUncertain(err) {
			return item, false, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
		}
		return item, false, err
	}
	item, err = s.GetProcessingItem(ctx, batchID, itemID)
	return item, false, err
}
func (s *Store) RejectProcessingItem(ctx context.Context, batchID, itemID, code string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	state, err := lockProcessingBatch(ctx, tx, batchID)
	if err != nil {
		return err
	}
	if state == "sealed" {
		return ErrProcessingSealed
	}
	_, err = tx.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET state='rejected',rejection_code=$3
        WHERE batch_id=$1 AND item_id=$2 AND state <> 'accepted'`, batchID, itemID, code)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *Store) SealProcessingBatch(ctx context.Context, id string) (ProcessingBatch, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProcessingBatch{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	state, err := lockProcessingBatch(ctx, tx, id)
	if err != nil {
		return ProcessingBatch{}, err
	}
	if state != "sealed" {
		var missing int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM cloudforge.processing_batch_items WHERE batch_id=$1 AND state <> 'accepted'`, id).Scan(&missing); err != nil {
			return ProcessingBatch{}, err
		}
		if missing > 0 {
			return ProcessingBatch{}, ErrProcessingIncomplete
		}
		if _, err = tx.Exec(ctx, `UPDATE cloudforge.processing_batches SET submission_state='sealed',sealed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
			return ProcessingBatch{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return ProcessingBatch{}, err
	}
	return s.GetProcessingBatch(ctx, id)
}

// A session lock coordinates image admission across API instances using the
// same database/storage root. No transaction spans upload/network/decode work.
// A dead backend releases the lock automatically. All error paths discard a
// connection whose lock state could be uncertain rather than pooling it.
func (s *Store) AcquireImageAdmission(ctx context.Context) (map[string]string, func(), error) {
	const lockKey int64 = 0x4346494d414745
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err = conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		discardAdmissionConnection(conn)
		return nil, nil, err
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var unlocked bool
			if e := conn.QueryRow(cleanup, `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&unlocked); e != nil || !unlocked {
				discardAdmissionConnection(conn)
			} else {
				conn.Release()
			}
		})
	}
	// Only recorded attempt generations may consume an output reservation.
	// Files bearing an unknown generation remain fully charged as orphan bytes.
	rows, err := conn.Query(ctx, `SELECT j.id::text,coalesce(j.payload->>'input_id',''),j.type,a.attempt_id::text
		FROM cloudforge.jobs j LEFT JOIN cloudforge.job_attempts a ON a.job_id=j.id WHERE j.type LIKE 'image.%'`)
	if err != nil {
		release()
		return nil, nil, err
	}
	inputs := map[string]string{}
	for rows.Next() {
		var jobID, inputID, kind string
		var attemptID *string
		if err = rows.Scan(&jobID, &inputID, &kind, &attemptID); err != nil {
			break
		}
		inputs[jobID] = inputID
		limit := strconv.FormatInt(ImageOutputLimit(kind), 10)
		inputs["job-limit:"+jobID] = limit
		if attemptID != nil {
			inputs["attempt:"+jobID+"/"+*attemptID] = inputID
			inputs["stage:"+inputID+"/"+*attemptID] = inputID
			inputs["attempt-limit:"+jobID+"/"+*attemptID] = limit
			inputs["stage-limit:"+inputID+"/"+*attemptID] = limit
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		release()
		return nil, nil, err
	}
	// A finalized-but-uncommitted Studio input already has a durable manifest
	// operation. Retain its larger allowance even if no job exists yet. Legacy
	// development databases at migration 7 still support the original endpoints.
	var hasManifest bool
	if err = conn.QueryRow(ctx, `SELECT to_regclass('cloudforge.processing_batch_items') IS NOT NULL`).Scan(&hasManifest); err != nil {
		release()
		return nil, nil, err
	}
	if hasManifest {
		rows, err = conn.Query(ctx, `SELECT i.input_id::text,b.operation FROM cloudforge.processing_batch_items i JOIN cloudforge.processing_batches b ON b.id=i.batch_id`)
		if err != nil {
			release()
			return nil, nil, err
		}
		for rows.Next() {
			var inputID, kind string
			if err = rows.Scan(&inputID, &kind); err != nil {
				break
			}
			inputs["input-limit:"+inputID] = strconv.FormatInt(ImageOutputLimit(kind), 10)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			release()
			return nil, nil, err
		}
	}
	return inputs, release, nil
}
func discardAdmissionConnection(conn *pgxpool.Conn) {
	raw := conn.Hijack()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = raw.Close(ctx)
}
