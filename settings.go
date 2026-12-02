package main

import (
	"embed"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
)

//go:embed settings/home.css settings/home.js settings/kinpin-estuary.webp
//go:embed settings/home.html settings/index.html settings/settings.css settings/console.css settings/settings.js settings/site.js settings/console.js
var settingsAssets embed.FS

var managementAssets = map[string]struct{ file, mediaType string }{
	"/":                    {"home.html", "text/html"},
	"/activate":            {"index.html", "text/html"},
	"/console":             {"index.html", "text/html"},
	"/console/sites":       {"index.html", "text/html"},
	"/console/access":      {"index.html", "text/html"},
	"/settings":            {"index.html", "text/html"},
	"/home.css":            {"home.css", "text/css"},
	"/home.js":             {"home.js", "text/javascript"},
	"/kinpin-estuary.webp": {"kinpin-estuary.webp", "image/webp"},
	"/settings.css":        {"settings.css", "text/css"},
	"/console.css":         {"console.css", "text/css"},
	"/settings.js":         {"settings.js", "text/javascript"},
	"/console.js":          {"console.js", "text/javascript"},
	"/site.js":             {"site.js", "text/javascript"},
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
	assets := fs.FS(settingsAssets)
	if os.Getenv("KINPIN_DEV_ASSETS") == "1" {
		host, _, _ := net.SplitHostPort(s.cfg.listen)
		if net.ParseIP(host).IsLoopback() {
			assets = os.DirFS(".")
		}
	}
	for path, asset := range managementAssets {
		pattern := path
		if path == "/" {
			pattern = "/{$}"
		}
		s.admin.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			content, err := fs.ReadFile(assets, "settings/"+asset.file)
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
