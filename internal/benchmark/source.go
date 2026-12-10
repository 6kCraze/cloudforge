package benchmark

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func gitText(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	b, err := cmd.Output()
	if err != nil {
		return "", errors.New("read-only Git inspection failed")
	}
	return strings.TrimSpace(string(b)), nil
}

func sourceIdentity(ctx context.Context, repo string) (revision string, dirty bool, digest string, err error) {
	tag, e := gitText(ctx, repo, "rev-parse", "v0.6.0^{commit}")
	if e != nil || tag != EngineCommit {
		err = errors.New("v0.6.0 does not resolve to the approved release commit")
		return
	}
	revision, err = gitText(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		return
	}
	status, e := gitText(ctx, repo, "status", "--porcelain=v1")
	if e != nil {
		err = e
		return
	}
	dirty = status != ""
	var paths []string
	for _, dir := range []string{"internal/benchmark", "cmd/benchmark"} {
		e = filepath.WalkDir(filepath.Join(repo, dir), func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				return errors.New("harness source symlinks are unsupported")
			}
			if !d.IsDir() {
				rel, _ := filepath.Rel(repo, path)
				paths = append(paths, rel)
			}
			return nil
		})
		if e != nil {
			err = e
			return
		}
	}
	paths = append(paths, "go.mod", "go.sum", "scripts/benchmark.ps1", "docs/benchmarks.md", ".env.benchmark.example")
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		b, e := os.ReadFile(filepath.Join(repo, p))
		if e != nil {
			err = e
			return
		}
		_, _ = io.WriteString(h, filepath.ToSlash(p)+"\x00")
		_, _ = h.Write(b)
		_, _ = h.Write([]byte{0})
	}
	digest = hex.EncodeToString(h.Sum(nil))
	return
}

func buildEnvironment() []string {
	var result []string
	for _, key := range []string{"SystemRoot", "WINDIR", "PATH", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "GOCACHE", "GOMODCACHE", "GOPATH"} {
		if value := os.Getenv(key); value != "" {
			result = append(result, key+"="+value)
		}
	}
	return append(result, "GOMAXPROCS=2", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "GOFLAGS=")
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractEngine accepts only bounded regular files and directories in a newly
// allocated destination. It never checks out, resets, or changes the main repo.
func extractEngine(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !filepath.IsLocal(h.Name) || strings.Contains(h.Name, ":") || h.Size < 0 || h.Size > 16<<20 {
			return errors.New("unsafe release archive entry")
		}
		total += h.Size
		if total > 64<<20 {
			return errors.New("release archive exceeds extraction budget")
		}
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(f, tr, h.Size)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeXGlobalHeader: // Git archive commit metadata, not a file.
		default:
			return errors.New("release archive contains a link or unsupported entry")
		}
	}
}

func prepareEngine(ctx context.Context, repo, session string) (string, map[string]string, string, error) {
	buildCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	dir := filepath.Join(session, "engine")
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", nil, "", err
	}
	// Command-local overrides preserve source bytes without changing user Git settings.
	cmd := exec.CommandContext(buildCtx, "git", "-c", "core.autocrlf=false", "-c", "core.eol=lf", "-C", repo, "archive", EngineCommit, "cmd", "internal", "migrations", "go.mod", "go.sum")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, "", err
	}
	if err = cmd.Start(); err != nil {
		return "", nil, "", errors.New("cannot read pinned engine archive")
	}
	extractErr := extractEngine(pipe, dir)
	if extractErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if extractErr != nil {
		return "", nil, "", extractErr
	}
	if waitErr != nil {
		return "", nil, "", errors.New("pinned engine archive failed")
	}
	versionCmd := exec.CommandContext(buildCtx, "go", "version")
	versionCmd.Env = buildEnvironment()
	versionBytes, err := versionCmd.Output()
	if err != nil {
		return "", nil, "", errors.New("local Go toolchain unavailable; automatic downloads disabled")
	}
	bin := filepath.Join(session, "bin")
	if err = os.Mkdir(bin, 0700); err != nil {
		return "", nil, "", err
	}
	group, err := newProcessGroup()
	if err != nil {
		return "", nil, "", err
	}
	defer group.close()
	hashes := map[string]string{}
	for _, service := range []string{"api", "dispatcher", "worker"} {
		path := filepath.Join(bin, service+".exe")
		build := exec.CommandContext(buildCtx, "go", "build", "-p", "1", "-mod=readonly", "-buildvcs=false", "-o", path, "./cmd/"+service)
		build.Dir = dir
		build.Env = buildEnvironment()
		configureChild(build)
		if err = build.Start(); err != nil {
			return "", nil, "", errors.New("cannot start bounded engine build")
		}
		if err = group.attach(build.Process); err != nil {
			_ = build.Process.Kill()
			_ = build.Wait()
			return "", nil, "", err
		}
		if err = build.Wait(); err != nil {
			return "", nil, "", errors.New("pinned engine build failed; verify the local Go version and existing module cache (downloads disabled)")
		}
		hashes[service], err = fileHash(path)
		if err != nil {
			return "", nil, "", err
		}
	}
	return bin, hashes, strings.TrimSpace(string(versionBytes)), nil
}

const minimumFreeMemory uint64 = 2 << 30
const minimumFreeDisk uint64 = 1 << 30
const maximumOwnedWorkingSet uint64 = 512 << 20

func ResourcePreflight(env Environment) error {
	if env.AvailableMemoryBytes < minimumFreeMemory {
		return errors.New("at least 2 GiB free physical memory is required")
	}
	if env.FreeDiskBytes < minimumFreeDisk {
		return errors.New("at least 1 GiB free temporary-drive space is required")
	}
	return nil
}
