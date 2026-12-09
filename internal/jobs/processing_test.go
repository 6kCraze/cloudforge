package jobs

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestProcessingManifestIdentityAndBounds(t *testing.T) {
	m := ProcessingManifest{Operation: TypeImageThumbnail, Items: []ProcessingItemSpec{{ID: uuid.NewString(), Name: "photo.png"}}}
	canonical, a, err := ValidateProcessingManifest("client-key", m)
	if err != nil {
		t.Fatal(err)
	}
	if string(canonical.Options) != "{}" {
		t.Fatal("missing default options")
	}
	m.Options = json.RawMessage(`{ }`)
	_, b, err := ValidateProcessingManifest("client-key", m)
	if err != nil || a != b {
		t.Fatal("equivalent manifest changed identity")
	}
	for _, bad := range []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`[]`), json.RawMessage(`{"size":100}`)} {
		m.Options = bad
		if _, _, err := ValidateProcessingManifest("client-key", m); err == nil {
			t.Fatalf("accepted options %s", bad)
		}
	}
	m.Options = nil
	m.Items = append(m.Items, m.Items[0])
	if _, _, err := ValidateProcessingManifest("client-key", m); err == nil {
		t.Fatal("duplicate item ID")
	}
	m.Items = nil
	for i := 0; i < 25; i++ {
		m.Items = append(m.Items, ProcessingItemSpec{ID: uuid.NewString(), Name: "photo.png"})
	}
	if _, _, err := ValidateProcessingManifest("client-key", m); err != nil {
		t.Fatal(err)
	}
	m.Items = append(m.Items, ProcessingItemSpec{ID: uuid.NewString(), Name: "extra.png"})
	if _, _, err := ValidateProcessingManifest("client-key", m); err == nil {
		t.Fatal("accepted 26 items")
	}
	m.Items = m.Items[:1]
	for _, key := range []string{"", "has a space", "line\nbreak"} {
		if _, _, err := ValidateProcessingManifest(key, m); err == nil {
			t.Fatal("invalid key accepted")
		}
	}
}
func TestProcessingCursorIsBoundedAndBatchScoped(t *testing.T) {
	id := uuid.NewString()
	cursor := processingCursor(id, 19)
	if p, e := ParseProcessingCursor(id, cursor); e != nil || p != 19 {
		t.Fatalf("cursor %d %v", p, e)
	}
	for _, c := range []string{cursor, "../bad", processingCursor(id, 25)} {
		if _, e := ParseProcessingCursor(uuid.NewString(), c); e == nil {
			t.Fatal("foreign or invalid cursor")
		}
	}
}
func TestProcessingSummaryRequiresSealAndReportsFailures(t *testing.T) {
	b := ProcessingBatch{Expected: 2, Accepted: 2, Succeeded: 2, SubmissionState: "open"}
	b.summarize()
	if b.Complete || b.ProcessingState != "awaiting_submission" {
		t.Fatal("unsealed completed prematurely")
	}
	b.SubmissionState = "sealed"
	b.summarize()
	if !b.Complete || b.ProcessingState != "succeeded" {
		t.Fatal("sealed summary")
	}
	b.Succeeded = 1
	b.Failed = 1
	b.summarize()
	if !b.Complete || b.ProcessingState != "finished_with_failures" {
		t.Fatal("failure summary")
	}
}
