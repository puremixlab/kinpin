package main

import (
	"bytes"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed settings/home.css settings/home.js settings/assets
//go:embed settings/home.html settings/index.html settings/brand.html settings/settings.css settings/console.css settings/settings.js settings/site.js settings/console.js settings/brand.js settings/social-admin.js settings/comments-page.js settings/account.js settings/form-kit.js settings/quota-kit.js settings/admin-activation.js
var settingsAssets embed.FS

var managementAssets = map[string]struct{ file, mediaType string }{
	"/":                 {"home.html", "text/html"},
	"/sites":            {"home.html", "text/html"},
	"/sites/":           {"home.html", "text/html"},
	"/activate":         {"index.html", "text/html"},
	"/admin":            {"index.html", "text/html"},
	"/console":          {"index.html", "text/html"},
	"/console/sites":    {"index.html", "text/html"},
	"/console/comments": {"index.html", "text/html"},
	"/console/access":   {"index.html", "text/html"},
	"/settings":         {"index.html", "text/html"},
	"/home.css":         {"home.css", "text/css"},
	"/home.js":          {"home.js", "text/javascript"},
	"/settings.css":     {"settings.css", "text/css"},
	"/console.css":      {"console.css", "text/css"},
	"/settings.js":      {"settings.js", "text/javascript"},
	"/console.js":       {"console.js", "text/javascript"},
	"/site.js":          {"site.js", "text/javascript"},
	"/brand.js":         {"brand.js", "text/javascript"},
	"/social-admin.js":  {"social-admin.js", "text/javascript"},
	"/comments-page.js": {"comments-page.js", "text/javascript"},
	"/account.js":       {"account.js", "text/javascript"},
	"/form-kit.js":      {"form-kit.js", "text/javascript"},
	"/quota-kit.js":     {"quota-kit.js", "text/javascript"},
	"/admin-activation.js": {"admin-activation.js", "text/javascript"},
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
	case "/api/v1/auth/session", "/api/v1/auth/logout", "/api/v1/admin/login":
		return true
	case "/brand.css", "/brand/logo", "/brand/favicon":
		return true
	default:
		_, ok := managementAssets[path]
		return ok || strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/auth/social/")
	}
}

func parseSettingsHTML(assets fs.FS, filename string) (*template.Template, error) {
	return template.ParseFS(assets, "settings/"+filename, "settings/brand.html")
}

func (s *hostingHandler) registerSettingsPage() {
	assets := fs.FS(settingsAssets)
	reload := false
	if os.Getenv("KINPIN_DEV_ASSETS") == "1" {
		host, _, _ := net.SplitHostPort(s.cfg.listen)
		if net.ParseIP(host).IsLoopback() {
			assets = os.DirFS(".")
			reload = true
		}
	}
	pages := make(map[string]*template.Template, 2)
	if !reload {
		for _, filename := range []string{"home.html", "index.html"} {
			page, err := parseSettingsHTML(assets, filename)
			if err != nil {
				log.Printf("render %s: %v", filename, err)
				continue
			}
			pages[filename] = page
		}
	}
	for path, asset := range managementAssets {
		pattern := "GET " + path
		if strings.HasSuffix(path, "/") {
			pattern += "{$}"
		}
		s.admin.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var content []byte
			if asset.mediaType == "text/html" {
				page := pages[asset.file]
				var err error
				if reload {
					page, err = parseSettingsHTML(assets, asset.file)
				}
				var out bytes.Buffer
				if page != nil {
					err = page.Execute(&out, s.brand.theme().page)
				}
				if err != nil || page == nil {
					log.Printf("render %s: %v", asset.file, err)
					http.Error(w, "page unavailable", http.StatusInternalServerError)
					return
				}
				content = out.Bytes()
			} else {
				var err error
				content, err = fs.ReadFile(assets, "settings/"+asset.file)
				if err != nil {
					http.NotFound(w, r)
					return
				}
			}
			mediaType := asset.mediaType
			if strings.HasPrefix(mediaType, "text/") {
				mediaType += "; charset=utf-8"
			}
			w.Header().Set("Content-Type", mediaType)
			policy := "default-src 'none'; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
			scriptSources, connectSources := "'self'", "'self'"
			if asset.mediaType == "text/html" {
				scriptSources += " https://static.cloudflareinsights.com"
				connectSources += " https://cloudflareinsights.com"
				policy += "; img-src 'self'; font-src 'self'"
				if asset.file == "home.html" {
					policy += "; media-src 'self'"
				}
			}
			w.Header().Set("Content-Security-Policy", policy+"; script-src "+scriptSources+"; connect-src "+connectSources)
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
