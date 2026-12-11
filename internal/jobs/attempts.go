package jobs

import (
	"context"
	"fmt"
	"time"
)

// Attempt is persisted worker history, including retries and lease expiry.
type Attempt struct {
	AttemptID       string     `json:"attempt_id"`
	AttemptNumber   int16      `json:"attempt_number"`
	WorkerID        string     `json:"worker_id"`
	Outcome         string     `json:"outcome"`
	StartedAt       time.Time  `json:"started_at"`
	LastHeartbeatAt time.Time  `json:"last_heartbeat_at"`
	LeaseExpiresAt  time.Time  `json:"lease_expires_at"`
	CompletedAt     *time.Time `json:"completed_at"`
	ErrorCode       *string    `json:"error_code"`
	ErrorMessage    *string    `json:"error_message"`
	RetryDecision   *string    `json:"retry_decision"`
}

func (s *Store) ListAttempts(ctx context.Context, jobID string) ([]Attempt, error) {
	rows, err := s.pool.Query(ctx, `SELECT attempt_id::text,attempt_number,worker_id,outcome,
		started_at,last_heartbeat_at,lease_expires_at,completed_at,error_code,error_message,retry_decision
		FROM cloudforge.job_attempts WHERE job_id=$1 ORDER BY attempt_number`, jobID)
	if err != nil {
		return nil, fmt.Errorf("list job attempts: %w", err)
	}
	defer rows.Close()
	attempts := make([]Attempt, 0, 3)
	for rows.Next() {
		var a Attempt
		if err := rows.Scan(&a.AttemptID, &a.AttemptNumber, &a.WorkerID, &a.Outcome, &a.StartedAt, &a.LastHeartbeatAt, &a.LeaseExpiresAt, &a.CompletedAt, &a.ErrorCode, &a.ErrorMessage, &a.RetryDecision); err != nil {
			return nil, err
		}
		attempts = append(attempts, a)
	}
	return attempts, rows.Err()
}
