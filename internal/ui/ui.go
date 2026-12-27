// Package ui provides the shared browser language controls and message catalogs.
package ui

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed *.js
var assets embed.FS

// ServeJS serves a fixed, caller-approved module on either portal.
func ServeJS(w http.ResponseWriter, r *http.Request) {
	data, err := assets.ReadFile(strings.TrimPrefix(r.URL.Path, "/ui/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(data)
}
