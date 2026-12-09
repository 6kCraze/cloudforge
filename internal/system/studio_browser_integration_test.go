//go:build integration

package system_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/6kCraze/cloudforge/internal/jobs"
)

func TestProcessingStudioBrowserResume(t *testing.T) {
	chrome := os.Getenv("CLOUDFORGE_TEST_CHROMIUM")
	if chrome == "" {
		t.Skip("set CLOUDFORGE_TEST_CHROMIUM to an installed Chromium binary")
	}
	f := newProcessingFixture(t)
	storage, server, _ := operationFixtureServer(t, f)
	m := newManifest(2)
	m.Operation = jobs.TypeImageConvert
	m.Options = json.RawMessage(`{"output_format":"jpeg"}`)
	data := v4Image(t, 32, 24, "png", 150)
	batch, _ := f.create(t, server, m)
	processingRequest(t, server, "PUT", contentPath(batch.ID, m.Items[0].ID), "", data, 202)
	accepted := f.item(t, batch.ID, m.Items[0].ID)
	input := filepath.Join(t.TempDir(), m.Items[1].Name)
	if err := os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	worker := f.startWorker(t, "studio-browser-worker", f.jobs, storage.Execute, func() {})
	defer stopWorker(t, worker)
	f.waitForConsumers(t, 1)
	startV4Dispatcher(t, f.v3Fixture)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	script := filepath.Join("..", "..", "scripts", "studio-browser-smoke.mjs")
	cmd := exec.CommandContext(ctx, "node", script, chrome, t.TempDir(), server.URL, batch.ID, input, os.Getenv("CLOUDFORGE_TEST_STUDIO_CAPTURE"))
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	f.waitForACKs(t, 2)
	reloaded := f.item(t, batch.ID, m.Items[0].ID)
	if *accepted.JobID != *reloaded.JobID || f.intentCount(t, reloaded.InputID) != 1 {
		t.Fatal("browser resume duplicated an already accepted item")
	}
}
