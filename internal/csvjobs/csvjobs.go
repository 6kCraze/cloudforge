package csvjobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MaxInputBytes  = 1 << 20
	MaxOutputBytes = 2 << 20
	MaxRows        = 10_000
	MaxColumns     = 32
	// Each accepted job reserves its input plus two maximum outputs for three attempts.
	MaxJobs = 19
)

var (
	ErrInvalid  = errors.New("invalid CSV input")
	ErrConflict = errors.New("idempotency key identifies another CSV request")
	ErrFull     = errors.New("CSV local storage reservation is full")
)

type Payload struct {
	InputID         string   `json:"input_id"`
	SHA256          string   `json:"sha256"`
	RequiredColumns []string `json:"required_columns"`
}

type Result struct {
	OutputID        string `json:"output_id"`
	AttemptID       string `json:"attempt_id"`
	RowsTotal       int    `json:"rows_total"`
	RowsValid       int    `json:"rows_valid"`
	RowsInvalid     int    `json:"rows_invalid"`
	NormalizedBytes int64  `json:"normalized_bytes"`
	ErrorsBytes     int64  `json:"errors_bytes"`
	NormalizedSHA   string `json:"normalized_sha256"`
	ErrorsSHA       string `json:"errors_sha256"`
}

type Store struct {
	root *os.Root
	pool *pgxpool.Pool
	mu   sync.Mutex
}

func Open(path string, pool *pgxpool.Pool) (*Store, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("CSV storage root must be absolute")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{"csv", "csv/staging", "csv/inputs", "csv/outputs"} {
		if err = root.MkdirAll(dir, 0700); err != nil {
			_ = root.Close()
			return nil, err
		}
	}
	return &Store{root: root, pool: pool}, nil
}
func (s *Store) Close() error { return s.root.Close() }

func NormalizeRequired(raw []string) ([]string, error) {
	if len(raw) > 8 {
		return nil, fmt.Errorf("%w: at most 8 required columns", ErrInvalid)
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, name := range raw {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 64 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\x00") || unsafeFormula(name) || seen[name] {
			return nil, fmt.Errorf("%w: invalid or repeated required column", ErrInvalid)
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func unsafeFormula(value string) bool {
	value = strings.TrimLeft(value, " \t\r\n")
	return len(value) > 0 && strings.ContainsRune("=+-@", rune(value[0]))
}

func validateSource(data []byte, required []string) error {
	if len(data) == 0 || len(data) > MaxInputBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("%w: source must be UTF-8 and at most 1 MiB", ErrInvalid)
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil || len(header) == 0 || len(header) > MaxColumns {
		return fmt.Errorf("%w: missing or invalid header", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, name := range header {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 64 || unsafeFormula(name) || seen[name] {
			return fmt.Errorf("%w: invalid or repeated header", ErrInvalid)
		}
		seen[name] = true
	}
	for _, name := range required {
		if !seen[name] {
			return fmt.Errorf("%w: required column absent from header", ErrInvalid)
		}
	}
	return nil
}

func validKey(key string) bool {
	if len(key) < 1 || len(key) > 128 {
		return false
	}
	for _, c := range []byte(key) {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func (s *Store) existing(ctx context.Context, key, hash string, required []string) (jobs.Job, bool, error) {
	var existingHash, jobID string
	var existingRequired []string
	err := s.pool.QueryRow(ctx, `SELECT content_sha256,required_columns,job_id::text FROM cloudforge.csv_inputs WHERE idempotency_key=$1`, key).Scan(&existingHash, &existingRequired, &jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobs.Job{}, false, nil
	}
	if err != nil {
		return jobs.Job{}, false, err
	}
	if existingHash != hash || !sameStrings(existingRequired, required) {
		return jobs.Job{}, false, ErrConflict
	}
	job, err := jobs.NewStore(s.pool).Get(ctx, jobID)
	return job, true, err
}
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Accept finalizes a bounded input before atomically inserting the source
// identity, job and outbox intent. An uncertain commit retains its source.
func (s *Store) Accept(ctx context.Context, key string, reader io.Reader, required []string) (jobs.Job, bool, error) {
	if !validKey(key) {
		return jobs.Job{}, false, fmt.Errorf("%w: invalid Idempotency-Key", ErrInvalid)
	}
	required, err := NormalizeRequired(required)
	if err != nil {
		return jobs.Job{}, false, err
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxInputBytes+1))
	if err != nil {
		return jobs.Job{}, false, err
	}
	if err = validateSource(data, required); err != nil {
		return jobs.Job{}, false, err
	}
	hashBytes := sha256.Sum256(data)
	hash := hex.EncodeToString(hashBytes[:])
	if job, found, err := s.existing(ctx, key, hash, required); found || err != nil {
		return job, found, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if job, found, err := s.existing(ctx, key, hash, required); found || err != nil {
		return job, found, err
	}
	inputID := uuid.NewString()
	stage := "csv/staging/" + inputID + ".tmp"
	f, err := s.root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return jobs.Job{}, false, err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = s.root.Remove(stage)
		return jobs.Job{}, false, err
	}
	dir := "csv/inputs/" + inputID
	if err = s.root.Mkdir(dir, 0700); err != nil {
		_ = s.root.Remove(stage)
		return jobs.Job{}, false, err
	}
	if err = s.root.Rename(stage, dir+"/source.csv"); err != nil {
		_ = s.root.Remove(dir)
		_ = s.root.Remove(stage)
		return jobs.Job{}, false, err
	}
	cleanup := func() { _ = s.root.Remove(dir + "/source.csv"); _ = s.root.Remove(dir) }
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		cleanup()
		return jobs.Job{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// One local API instance is supported, but the database lock also prevents
	// concurrent reservation races if a second instance is started deliberately.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(42997472)`); err != nil {
		cleanup()
		return jobs.Job{}, false, err
	}
	var count int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM cloudforge.csv_inputs`).Scan(&count); err != nil {
		cleanup()
		return jobs.Job{}, false, err
	}
	if count >= MaxJobs {
		cleanup()
		return jobs.Job{}, false, ErrFull
	}
	job, err := jobs.InsertJobWithIntent(ctx, tx, jobs.TypeCSVValidate, Payload{InputID: inputID, SHA256: hash, RequiredColumns: required})
	if err != nil {
		cleanup()
		return jobs.Job{}, false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO cloudforge.csv_inputs(input_id,idempotency_key,content_sha256,bytes,required_columns,job_id) VALUES($1,$2,$3,$4,$5,$6)`, inputID, key, hash, len(data), required, job.ID)
	if err != nil {
		cleanup()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback(context.Background())
			return s.existing(ctx, key, hash, required)
		}
		return jobs.Job{}, false, err
	}
	if err = tx.Commit(ctx); err != nil { // A connection error may hide a successful commit.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			cleanup()
			return s.existing(ctx, key, hash, required)
		}
		if errors.As(err, &pgErr) || errors.Is(err, pgx.ErrTxCommitRollback) {
			cleanup()
			return jobs.Job{}, false, err
		}
		return jobs.Job{}, false, fmt.Errorf("commit CSV acceptance may be uncertain: %w", err)
	}
	return job, false, nil
}

func parsePayload(raw json.RawMessage) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	id, err := uuid.Parse(p.InputID)
	if err != nil || id.String() != p.InputID || len(p.SHA256) != 64 {
		return p, ErrInvalid
	}
	required, err := NormalizeRequired(p.RequiredColumns)
	if err != nil || !sameStrings(required, p.RequiredColumns) {
		return p, ErrInvalid
	}
	return p, nil
}

func (s *Store) Execute(ctx context.Context, job jobs.Job) (json.RawMessage, error) {
	if job.Type != jobs.TypeCSVValidate || job.AttemptID == nil {
		return nil, fmt.Errorf("%w: invalid CSV job", jobs.ErrPermanentJob)
	}
	p, err := parsePayload(job.Payload)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid CSV payload", jobs.ErrPermanentJob)
	}
	source, err := s.root.Open("csv/inputs/" + p.InputID + "/source.csv")
	if err != nil {
		return nil, err
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, MaxInputBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxInputBytes || fmt.Sprintf("%x", sha256.Sum256(data)) != p.SHA256 {
		return nil, fmt.Errorf("%w: CSV source identity mismatch", jobs.ErrPermanentJob)
	}
	if err = validateSource(data, p.RequiredColumns); err != nil {
		return nil, fmt.Errorf("%w: %v", jobs.ErrPermanentJob, err)
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	header, _ := r.Read()
	index := map[string]int{}
	for i, name := range header {
		header[i] = strings.TrimSpace(name)
		index[header[i]] = i
	}
	var normalized, problems bytes.Buffer
	nw := csv.NewWriter(&limitWriter{w: &normalized, limit: MaxOutputBytes})
	ew := csv.NewWriter(&limitWriter{w: &problems, limit: MaxOutputBytes})
	if err = nw.Write(header); err != nil {
		return nil, fmt.Errorf("%w: normalized output exceeds 2 MiB", jobs.ErrPermanentJob)
	}
	if err = ew.Write([]string{"record", "code"}); err != nil {
		return nil, err
	}
	total, valid, invalid := 0, 0, 0
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		record, readErr := r.Read()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("%w: malformed CSV record: %v", jobs.ErrPermanentJob, readErr)
		}
		total++
		if total > MaxRows {
			return nil, fmt.Errorf("%w: CSV exceeds 10000 rows", jobs.ErrPermanentJob)
		}
		code := ""
		if len(record) != len(header) {
			code = "field_count"
		} else {
			for i := range record {
				record[i] = strings.TrimSpace(record[i])
			}
			for _, name := range p.RequiredColumns {
				if record[index[name]] == "" {
					code = "required_empty"
					break
				}
			}
		}
		if code != "" {
			invalid++
			if err = ew.Write([]string{fmt.Sprint(total + 1), code}); err != nil {
				return nil, fmt.Errorf("%w: error report exceeds 2 MiB", jobs.ErrPermanentJob)
			}
			continue
		}
		for i := range record {
			if unsafeFormula(record[i]) {
				record[i] = "'" + record[i]
			}
		}
		if err = nw.Write(record); err != nil {
			return nil, fmt.Errorf("%w: normalized output exceeds 2 MiB", jobs.ErrPermanentJob)
		}
		valid++
	}
	nw.Flush()
	ew.Flush()
	if err = nw.Error(); err != nil {
		return nil, fmt.Errorf("%w: normalized output exceeds 2 MiB", jobs.ErrPermanentJob)
	}
	if err = ew.Error(); err != nil {
		return nil, fmt.Errorf("%w: error report exceeds 2 MiB", jobs.ErrPermanentJob)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(normalized.Bytes()) == 0 || len(problems.Bytes()) == 0 {
		return nil, fmt.Errorf("%w: empty result", jobs.ErrPermanentJob)
	}
	if err = s.publish(job.ID, *job.AttemptID, normalized.Bytes(), problems.Bytes()); err != nil {
		return nil, err
	}
	normalizedHash := sha256.Sum256(normalized.Bytes())
	errorsHash := sha256.Sum256(problems.Bytes())
	return json.Marshal(Result{OutputID: job.ID, AttemptID: *job.AttemptID, RowsTotal: total, RowsValid: valid, RowsInvalid: invalid, NormalizedBytes: int64(normalized.Len()), ErrorsBytes: int64(problems.Len()), NormalizedSHA: hex.EncodeToString(normalizedHash[:]), ErrorsSHA: hex.EncodeToString(errorsHash[:])})
}

type limitWriter struct {
	w     io.Writer
	limit int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if len(p) > w.limit {
		return 0, errors.New("CSV output limit exceeded")
	}
	n, err := w.w.Write(p)
	w.limit -= n
	return n, err
}

func (s *Store) publish(jobID, attemptID string, normal, problems []byte) error {
	if _, err := uuid.Parse(jobID); err != nil {
		return ErrInvalid
	}
	if _, err := uuid.Parse(attemptID); err != nil {
		return ErrInvalid
	}
	stage := "csv/staging/" + uuid.NewString()
	if err := s.root.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer func() {
		_ = s.root.Remove(stage + "/normalized.csv")
		_ = s.root.Remove(stage + "/errors.csv")
		_ = s.root.Remove(stage)
	}()
	for name, data := range map[string][]byte{"normalized.csv": normal, "errors.csv": problems} {
		f, err := s.root.OpenFile(stage+"/"+name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	parent := "csv/outputs/" + jobID
	if err := s.root.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return s.root.Rename(stage, parent+"/"+attemptID)
}

func (s *Store) OpenOutput(jobID, attemptID, kind string) (*os.File, error) {
	for _, id := range []string{jobID, attemptID} {
		u, err := uuid.Parse(id)
		if err != nil || u.String() != id {
			return nil, ErrInvalid
		}
	}
	if kind != "normalized" && kind != "errors" {
		return nil, ErrInvalid
	}
	return s.root.Open("csv/outputs/" + jobID + "/" + attemptID + "/" + kind + ".csv")
}
