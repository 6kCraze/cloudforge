package benchmark

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveRejectsTraversalLinksAndOverwrites(t *testing.T) {
	for _, header := range []*tar.Header{{Name: "../outside", Mode: 0600, Size: 1}, {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside"}, {Name: "large", Size: 17 << 20}} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		if extractEngine(&b, t.TempDir()) == nil {
			t.Fatal("unsafe archive accepted", header.Name)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "existing")
	_ = os.WriteFile(path, []byte("preserve"), 0600)
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	_ = w.WriteHeader(&tar.Header{Name: "existing", Size: 1, Mode: 0600})
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	if extractEngine(&b, dir) == nil {
		t.Fatal("overwrote an existing source")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "preserve" {
		t.Fatal("existing source changed")
	}
}

func expectedConsumer(tag string) consumer {
	c := consumer{Tag: tag, Ack: true, Prefetch: 1}
	c.Queue.Name = queueName
	c.Queue.Vhost = Namespace
	c.Channel.User = Namespace
	return c
}

func TestWorkerCountsRequireTagsOwnedProcessesAndPrefetch(t *testing.T) {
	tags := []string{"cloudforge-worker-bench-1", "cloudforge-worker-bench-2"}
	consumers := []consumer{expectedConsumer(tags[1]), expectedConsumer(tags[0])}
	if !VerifyWorkers(tags, true, consumers).Verified {
		t.Fatal("matching workers rejected")
	}
	if VerifyWorkers(tags, false, consumers).Verified || VerifyWorkers(tags, true, consumers[:1]).Verified {
		t.Fatal("unverified worker count accepted")
	}
	for _, change := range []func(*consumer){func(c *consumer) { c.Tag = "other" }, func(c *consumer) { c.Prefetch = 2 }, func(c *consumer) { c.Ack = false }, func(c *consumer) { c.Queue.Vhost = "cloudforge_test" }, func(c *consumer) { c.Channel.User = "cloudforge" }} {
		bad := append([]consumer(nil), consumers...)
		change(&bad[0])
		if VerifyWorkers(tags, true, bad).Verified {
			t.Fatal("unsafe consumer accepted")
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrokerPreflightIsReadOnlyAndRejectsBusyNamespaces(t *testing.T) {
	for _, busy := range []bool{false, true} {
		b := newBroker(safeTargets())
		calls := 0
		b.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "GET" {
				t.Fatal("mutating management request")
			}
			user, pw, ok := r.BasicAuth()
			if !ok || user != Namespace || pw != "another_test_password_1234" {
				t.Fatal("wrong dedicated identity")
			}
			body := ""
			switch r.URL.Path {
			case "/api/whoami":
				body = `{"name":"cloudforge_benchmark","tags":["management"]}`
			case "/api/vhosts":
				body = `[{"name":"cloudforge_benchmark"}]`
			case "/api/queues/cloudforge_benchmark/cloudforge.jobs.v1":
				body = `{"durable":true,"messages_ready":0,"messages_unacknowledged":0,"consumers":0}`
				if busy {
					body = strings.Replace(body, `"messages_ready":0`, `"messages_ready":1`, 1)
				}
			case "/api/consumers/cloudforge_benchmark":
				body = `[]`
			case "/api/overview":
				body = `{"rabbitmq_version":"test-fixture-version"}`
			default:
				t.Fatal("unbounded/unexpected endpoint", r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		})
		version, err := b.preflight(context.Background())
		if busy && err == nil {
			t.Fatal("busy queue accepted")
		}
		if !busy && (err != nil || version != "test-fixture-version" || calls != 5) {
			t.Fatal(version, err, calls)
		}
	}
}

func TestUploadUncertaintyNeverRetries(t *testing.T) {
	dir := t.TempDir()
	fixtures, err := GenerateFixtures(filepath.Join(dir, "fixtures"), 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{500, 200, 202} {
		calls := 0
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "POST" || r.URL.Path != "/v1/batches" {
				t.Fatal("wrong upload route")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`invalid-json`)), Header: http.Header{}}, nil
		})}
		if _, err := upload(context.Background(), client, "http://127.0.0.1:18080", filepath.Join(dir, "fixtures"), testRun, fixtures); err == nil || calls != 1 {
			t.Fatal("uncertain request retried or accepted", calls, err)
		}
	}
}
