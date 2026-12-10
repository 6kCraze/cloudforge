package httpapi

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed web/*
var webFiles embed.FS

func (a *API) browserApp(w http.ResponseWriter, r *http.Request) {
	serveBrowserPage(w, "web/index.html")
}

func (a *API) processingStudio(w http.ResponseWriter, r *http.Request) {
	serveBrowserPage(w, "web/studio.html")
}

func (a *API) csvStudio(w http.ResponseWriter, r *http.Request) {
	serveBrowserPage(w, "web/csv.html")
}

func serveBrowserPage(w http.ResponseWriter, path string) {
	page, err := webFiles.ReadFile(path)
	if err != nil {
		http.Error(w, "browser application unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; style-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	_, _ = w.Write(page)
}

func browserAssets() http.Handler {
	assets, _ := fs.Sub(webFiles, "web")
	files := http.StripPrefix("/assets/", http.FileServer(http.FS(assets)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/assets/app.css" && r.URL.Path != "/assets/app.js" && r.URL.Path != "/assets/icon.svg" && r.URL.Path != "/assets/studio.css" && r.URL.Path != "/assets/studio.js" && r.URL.Path != "/assets/csv.js" && r.URL.Path != "/assets/csv.css" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}
