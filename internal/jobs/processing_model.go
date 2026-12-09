package jobs

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const MaxProcessingItems = 25

var (
	ErrProcessingConflict   = errors.New("idempotency key or content conflicts with existing data")
	ErrProcessingSealed     = errors.New("processing batch is sealed")
	ErrProcessingIncomplete = errors.New("processing batch still needs content")
)

type ProcessingManifest struct {
	Operation string               `json:"operation"`
	Options   json.RawMessage      `json:"options,omitempty"`
	Items     []ProcessingItemSpec `json:"items"`
}
type ProcessingItemSpec struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type ProcessingBatch struct {
	ID              string          `json:"id"`
	Operation       string          `json:"operation"`
	Options         json.RawMessage `json:"options"`
	CreatedAt       time.Time       `json:"created_at"`
	SealedAt        *time.Time      `json:"sealed_at"`
	SubmissionState string          `json:"submission_state"`
	ProcessingState string          `json:"processing_state"`
	Complete        bool            `json:"complete"`
	Expected        int             `json:"expected_items"`
	Accepted        int             `json:"accepted_items"`
	Rejected        int             `json:"rejected_items"`
	Missing         int             `json:"missing_items"`
	Remaining       int             `json:"remaining_items"`
	Queued          int             `json:"queued"`
	Running         int             `json:"running"`
	RetryWait       int             `json:"retry_wait"`
	Succeeded       int             `json:"succeeded"`
	Failed          int             `json:"failed"`
}
type ProcessingOutput struct {
	Format string `json:"format"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int64  `json:"bytes"`
}

type ProcessingItem struct {
	Output          *ProcessingOutput `json:"output,omitempty"`
	ID              string            `json:"id"`
	Position        int               `json:"position"`
	Name            string            `json:"name"`
	State           string            `json:"state"`
	RejectionCode   *string           `json:"rejection_code,omitempty"`
	InputID         string            `json:"-"`
	SHA256          *string           `json:"content_sha256,omitempty"`
	JobID           *string           `json:"job_id,omitempty"`
	JobStatus       *string           `json:"job_status,omitempty"`
	AttemptCount    *int              `json:"attempt_count,omitempty"`
	ErrorCode       *string           `json:"error_code,omitempty"`
	OutputURL       string            `json:"output_url,omitempty"`
	Format          *string           `json:"format,omitempty"`
	Bytes           *int64            `json:"bytes,omitempty"`
	Width           *int              `json:"width,omitempty"`
	Height          *int              `json:"height,omitempty"`
	AcceptedAt      *time.Time        `json:"accepted_at,omitempty"`
	SubmissionState string            `json:"-"`
	Operation       string            `json:"-"`
	Options         json.RawMessage   `json:"-"`
}
type ProcessingItemsPage struct {
	Items []ProcessingItem `json:"items"`
	Next  string           `json:"next,omitempty"`
}
type ProcessingContent struct {
	InputID, SHA256, Format string
	Bytes                   int64
	Width, Height           int
}

func canonicalUUID(id string) bool { u, err := uuid.Parse(id); return err == nil && u.String() == id }

func ValidateProcessingManifest(key string, m ProcessingManifest) (ProcessingManifest, string, error) {
	invalid := func(field, msg string) (ProcessingManifest, string, error) {
		return m, "", &ValidationError{Field: field, Message: msg}
	}
	if len(key) < 1 || len(key) > 128 {
		return invalid("Idempotency-Key", "provide a 1-128 character client-generated ASCII key")
	}
	for _, r := range key {
		if r < 33 || r > 126 {
			return invalid("Idempotency-Key", "key must contain visible ASCII characters")
		}
	}
	options, err := NormalizeImageOptions(m.Operation, m.Options)
	if err != nil {
		return m, "", err
	}
	m.Options = options
	if len(m.Items) < 1 || len(m.Items) > MaxProcessingItems {
		return invalid("items", "provide between one and 25 manifest items")
	}
	seen := map[string]bool{}
	for _, item := range m.Items {
		if !canonicalUUID(item.ID) || seen[item.ID] {
			return invalid("items", "each item needs a distinct canonical UUID")
		}
		if !utf8.ValidString(item.Name) || utf8.RuneCountInString(item.Name) < 1 || utf8.RuneCountInString(item.Name) > 200 || strings.IndexFunc(item.Name, unicode.IsControl) >= 0 {
			return invalid("items", "item names must contain 1-200 characters without control characters")
		}
		seen[item.ID] = true
	}
	raw, _ := json.Marshal(m)
	digest := sha256.Sum256(raw)
	return m, hex.EncodeToString(digest[:]), nil
}

func processingCursor(batchID string, position int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(batchID + ":" + strconv.Itoa(position)))
}
func ParseProcessingCursor(batchID, after string) (int, error) {
	if after == "" {
		return -1, nil
	}
	if len(after) > 100 {
		return 0, &ValidationError{Field: "after", Message: "invalid item cursor"}
	}
	raw, err := base64.RawURLEncoding.DecodeString(after)
	parts := strings.Split(string(raw), ":")
	if err == nil && len(parts) == 2 && parts[0] == batchID {
		n, e := strconv.Atoi(parts[1])
		if e == nil && n >= 0 && n < MaxProcessingItems && processingCursor(batchID, n) == after {
			return n, nil
		}
	}
	return 0, &ValidationError{Field: "after", Message: "cursor must belong to this batch"}
}
func (b *ProcessingBatch) summarize() {
	b.Complete = false
	b.Remaining = b.Missing + b.Rejected
	switch {
	case b.Queued+b.Running+b.RetryWait > 0:
		b.ProcessingState = "processing"
	case b.SubmissionState != "sealed":
		b.ProcessingState = "awaiting_submission"
	case b.Failed > 0:
		b.ProcessingState = "finished_with_failures"
		b.Complete = true
	case b.Succeeded == b.Expected:
		b.ProcessingState = "succeeded"
		b.Complete = true
	default:
		b.ProcessingState = "not_started"
	}
}

func validateProcessingContent(c ProcessingContent) error {
	if !canonicalUUID(c.InputID) || len(c.SHA256) != 64 || strings.ToLower(c.SHA256) != c.SHA256 {
		return fmt.Errorf("invalid processing content identity")
	}
	if _, err := hex.DecodeString(c.SHA256); err != nil {
		return err
	}
	if (c.Format != "jpeg" && c.Format != "png") || c.Bytes < 1 || c.Bytes > 5<<20 || c.Width < 1 || c.Height < 1 || c.Width > 8192 || c.Height > 8192 || int64(c.Width)*int64(c.Height) > 8_000_000 {
		return fmt.Errorf("invalid processing content metadata")
	}
	return nil
}
