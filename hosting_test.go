package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testNode struct {
	candidate  snapshot
	resolveErr error
	verifyErr  error
	target     string
	targetErr  error
}

func (n *testNode) resolve(context.Context, string) (snapshot, error) {
	return n.candidate, n.resolveErr
}

func (n *testNode) pinAndVerify(context.Context, snapshot) error {
	return n.verifyErr
}

func (n *testNode) ensTarget(context.Context, string, bool) (string, error) {
	return n.target, n.targetErr
}

type testTransport func(*http.Request) (*http.Response, error)

func (t testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t(r)
}

func TestHostingKeepsVerifiedSiteAcrossFailedUpdates(t *testing.T) {
	const (
		origin = "https://hosting.example"
		api    = origin + "/api/v1/sites"
		slug   = "puremix"
		token  = "local-regression-test-token-0123456789"
	)
	first, err := snapshotFromPath("/ipfs/QmT5NvUtoM5nWFfrQdVrFtvGfKFmG7AHE8P34isapyhCxX")
	if err != nil {
		t.Fatal(err)
	}
	second, err := snapshotFromPath("/ipfs/QmdfSXVWSmawQBDP1XR5DkrU5i7JRKXfqa4FftVY99Pix1")
	if err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(t.TempDir(), "sites.json")
	store, err := openStore(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	node := &testNode{candidate: first}
	tracker := newTracker(store, node, time.Minute, time.Second)
	baseURL, _ := url.Parse(origin)
	gatewayURL, _ := url.Parse("http://127.0.0.1:8080")
	cfg := config{baseURL: baseURL, token: token, gatewayURL: gatewayURL, gatewayHost: "local-gateway"}
	transport := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.Host != cfg.gatewayHost || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Errorf("unexpected upstream request: %s %s", r.Host, r.URL)
		}
		return &http.Response{
			Request: r, StatusCode: http.StatusOK,
			Header: http.Header{"Content-Type": {"text/html"}},
			Body:   io.NopCloser(strings.NewReader(r.URL.Path)),
		}, nil
	})
	handler := newHandler(cfg, store, tracker, transport)
	do := func(method, target, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, target, recorder.Code, recorder.Body)
		}
		return recorder
	}
	view := func(status string, active snapshot, count int) siteView {
		t.Helper()
		var current siteView
		recorder := do(http.MethodGet, api+"/"+slug, "", http.StatusOK)
		if err := json.NewDecoder(recorder.Body).Decode(&current); err != nil {
			t.Fatal(err)
		}
		if current.Status != status || current.Current == nil || current.Current.ID != active.ID ||
			len(current.Snapshots) != count {
			t.Fatalf("unexpected site state: %+v", current)
		}
		return current
	}
	assertVersion := func(target string, version snapshot, cache string) {
		t.Helper()
		response := do(http.MethodGet, target+"?format=car", "", http.StatusOK)
		if response.Body.String() != version.Path+"/" || response.Header().Get("Cache-Control") != cache {
			t.Fatalf("unexpected hosted response: %q, cache %q", response.Body, response.Header().Get("Cache-Control"))
		}
	}
	syncNow := func() {
		do(http.MethodPost, api+"/"+slug+"/sync", "", http.StatusAccepted)
		tracker.scan(context.Background())
	}

	do(http.MethodPost, api, `{"slug":"puremix","source":"puremix.eth"}`, http.StatusCreated)
	do(http.MethodGet, "https://puremix.hosting.example/", "", http.StatusServiceUnavailable)
	tracker.scan(context.Background())
	ready := view("ready", first, 1)

	node.candidate = second
	node.verifyErr = errors.New("missing index")
	syncNow()
	degraded := view("degraded", first, 1)
	if degraded.Observed != second.Path || degraded.LastError != "missing index" {
		t.Fatalf("new candidate failure was not recorded: %+v", degraded)
	}
	assertVersion(ready.URL, first, "no-store")

	node.verifyErr = nil
	syncNow()
	view("ready", second, 2)
	assertVersion(ready.Current.URL, first, "public, max-age=31536000, immutable")

	node.candidate = snapshot{}
	node.resolveErr = errors.New("name expired")
	syncNow()
	view("degraded", second, 2)

	reopened, err := openStore(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	handler = newHandler(cfg, reopened, newTracker(reopened, node, time.Minute, time.Second), transport)
	view("degraded", second, 2)
	assertVersion(ready.URL, second, "no-store")
	assertVersion(ready.Current.URL, first, "public, max-age=31536000, immutable")
}

func TestPublicHostSuffixUsesAnIndependentDNSName(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	const slug = "puremix"
	const origin = "https://pin.ethna.me"
	const token = "an-administrator-testing-token-32"
	version, err := snapshotFromPath("/ipfs/QmdfSXVWSmawQBDP1XR5DkrU5i7JRKXfqa4FftVY99Pix1")
	if err != nil {
		t.Fatal(err)
	}
	entry, _, err := store.add(slug, "puremix.eth")
	if err != nil {
		t.Fatal(err)
	}
	tracker := newTracker(store, &testNode{candidate: version}, time.Minute, time.Second)
	tracker.check(context.Background(), entry)
	baseURL, _ := url.Parse(origin)
	gatewayURL, _ := url.Parse("http://127.0.0.1:8080")
	cfg := config{baseURL: baseURL, publicHostSuffix: "--pin.ethna.me", token: token, gatewayURL: gatewayURL}
	handler := newHandler(cfg, store, tracker, testTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			Request: r, StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}},
			Body: io.NopCloser(strings.NewReader(r.URL.Path)),
		}, nil
	}))
	adminRequest := httptest.NewRequest(http.MethodGet, origin+"/api/v1/sites/"+slug, nil)
	adminRequest.Header.Set("Authorization", "Bearer "+token)
	adminResponse := httptest.NewRecorder()
	handler.ServeHTTP(adminResponse, adminRequest)
	var view siteView
	if err := json.Unmarshal(adminResponse.Body.Bytes(), &view); adminResponse.Code != http.StatusOK || err != nil {
		t.Fatalf("site status returned %d: %s", adminResponse.Code, adminResponse.Body)
	}
	stableURL := "https://puremix--pin.ethna.me/"
	snapshotURL := "https://puremix--" + version.ID + "--pin.ethna.me/"
	if view.URL != stableURL || view.Current == nil || view.Current.URL != snapshotURL {
		t.Fatalf("unexpected site URLs: %+v", view)
	}
	for _, publicURL := range []string{stableURL, snapshotURL} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, publicURL, nil))
		if response.Code != http.StatusOK || response.Body.String() != version.Path+"/" {
			t.Fatalf("public URL %s returned %d: %s", publicURL, response.Code, response.Body)
		}
	}
}

func TestScopedGatewaySettingUsesVerifiedSnapshotWhileIPNSIsUnavailable(t *testing.T) {
	const (
		origin = "https://pin.ethna.me"
		api    = origin + "/api/v1/sites"
		admin  = "an-administrator-testing-token-32"
		public = "https://puremix.ethna.me/"
		slug   = "customer-site"
		target = "/ipns/k51qzi5uqu5dibskauhaqkm0kc5esm5p4v5nu7xvy9zfjnybyqydc73qi5g16w"
	)
	key := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	stateFile := filepath.Join(t.TempDir(), "sites.json")
	store, err := openStore(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	version, err := snapshotFromPath("/ipfs/QmT5NvUtoM5nWFfrQdVrFtvGfKFmG7AHE8P34isapyhCxX")
	if err != nil {
		t.Fatal(err)
	}
	version.ensTarget = target
	node := &testNode{candidate: version, target: target}
	tracker := newTracker(store, node, time.Minute, time.Second)
	baseURL, _ := url.Parse(origin)
	gatewayURL, _ := url.Parse("http://127.0.0.1:8080")
	cfg := config{baseURL: baseURL, publicHostSuffix: "--pin.ethna.me", ensGatewayDomain: "ethna.me", token: admin, gatewayURL: gatewayURL}
	transport := testTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			Request: r, StatusCode: http.StatusOK,
			Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(r.URL.Path)),
		}, nil
	})
	handler := newHandler(cfg, store, tracker, transport)
	do := func(method, url, token, body string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, url, strings.NewReader(body))
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != expected {
			t.Fatalf("%s %s returned %d: %s", method, url, response.Code, response.Body)
		}
		return response
	}
	do(http.MethodGet, origin+"/settings", "", "", http.StatusOK)
	do(http.MethodGet, api, "", "", http.StatusUnauthorized)
	do(http.MethodPost, api, admin, `{"slug":"customer-site","source":"puremix.eth"}`, http.StatusCreated)
	do(http.MethodPost, api, admin, `{"slug":"different-site","source":"puremix.eth"}`, http.StatusCreated)
	stale, _ := store.get(slug)
	do(http.MethodPut, api+"/"+slug+"/access", admin, `{"token":"`+key+`"}`, http.StatusNoContent)
	do(http.MethodPut, api+"/different-site/access", admin, `{"token":"`+key+`"}`, http.StatusConflict)
	do(http.MethodPost, api, key, `{"slug":"third-site","source":"example.eth"}`, http.StatusForbidden)
	do(http.MethodGet, api+"/different-site", key, "", http.StatusNotFound)
	do(http.MethodPost, api+"/different-site/sync", key, "", http.StatusNotFound)
	do(http.MethodPut, api+"/different-site/settings", key, `{"gatewayEnabled":true}`, http.StatusNotFound)
	do(http.MethodPut, api+"/"+slug+"/access", key, `{"token":""}`, http.StatusForbidden)

	var visible []siteView
	response := do(http.MethodGet, api, key, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &visible); err != nil || len(visible) != 1 || visible[0].Slug != slug {
		t.Fatalf("scoped list: %s", response.Body)
	}
	do(http.MethodGet, public, "", "", http.StatusMisdirectedRequest)
	do(http.MethodPut, api+"/"+slug+"/settings", key, `{}`, http.StatusBadRequest)
	do(http.MethodPut, api+"/"+slug+"/settings", key, `{"gatewayEnabled":true}`, http.StatusOK)
	do(http.MethodPut, api+"/different-site/settings", admin, `{"gatewayEnabled":true}`, http.StatusConflict)
	do(http.MethodGet, public, "", "", http.StatusMisdirectedRequest)

	tracker.check(context.Background(), stale)
	reopened, err := openStore(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(stateFile)
	if err != nil || strings.Contains(string(data), key) {
		t.Fatalf("persisted token must be hashed: %v", err)
	}
	tracker = newTracker(reopened, node, time.Minute, time.Second)
	handler = newHandler(cfg, reopened, tracker, transport)
	do(http.MethodGet, api+"/"+slug, key, "", http.StatusOK)
	entry, _ := reopened.get(slug)
	node.resolveErr = errors.New("IPNS record unavailable")
	tracker.check(context.Background(), entry)
	for _, requestPath := range []string{"", "assets/cover.png"} {
		response := do(http.MethodGet, public+requestPath, "", "", http.StatusOK)
		if response.Header().Get("X-Kinpin-Snapshot") != version.ID || response.Body.String() != version.Path+"/"+requestPath {
			t.Fatalf("unexpected gateway response: %s", response.Body)
		}
	}
	node.targetErr = errors.New("ENS resolver unavailable")
	do(http.MethodGet, public, "", "", http.StatusMisdirectedRequest)
	node.targetErr = nil
	node.target = "/ipfs/QmdfSXVWSmawQBDP1XR5DkrU5i7JRKXfqa4FftVY99Pix1"
	do(http.MethodGet, public, "", "", http.StatusMisdirectedRequest)
	do(http.MethodGet, "https://customer-site--pin.ethna.me/", "", "", http.StatusOK)
	node.target = target
	do(http.MethodPut, api+"/"+slug+"/settings", key, `{"gatewayEnabled":false}`, http.StatusOK)
	do(http.MethodGet, public, "", "", http.StatusMisdirectedRequest)
	do(http.MethodPut, api+"/"+slug+"/access", admin, `{"token":""}`, http.StatusNoContent)
	do(http.MethodGet, api, key, "", http.StatusUnauthorized)
}
