package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/6kCraze/cloudforge/internal/jobs"
)

var ErrInputConflict = errors.New("stored content differs or requires manual reconciliation")

// Installed by the API for both legacy and logical uploads. Unit-only stores
// without a database still serialize local uploads using uploadMu.
func (s *Store) SetAdmission(acquire func(context.Context) (map[string]string, func(), error)) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	s.admission = acquire
}

// Inputs reserve all three bounded output candidates for their real job(s).
// Known output/staging bytes consume that allowance; they are not added twice.
// Unknown, orphan staging and unrelated files are charged at their full size.
func (s *Store) checkAdmissionBudget(jobInputs map[string]string, prospective ...int64) error {
	limit := MaxOutputBytes
	if len(prospective) > 0 {
		limit = prospective[0]
	}
	if limit != MaxOutputBytes && limit != jobs.MaxProcessedOutputBytes {
		return ErrStorageFull
	}
	type entry struct {
		name string
		size int64
	}
	files := []entry{}
	inputs := map[string]bool{}
	err := fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("storage may not contain symlinks")
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("storage contains a non-regular file")
		}
		files = append(files, entry{name, info.Size()})
		p := strings.Split(name, "/")
		if len(p) == 3 && p[0] == "inputs" && validID(p[1]) && p[2] == "image" {
			inputs[p[1]] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	var used int64
	outputBytes := map[string]int64{}
	jobAllowances := map[string]int64{}
	for jobID, input := range jobInputs {
		if validID(jobID) && inputs[input] {
			jobAllowances[input] += int64(jobs.MaxAttempts) * catalogLimit(jobInputs, "job-limit:"+jobID, MaxOutputBytes)
		}
	}
	for _, file := range files {
		p := strings.Split(file.name, "/")
		input := ""
		if len(p) == 4 && p[0] == "outputs" && validID(p[1]) && validID(p[2]) && validOutputName(p[3]) && file.size <= catalogLimit(jobInputs, "attempt-limit:"+p[1]+"/"+p[2], MaxOutputBytes) {
			input = jobInputs["attempt:"+p[1]+"/"+p[2]]
		}
		if len(p) == 2 && p[0] == "staging" && strings.HasPrefix(p[1], "output-") && strings.HasSuffix(p[1], ".tmp") {
			ids := strings.TrimSuffix(strings.TrimPrefix(p[1], "output-"), ".tmp")
			if len(ids) == 73 && ids[36] == '-' && validID(ids[:36]) && validID(ids[37:]) && file.size <= catalogLimit(jobInputs, "stage-limit:"+ids[:36]+"/"+ids[37:], MaxOutputBytes) {
				input = jobInputs["stage:"+ids[:36]+"/"+ids[37:]]
			}
		}
		if inputs[input] {
			outputBytes[input] += file.size
		} else {
			used += file.size
		}
	}
	for id := range inputs {
		fallback := MaxOutputBytes
		if s.admission != nil {
			fallback = jobs.MaxProcessedOutputBytes
		}
		allowance := jobAllowances[id]
		if _, ok := jobInputs["input-limit:"+id]; ok {
			allowance = max(allowance, int64(jobs.MaxAttempts)*catalogLimit(jobInputs, "input-limit:"+id, fallback))
		}
		if allowance == 0 {
			allowance = int64(jobs.MaxAttempts) * fallback
		}
		used += max(outputBytes[id], allowance)
	}
	// Charge the complete prospective input and its output allowance before any
	// upload bytes are staged. This lock is shared by every API image endpoint.
	if used+MaxInputBytes+int64(jobs.MaxAttempts)*limit > MaxStorageBytes {
		return ErrStorageFull
	}
	return nil
}

func (s *Store) SaveStableInput(ctx context.Context, reader io.Reader, id, acceptedDigest string, limits ...int64) (Input, error) {
	return s.saveInput(ctx, reader, id, true, acceptedDigest, limits...)
}

func (s *Store) saveInput(ctx context.Context, reader io.Reader, id string, reconcile bool, acceptedDigest string, limits ...int64) (Input, error) {
	return s.saveInputOperation(ctx, reader, id, reconcile, acceptedDigest, "", limits...)
}
func (s *Store) SaveProcessingInput(ctx context.Context, reader io.Reader, id, digest, kind string) (Input, error) {
	return s.saveInputOperation(ctx, reader, id, true, digest, kind, jobs.ImageOutputLimit(kind))
}
func decodeOperationInput(file *os.File, kind string) (image.Image, string, error) {
	if kind == jobs.TypeImageConvert {
		return decodeBoundedLimits(file, jobs.MaxConvertDimension, jobs.MaxConvertPixels)
	}
	return decodeBounded(file)
}
func (s *Store) saveInputOperation(ctx context.Context, reader io.Reader, id string, reconcile bool, acceptedDigest, kind string, limits ...int64) (Input, error) {
	if !validID(id) {
		return Input{}, ErrInputConflict
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	var jobInputs map[string]string
	if s.admission != nil {
		var release func()
		var err error
		jobInputs, release, err = s.admission(ctx)
		if err != nil {
			return Input{}, err
		}
		defer release()
	}
	if reconcile {
		existing, err := s.root.Open("inputs/" + id + "/image")
		if err == nil {
			defer existing.Close()
			// A retry hashes and verifies existing bytes: no new file, output
			// reservation or processing attempt is allocated for identical bytes.
			digest, size, err := contentDigest(reader)
			if err != nil {
				return Input{}, err
			}
			stat, err := existing.Stat()
			if err != nil {
				return Input{}, err
			}
			if !stat.Mode().IsRegular() || stat.Size() > MaxInputBytes {
				return Input{}, ErrInputConflict
			}
			storedDigest, storedSize, err := contentDigest(existing)
			if err != nil {
				return Input{}, ErrInputConflict
			}
			if digest != storedDigest || size != storedSize || (acceptedDigest != "" && digest != acceptedDigest) {
				return Input{}, ErrInputConflict
			}
			if _, err = existing.Seek(0, io.SeekStart); err != nil {
				return Input{}, err
			}
			cfg, format, err := decodeOperationInput(existing, kind)
			if err != nil {
				return Input{}, ErrInputConflict
			}
			return Input{ID: id, Width: cfg.Bounds().Dx(), Height: cfg.Bounds().Dy(), Format: format, Bytes: size, SHA256: digest}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return Input{}, err
		}
		if acceptedDigest != "" {
			return Input{}, ErrInputConflict
		}
		if _, err = s.root.Stat("inputs/" + id); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return Input{}, ErrInputConflict
		}
	}
	if err := s.checkAdmissionBudget(jobInputs, limits...); err != nil {
		return Input{}, err
	}
	file, stage, err := s.stage()
	if err != nil {
		return Input{}, err
	}
	defer func() { _ = file.Close(); _ = s.root.Remove(stage) }()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(reader, MaxInputBytes+1))
	if size > MaxInputBytes {
		return Input{}, ErrTooLarge
	}
	if err != nil {
		return Input{}, err
	}
	if size == 0 {
		return Input{}, ErrInvalid
	}
	if err = file.Sync(); err != nil {
		return Input{}, err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return Input{}, err
	}
	img, format, err := decodeOperationInput(file, kind)
	if err != nil {
		return Input{}, err
	}
	if err = ctx.Err(); err != nil {
		return Input{}, err
	}
	info := Input{ID: id, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Format: format, Bytes: size, SHA256: hex.EncodeToString(hash.Sum(nil))}
	if err = file.Close(); err != nil {
		return Input{}, err
	}
	if err = s.finalize(stage, "inputs", id, "image"); err != nil {
		return Input{}, err
	}
	return info, nil
}

func catalogLimit(catalog map[string]string, key string, fallback int64) int64 {
	value, ok := catalog[key]
	if !ok {
		return fallback
	}
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil || (limit != MaxOutputBytes && limit != jobs.MaxProcessedOutputBytes) {
		return jobs.MaxProcessedOutputBytes
	}
	return limit
}
func contentDigest(reader io.Reader) (string, int64, error) {
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(reader, MaxInputBytes+1))
	if size > MaxInputBytes {
		return "", size, ErrTooLarge
	}
	if err != nil {
		return "", size, err
	}
	if size == 0 {
		return "", size, ErrInvalid
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

func (s *Store) stageOutput(inputID, attemptID string) (*os.File, string, error) {
	if !validID(inputID) || !validID(attemptID) {
		return nil, "", ErrInputConflict
	}
	name := "staging/output-" + inputID + "-" + attemptID + ".tmp"
	file, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	return file, name, err
}
