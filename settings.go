package main

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed settings/home.html settings/index.html settings/settings.css settings/settings.js settings/site.js settings/console.js settings/console-landscape.jpg
var settingsAssets embed.FS

var managementAssets = map[string]struct{ file, mediaType string }{
	"/":                      {"home.html", "text/html"},
	"/activate":              {"index.html", "text/html"},
	"/console":               {"index.html", "text/html"},
	"/console/sites":         {"index.html", "text/html"},
	"/console/access":        {"index.html", "text/html"},
	"/settings":              {"index.html", "text/html"},
	"/settings.css":          {"settings.css", "text/css"},
	"/settings.js":           {"settings.js", "text/javascript"},
	"/console.js":            {"console.js", "text/javascript"},
	"/site.js":               {"site.js", "text/javascript"},
	"/console-landscape.jpg": {"console-landscape.jpg", "image/jpeg"},
}

func publicAdminPath(path string) bool {
	switch path {
	case "/healthz", "/api/v1/sites/wallet/challenge", "/api/v1/sites/wallet/verify":
		return true
	default:
		_, ok := managementAssets[path]
		return ok
	}
}

func (s *hostingHandler) registerSettingsPage() {
	for path, asset := range managementAssets {
		pattern := path
		if path == "/" {
			pattern = "/{$}"
		}
		s.admin.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			content, err := settingsAssets.ReadFile("settings/" + asset.file)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			mediaType := asset.mediaType
			if strings.HasPrefix(mediaType, "text/") {
				mediaType += "; charset=utf-8"
			}
			w.Header().Set("Content-Type", mediaType)
			policy := "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
			if path == "/" {
				policy += "; img-src 'self'"
			}
			w.Header().Set("Content-Security-Policy", policy)
			if path != "/" {
				w.Header().Set("X-Robots-Tag", "noindex")
			}
			if r.Method != http.MethodHead {
				_, _ = w.Write(content)
			}
		})
	}
}
