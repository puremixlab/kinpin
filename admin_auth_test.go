package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newAdminTestHandler(t *testing.T, password, socialFile string) *hostingHandler {
	t.Helper()
	base, _ := url.Parse(socialTestOrigin)
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	store, err := openStore(filepath.Join(t.TempDir(), "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{
		baseURL:       base,
		token:         socialTestAdmin,
		adminUsername: "ops-admin",
		adminPassword: password,
		socialFile:    socialFile,
		gatewayURL:    gateway,
	}
	return newHandler(cfg, store, newTracker(store, &testNode{}, time.Minute, time.Second), nil).(*hostingHandler)
}

func TestAdminAccountLoginThrottleSessionAndLogout(t *testing.T) {
	dir := t.TempDir()
	unconfigured := newAdminTestHandler(t, "", filepath.Join(dir, "social.json"))

	opts := socialRequest(t, unconfigured, socialTestRequest{path: "/api/v1/auth/session", status: http.StatusOK})
	var optBody struct {
		AdminConfigured bool `json:"adminConfigured"`
	}
	if err := json.Unmarshal(opts.Body.Bytes(), &optBody); err != nil || optBody.AdminConfigured {
		t.Fatalf("expected adminConfigured=false, got %s", opts.Body.String())
	}
	socialRequest(t, unconfigured, socialTestRequest{
		method: http.MethodPost,
		path:   "/api/v1/admin/login",
		body:   `{"username":"ops-admin","password":"any"}`,
		status: http.StatusServiceUnavailable,
	})

	h := newAdminTestHandler(t, "correct-horse-battery-staple", filepath.Join(dir, "social.json"))

	socialRequest(t, h, socialTestRequest{
		method: http.MethodPost,
		path:   "/api/v1/admin/login",
		origin: "https://evil.example",
		body:   `{"username":"ops-admin","password":"correct-horse-battery-staple"}`,
		status: http.StatusForbidden,
	})

	for i := 0; i < adminMaxFailures; i++ {
		socialRequest(t, h, socialTestRequest{
			method: http.MethodPost,
			path:   "/api/v1/admin/login",
			body:   `{"username":"ops-admin","password":"wrong"}`,
			status: http.StatusUnauthorized,
		})
	}
	// After max failures, even correct password is temporarily throttled.
	socialRequest(t, h, socialTestRequest{
		method: http.MethodPost,
		path:   "/api/v1/admin/login",
		body:   `{"username":"ops-admin","password":"correct-horse-battery-staple"}`,
		status: http.StatusTooManyRequests,
	})

	// Clear cooldown to verify normal login flow.
	h.adminAuth.mu.Lock()
	h.adminAuth.blockedUntil = time.Time{}
	h.adminAuth.failures = 0
	h.adminAuth.mu.Unlock()

	loginRes := socialRequest(t, h, socialTestRequest{
		method: http.MethodPost,
		path:   "/api/v1/admin/login",
		body:   `{"username":"ops-admin","password":"correct-horse-battery-staple"}`,
		status: http.StatusOK,
	})
	cookie := socialTestCookie(t, loginRes, "admin-session")
	var loginPayload struct {
		Session adminSessionView `json:"session"`
	}
	if err := json.Unmarshal(loginRes.Body.Bytes(), &loginPayload); err != nil {
		t.Fatal(err)
	}
	if loginPayload.Session.Username != "ops-admin" || loginPayload.Session.Ref == "" {
		t.Fatalf("unexpected login session payload: %s", loginRes.Body.String())
	}
	ref := loginPayload.Session.Ref

	sessRes := socialRequest(t, h, socialTestRequest{path: "/api/v1/auth/session", cookie: cookie, status: http.StatusOK})
	if !strings.Contains(sessRes.Body.String(), `"adminConfigured":true`) || !strings.Contains(sessRes.Body.String(), `"username":"ops-admin"`) {
		t.Fatalf("expected active admin session in auth/session, got %s", sessRes.Body.String())
	}

	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites", cookie: cookie, ref: ref, status: http.StatusOK})
	socialRequest(t, h, socialTestRequest{path: "/api/v1/admin/social", cookie: cookie, ref: ref, status: http.StatusOK})
	socialRequest(t, h, socialTestRequest{path: "/api/v1/admin/social", cookie: cookie, ref: "wrong-ref", status: http.StatusUnauthorized})

	// Logout requires matching session ref.
	socialRequest(t, h, socialTestRequest{method: http.MethodPost, path: "/api/v1/auth/logout", cookie: cookie, ref: "wrong", status: http.StatusUnauthorized})
	socialRequest(t, h, socialTestRequest{method: http.MethodPost, path: "/api/v1/auth/logout", cookie: cookie, ref: ref, status: http.StatusNoContent})
	socialRequest(t, h, socialTestRequest{path: "/api/v1/admin/social", cookie: cookie, status: http.StatusUnauthorized})
}

func TestSocialSettingsPersistenceAndLiveReload(t *testing.T) {
	socialFile := filepath.Join(t.TempDir(), "social.json")
	h := newAdminTestHandler(t, "admin-pass-1234", socialFile)

	// Log in as admin.
	loginRes := socialRequest(t, h, socialTestRequest{
		method: http.MethodPost,
		path:   "/api/v1/admin/login",
		body:   `{"username":"ops-admin","password":"admin-pass-1234"}`,
		status: http.StatusOK,
	})
	cookie := socialTestCookie(t, loginRes, "admin-session")
	var loginPayload struct {
		Session adminSessionView `json:"session"`
	}
	if err := json.Unmarshal(loginRes.Body.Bytes(), &loginPayload); err != nil {
		t.Fatal(err)
	}
	ref := loginPayload.Session.Ref

	// Also simulate a social cookie on the same browser; requests carrying socialRef must not elevate to admin.
	socialCookie := &http.Cookie{
		Name:  "__Host-kinpin-social-session",
		Value: h.social.createSession(socialAccount{provider: "github", hash: "userhash"}, "", time.Now()),
	}
	socialSess := h.social.sessions[socialCookie.Value]
	req := httptest.NewRequest(http.MethodGet, socialTestOrigin+"/api/v1/admin/social", nil)
	req.Header.Set("Origin", socialTestOrigin)
	req.Header.Set("X-Kinpin-Session", socialSess.ref)
	req.AddCookie(cookie)
	req.AddCookie(socialCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when using social session ref for admin endpoint, got %d", rec.Code)
	}

	// Missing secret when creating fails validation.
	socialRequest(t, h, socialTestRequest{
		method: http.MethodPut,
		path:   "/api/v1/admin/social",
		cookie: cookie,
		ref:    ref,
		body:   `{"providers":{"google":{"clientId":"g-client"}}}`,
		status: http.StatusBadRequest,
	})

	// Configure Google and GitHub.
	putRes := socialRequest(t, h, socialTestRequest{
		method: http.MethodPut,
		path:   "/api/v1/admin/social",
		cookie: cookie,
		ref:    ref,
		body:   `{"providers":{"google":{"clientId":"g-client-1","clientSecret":"g-secret-1"},"github":{"clientId":"gh-client-1","clientSecret":"gh-secret-1"}}}`,
		status: http.StatusOK,
	})
	if strings.Contains(putRes.Body.String(), "g-secret-1") || strings.Contains(putRes.Body.String(), "gh-secret-1") {
		t.Fatal("social settings response leaked client secret")
	}

	var settings socialSettingsView
	if err := json.Unmarshal(putRes.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Providers["google"].Configured || !settings.Providers["google"].HasSecret ||
		settings.Providers["google"].ClientID != "g-client-1" ||
		settings.Providers["google"].CallbackURL != socialTestOrigin+"/auth/social/google/callback" {
		t.Fatalf("unexpected google settings view: %+v", settings.Providers["google"])
	}

	// Auth session options now expose google and github live, and /start routes redirect.
	optsRes := socialRequest(t, h, socialTestRequest{path: "/api/v1/auth/session", status: http.StatusOK})
	if !strings.Contains(optsRes.Body.String(), `"google"`) || !strings.Contains(optsRes.Body.String(), `"github"`) {
		t.Fatalf("expected google & github in auth/session providers, got %s", optsRes.Body.String())
	}
	socialRequest(t, h, socialTestRequest{path: "/auth/social/google/start?next=/console", status: http.StatusSeeOther})
	socialRequest(t, h, socialTestRequest{path: "/auth/social/github/start?next=/console", status: http.StatusSeeOther})

	// Update google clientId while omitting clientSecret preserves old secret; clear github.
	socialRequest(t, h, socialTestRequest{
		method: http.MethodPut,
		path:   "/api/v1/admin/social",
		cookie: cookie,
		ref:    ref,
		body:   `{"providers":{"google":{"clientId":"g-client-2","clientSecret":""},"github":{"clear":true}}}`,
		status: http.StatusOK,
	})
	socialRequest(t, h, socialTestRequest{path: "/auth/social/github/start?next=/console", status: http.StatusNotFound})

	// Reopen handler with the same socialFile and verify persistence.
	reloaded := newAdminTestHandler(t, "admin-pass-1234", socialFile)
	optsAfter := socialRequest(t, reloaded, socialTestRequest{path: "/api/v1/auth/session", status: http.StatusOK})
	if !strings.Contains(optsAfter.Body.String(), `"google"`) || strings.Contains(optsAfter.Body.String(), `"github"`) {
		t.Fatalf("expected persisted google only after reload, got %s", optsAfter.Body.String())
	}
	reloaded.social.mu.Lock()
	gCreds := reloaded.social.creds["google"]
	reloaded.social.mu.Unlock()
	if gCreds.id != "g-client-2" || gCreds.secret != "g-secret-1" {
		t.Fatalf("expected preserved google secret after clientId update and reload, got %+v", gCreds)
	}
}
