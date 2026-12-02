package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

type gatewayRequestKey struct{}

type gatewayRequest struct {
	versionPath string
	contentPath string
	query       string
	immutable   bool
}

func (s *hostingHandler) serveSite(w http.ResponseWriter, r *http.Request, label string) {
	slug, id, immutable := strings.Cut(label, "--")
	if !validSlug(slug) || (immutable && !snapshotPattern.MatchString(id)) {
		http.NotFound(w, r)
		return
	}
	entry, ok := s.store.get(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.serveSnapshot(w, r, entry, id, immutable)
}

func (s *hostingHandler) serveENSGateway(w http.ResponseWriter, r *http.Request, source string) {
	entry, ok := s.store.gatewaySite(source)
	if ok && entry.ActiveID != "" && entry.ActiveENSTarget != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		target, err := s.tracker.node.ensTarget(ctx, source, false)
		// A retained snapshot is eligible only while ENS still points to its source.
		if err == nil && target == entry.ActiveENSTarget {
			s.serveSnapshot(w, r, entry, "", false)
			return
		}
	}
	// The gateway proxy will handle names without an eligible snapshot normally.
	w.WriteHeader(http.StatusMisdirectedRequest)
}

func (s *hostingHandler) serveSnapshot(w http.ResponseWriter, r *http.Request, entry site, id string, immutable bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "此站点仅支持读取。", http.StatusMethodNotAllowed)
		return
	}
	if !immutable {
		id = entry.ActiveID
		if id == "" {
			w.Header().Set("Retry-After", "30")
			http.Error(w, "这个站点正在等待首个完整快照，请稍后重试。", http.StatusServiceUnavailable)
			return
		}
	}
	version, ok := entry.findSnapshot(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	requestPath := r.URL.Path
	if strings.Contains(requestPath, "\\") || strings.IndexFunc(requestPath, unicode.IsControl) >= 0 {
		http.Error(w, "无效的站点路径。", http.StatusBadRequest)
		return
	}
	for _, segment := range strings.Split(requestPath, "/") {
		if segment == "." || segment == ".." {
			http.Error(w, "无效的站点路径。", http.StatusBadRequest)
			return
		}
	}
	contentPath := path.Join(version.Path, requestPath)
	if requestPath == "" || strings.HasSuffix(requestPath, "/") {
		contentPath += "/"
	}

	info := gatewayRequest{
		versionPath: version.Path, contentPath: contentPath,
		immutable: immutable, query: r.URL.RawQuery,
	}
	w.Header().Del("Cache-Control")
	w.Header().Del("X-Content-Type-Options")
	w.Header().Set("X-Kinpin-Snapshot", version.ID)
	s.gateway.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), gatewayRequestKey{}, info)))
}

func newGatewayProxy(cfg config, transport http.RoundTripper) http.Handler {
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			info := r.In.Context().Value(gatewayRequestKey{}).(gatewayRequest)
			r.SetURL(cfg.gatewayURL)
			r.Out.Host = cfg.gatewayHost
			r.Out.URL.Path = info.contentPath
			r.Out.URL.RawPath = ""
			r.Out.URL.RawQuery = ""
			r.Out.URL.ForceQuery = false
			r.Out.Body = nil
			r.Out.ContentLength = 0
			r.Out.Trailer = nil
			r.Out.Header = selectedHeaders(r.In.Header,
				"Range", "If-Range", "If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since")
		},
		ModifyResponse: func(response *http.Response) error {
			info := response.Request.Context().Value(gatewayRequestKey{}).(gatewayRequest)
			response.Header = selectedHeaders(response.Header, "Accept-Ranges", "Content-Disposition",
				"Content-Encoding", "Content-Length", "Content-Range", "Content-Type", "ETag", "Last-Modified", "Location")
			if location := response.Header.Get("Location"); location != "" {
				publicLocation, err := publicLocation(location, info)
				if err != nil {
					return err
				}
				response.Header.Set("Location", publicLocation)
			}
			cacheControl := "no-store"
			if info.immutable && (response.StatusCode == http.StatusOK ||
				response.StatusCode == http.StatusPartialContent || response.StatusCode == http.StatusNotModified) {
				cacheControl = "public, max-age=31536000, immutable"
			}
			response.Header.Set("Cache-Control", cacheControl)
			response.Header.Set("X-Content-Type-Options", "nosniff")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "暂时无法读取站点快照，请稍后重试。", http.StatusBadGateway)
		},
	}
}

func selectedHeaders(input http.Header, keys ...string) http.Header {
	result := make(http.Header, len(keys))
	for _, key := range keys {
		for _, value := range input.Values(key) {
			result.Add(key, value)
		}
	}
	return result
}

func publicLocation(raw string, info gatewayRequest) (string, error) {
	location, err := url.Parse(raw)
	if err != nil || location.Opaque != "" {
		return "", errors.New("invalid redirect from Kubo")
	}
	publicPath, ok := strings.CutPrefix(location.Path, info.versionPath)
	if !ok || (publicPath != "" && !strings.HasPrefix(publicPath, "/")) {
		return "", errors.New("Kubo redirect points outside the snapshot")
	}
	if publicPath == "" {
		publicPath = "/"
	}
	if strings.HasPrefix(publicPath, "//") {
		return "", errors.New("Kubo redirect has an ambiguous public path")
	}
	return (&url.URL{Path: publicPath, RawQuery: info.query}).String(), nil
}
