package csvjobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func TestCSVValidationAndFencedOutput(t *testing.T) {
	input := "\ufeffid,name\n1,Ada\n2,\n3,=2+2\n4, Lin \n5\n"
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	inputID, jobID, attemptID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	dir := filepath.Join(root, "csv", "inputs", inputID)
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "source.csv"), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(input))
	payload, _ := json.Marshal(Payload{InputID: inputID, SHA256: hex.EncodeToString(h[:]), RequiredColumns: []string{"name"}})
	job := jobs.Job{ID: jobID, Type: jobs.TypeCSVValidate, Payload: payload, AttemptID: &attemptID}
	resultBytes, err := s.Execute(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	var result Result
	if err = json.Unmarshal(resultBytes, &result); err != nil {
		t.Fatal(err)
	}
	if result.RowsTotal != 5 || result.RowsValid != 3 || result.RowsInvalid != 2 || result.OutputID != jobID || result.AttemptID != attemptID {
		t.Fatalf("unexpected result: %+v", result)
	}
	file, err := s.OpenOutput(jobID, attemptID, "normalized")
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(normalized) != "id,name\n1,Ada\n3,'=2+2\n4,Lin\n" {
		t.Fatalf("unexpected normalized output %q", normalized)
	}
	file, err = s.OpenOutput(jobID, attemptID, "errors")
	if err != nil {
		t.Fatal(err)
	}
	problems, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(problems) != "record,code\n3,required_empty\n6,field_count\n" {
		t.Fatalf("unexpected error report %q", problems)
	}
	if _, err = s.Execute(context.Background(), job); err == nil {
		t.Fatal("same attempt overwrote candidate output")
	}
	if _, err = s.OpenOutput(jobID, attemptID, "../normalized"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe path accepted: %v", err)
	}
}

func TestCSVAdmissionBounds(t *testing.T) {
	if _, err := NormalizeRequired([]string{"id", "id"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate required column accepted")
	}
	if err := validateSource([]byte("=formula,name\n1,ok\n"), nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("formula header accepted")
	}
	if err := validateSource([]byte("id,name\n1,ok\n"), []string{"missing"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing required column accepted")
	}
	if err := validateSource([]byte("id,name\n1,ok\n"), []string{"id"}); err != nil {
		t.Fatal(err)
	}
	if err := validateSource([]byte("\ufeffid,name\n1,ok\n"), []string{"id"}); err != nil {
		t.Fatalf("UTF-8 BOM source rejected: %v", err)
	}
	if err := validateSource([]byte(strings.Repeat("x", MaxInputBytes+1)), nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("oversize source accepted")
	}
}
