package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestPublicLandingAndWorkbenchRoutes(t *testing.T) {
	base, _ := url.Parse("https://pin.example")
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	handler := newHandler(config{baseURL: base, gatewayURL: gateway}, nil, nil, nil)
	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, base.String()+path, nil)
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	for _, path := range []string{"/", "/sites", "/sites/"} {
		res := get(path, nil)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `href="/activate"`) ||
			!strings.Contains(res.Body.String(), `href="/console"`) {
			t.Errorf("%s should serve the landing page with same-origin entry points, got %d", path, res.Code)
		}
		policy := res.Header().Get("Content-Security-Policy")
		for _, directive := range []string{"img-src 'self'", "font-src 'self'", "media-src 'self'"} {
			if !strings.Contains(policy, directive) {
				t.Errorf("%s does not allow %s", path, directive)
			}
		}
	}
	for _, path := range []string{"/activate", "/admin", "/console", "/console/sites", "/console/comments", "/console/access", "/settings"} {
		res := get(path, nil)
		body := res.Body.String()
		if res.Code != http.StatusOK || !strings.Contains(body, `src="/settings.js"`) {
			t.Errorf("%s should open the workbench shell, got %d", path, res.Code)
		}
		if !strings.Contains(body, `id="login-panel" aria-labelledby="login-title" hidden`) ||
			!strings.Contains(body, `id="session-loading"`) {
			t.Errorf("%s should keep the login form hidden while the browser checks the session", path)
		}
	}

	for _, path := range []string{"/", "/console", "/settings.js"} {
		script := "script-src 'self'"
		connect := "connect-src 'self'"
		if path != "/settings.js" {
			script += " https://static.cloudflareinsights.com"
			connect += " https://cloudflareinsights.com"
		}
		policy := strings.Split(get(path, nil).Header().Get("Content-Security-Policy"), "; ")
		if !slices.Contains(policy, script) || !slices.Contains(policy, connect) {
			t.Errorf("%s served unexpected script or connection sources: %v", path, policy)
		}
	}

	res := get("/assets/landing/sites-loop.mp4", map[string]string{"Range": "bytes=0-15"})
	if res.Code != http.StatusPartialContent || res.Body.Len() != 16 || res.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("video range request returned %d, %d bytes, content type %q", res.Code, res.Body.Len(), res.Header().Get("Content-Type"))
	}
	for _, path := range []string{"/assets/", "/assets/icons/", "/assets/missing.webp", "/assets/%2e%2e/home.html"} {
		if res := get(path, nil); res.Code != http.StatusNotFound {
			t.Errorf("%s should not expose a directory or private file, got %d", path, res.Code)
		}
	}
	if res := get("/api/v1/sites", nil); res.Code != http.StatusUnauthorized {
		t.Errorf("site management API should require authentication, got %d", res.Code)
	}
}
