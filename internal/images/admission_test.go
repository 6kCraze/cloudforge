package images

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func TestStableInputReconciliationConflictAndFullBudgetReplay(t *testing.T) {
	s, root := openTestStorage(t)
	id := uuid.NewString()
	data := encodedImage(t, 2, 2, "png", 255)
	first, err := s.SaveStableInput(context.Background(), bytes.NewReader(data), id, "")
	if err != nil {
		t.Fatal(err)
	}
	// Models a finalized file whose item/job commit never happened. A new
	// storage handle reconciles the exact bytes without relying on process RAM.
	other, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	second, err := other.SaveStableInput(context.Background(), bytes.NewReader(data), id, "")
	if err != nil || first != second {
		t.Fatalf("reconciliation %v %+v %+v", err, first, second)
	}
	if _, err = other.SaveStableInput(context.Background(), bytes.NewReader(encodedImage(t, 3, 2, "png", 255)), id, first.SHA256); !errors.Is(err, ErrInputConflict) {
		t.Fatalf("different bytes: %v", err)
	}
	file, err := os.Create(filepath.Join(root, "quota-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(MaxStorageBytes); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if _, err = other.SaveInput(bytes.NewReader(data)); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("quota: %v", err)
	}
	if _, err = other.SaveStableInput(context.Background(), bytes.NewReader(data), id, first.SHA256); err != nil {
		t.Fatalf("idempotent retry allocated space: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "inputs", id, "image"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("input overwritten")
	}
}
func TestOutputReservationCreditsFinalizedAndActiveCandidatesOnce(t *testing.T) {
	s, root := openTestStorage(t)
	data := encodedImage(t, 2, 2, "png", 255)
	input, err := s.SaveInput(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	jobID := uuid.NewString()
	mapping := map[string]string{jobID: input.ID}
	// Exactly enough budget remains for one prospective input and three output
	// candidates. Existing candidates consume their reservation, not new space.
	filler, err := os.Create(filepath.Join(root, "known-quota-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	size := MaxStorageBytes - input.Bytes - int64(jobs.MaxAttempts)*MaxOutputBytes - MaxInputBytes - int64(jobs.MaxAttempts)*MaxOutputBytes
	if err = filler.Truncate(size); err != nil {
		t.Fatal(err)
	}
	_ = filler.Close()
	for n := 0; n < int(jobs.MaxAttempts); n++ {
		attempt := uuid.NewString()
		mapping["attempt:"+jobID+"/"+attempt] = input.ID
		mapping["stage:"+input.ID+"/"+attempt] = input.ID
		file, stage, err := s.stageOutput(input.ID, attempt)
		if err != nil {
			t.Fatal(err)
		}
		if err = file.Truncate(MaxOutputBytes); err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		if err = s.checkAdmissionBudget(mapping); err != nil {
			t.Fatalf("staging reservation counted twice: %v", err)
		}
		if err = s.finalizeAttempt(stage, jobID, attempt); err != nil {
			t.Fatal(err)
		}
		if err = s.checkAdmissionBudget(mapping); err != nil {
			t.Fatalf("output reservation counted twice: %v", err)
		}
	}
	// An unrelated orphan must still be charged at its physical length.
	if err = os.WriteFile(filepath.Join(root, "staging", "unknown-orphan"), []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.checkAdmissionBudget(mapping); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("orphan not charged: %v", err)
	}
	if err = os.Remove(filepath.Join(root, "staging", "unknown-orphan")); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(root, "outputs", jobID, uuid.NewString())
	if err = os.Mkdir(unknown, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(unknown, "thumbnail.png"), []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.checkAdmissionBudget(mapping); !errors.Is(err, ErrStorageFull) {
		t.Fatal("unknown candidate generation used a reservation", err)
	}
}

type interruptedInput struct{ sent bool }

func (r *interruptedInput) Read(b []byte) (int, error) {
	if !r.sent {
		r.sent = true
		copy(b, "partial")
		return 7, nil
	}
	return 0, io.ErrUnexpectedEOF
}
func TestInterruptedStableUploadAndIncompleteDestination(t *testing.T) {
	s, root := openTestStorage(t)
	id := uuid.NewString()
	if _, err := s.SaveStableInput(context.Background(), &interruptedInput{}, id, ""); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "staging"))
	if len(entries) != 0 {
		t.Fatal("owned stage not removed")
	}
	if err := os.Mkdir(filepath.Join(root, "inputs", id), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveStableInput(context.Background(), bytes.NewReader(encodedImage(t, 2, 2, "png", 255)), id, ""); !errors.Is(err, ErrInputConflict) {
		t.Fatal("unknown incomplete directory was replaced", err)
	}
	if _, err := s.SaveStableInput(context.Background(), bytes.NewReader([]byte("x")), "../escape", ""); !errors.Is(err, ErrInputConflict) {
		t.Fatal("unsafe path")
	}
}
