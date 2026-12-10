package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProcessingStudioPageAndAssets(t *testing.T) {
	rec := httptest.NewRecorder()
	new(API).processingStudio(rec, httptest.NewRequest(http.MethodGet, "/studio", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "id=\"create\"") {
		t.Fatalf("studio page = %d, expected form", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing browser security headers")
	}

	handler := browserAssets()
	for _, path := range []string{"/assets/studio.css", "/assets/studio.js", "/assets/app.js", "/assets/index.html"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		want := http.StatusOK
		if strings.HasSuffix(path, ".html") {
			want = http.StatusNotFound
		}
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

func TestCSVStudioPageAndAssets(t *testing.T) {
	rec := httptest.NewRecorder()
	new(API).csvStudio(rec, httptest.NewRequest(http.MethodGet, "/csv", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="create"`) || !strings.Contains(rec.Body.String(), `id="attempts"`) {
		t.Fatalf("CSV studio page = %d", rec.Code)
	}
	for _, path := range []string{"/assets/csv.css", "/assets/csv.js"} {
		rec := httptest.NewRecorder()
		browserAssets().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
}
