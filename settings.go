package main

import (
	"embed"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed settings/home.css settings/home.js settings/assets
//go:embed settings/home.html settings/index.html settings/settings.css settings/console.css settings/settings.js settings/site.js settings/console.js
var settingsAssets embed.FS

var managementAssets = map[string]struct{ file, mediaType string }{
	"/":               {"home.html", "text/html"},
	"/sites":          {"home.html", "text/html"},
	"/sites/":         {"home.html", "text/html"},
	"/activate":       {"index.html", "text/html"},
	"/console":        {"index.html", "text/html"},
	"/console/sites":  {"index.html", "text/html"},
	"/console/access": {"index.html", "text/html"},
	"/settings":       {"index.html", "text/html"},
	"/home.css":       {"home.css", "text/css"},
	"/home.js":        {"home.js", "text/javascript"},
	"/settings.css":   {"settings.css", "text/css"},
	"/console.css":    {"console.css", "text/css"},
	"/settings.js":    {"settings.js", "text/javascript"},
	"/console.js":     {"console.js", "text/javascript"},
	"/site.js":        {"site.js", "text/javascript"},
}

var publicMediaTypes = map[string]string{
	".mp4":   "video/mp4",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".txt":   "text/plain; charset=utf-8",
	".webp":  "image/webp",
	".woff2": "font/woff2",
}

func publicAdminPath(path string) bool {
	switch path {
	case "/healthz", "/api/v1/sites/wallet/challenge", "/api/v1/sites/wallet/verify":
		return true
	case "/api/v1/auth/session", "/api/v1/auth/logout":
		return true
	default:
		_, ok := managementAssets[path]
		return ok || strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/auth/social/")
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
		pattern := "GET " + path
		if strings.HasSuffix(path, "/") {
			pattern += "{$}"
		}
		s.admin.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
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
			if asset.mediaType == "text/html" {
				policy += "; img-src 'self'; font-src 'self'"
				if asset.file == "home.html" {
					policy += "; media-src 'self'"
				}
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
	s.admin.HandleFunc("GET /assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		mediaType := publicMediaTypes[path.Ext(name)]
		if !fs.ValidPath(name) || mediaType == "" {
			http.NotFound(w, r)
			return
		}
		file, err := assets.Open("settings/assets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		content, seekable := file.(io.ReadSeeker)
		if err != nil || !info.Mode().IsRegular() || !seekable {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		http.ServeContent(w, r, name, info.ModTime(), content)
	})
}
