// Package web embeds the notify-hub browser console.
package web

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed index.html app.js styles.css favicon.svg
var assets embed.FS

var contentTypes = map[string]string{
	"/index.html":  "text/html; charset=utf-8",
	"/app.js":      "text/javascript; charset=utf-8",
	"/styles.css":  "text/css; charset=utf-8",
	"/favicon.svg": "image/svg+xml",
}

// Handler serves the embedded static console. Only the known asset paths are
// exposed; routing inside the console is handled client-side with hash URLs.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		contentType, ok := contentTypes[path]
		if !ok {
			http.NotFound(w, r)
			return
		}

		data, err := assets.ReadFile(strings.TrimPrefix(path, "/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(data)
	})
}
