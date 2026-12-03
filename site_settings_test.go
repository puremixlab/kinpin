package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const siteSettingsOrigin = "https://pin.ethna.me"
const siteSettingsAdmin = "fixture-site-settings-admin-token-32"

func siteSettingsTestHandler(store *siteStore) *hostingHandler {
	base, _ := url.Parse(siteSettingsOrigin)
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	cfg := config{baseURL: base, token: siteSettingsAdmin, publicHostSuffix: "--pin.ethna.me",
		gatewayURL: gateway, ensGatewayDomain: "ethna.me"}
	return newHandler(cfg, store, newTracker(store, &testNode{}, time.Minute, time.Second),
		testTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				Request: r, StatusCode: http.StatusOK, Header: make(http.Header),
				Body: io.NopCloser(strings.NewReader(r.URL.Path)),
			}, nil
		}))
}

func requestSiteSettings(t *testing.T, handler http.Handler, method, address, token, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, address, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s returned %d, want %d: %s", method, address, response.Code, want, response.Body)
	}
	return response
}

func TestSiteInformationUpdateKeepsHistoryAndIgnoresStaleChecks(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, dbFile)
	handler := siteSettingsTestHandler(store)
	endpoint := siteSettingsOrigin + "/api/v1/sites/editorial/settings"
	first := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	second := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	firstHash, _ := customerTokenHash(first)
	secondHash, _ := customerTokenHash(second)
	// Use normalized token encodings and seed two separate site accounts.
	for _, item := range []struct{ slug, source, hash string }{
		{"editorial", "old.eth", firstHash}, {"second", "taken.eth", secondHash},
	} {
		if _, _, err := store.add(item.slug, item.source); err != nil {
			t.Fatal(err)
		}
		if err := store.setToken(item.slug, storedSiteToken{hash: item.hash}); err != nil {
			t.Fatal(err)
		}
		requestSiteSettings(t, handler, http.MethodPut, siteSettingsOrigin+"/api/v1/sites/"+item.slug+"/settings",
			siteSettingsAdmin, `{"gatewayEnabled":true}`, http.StatusOK)
	}
	entry, _ := store.get("editorial")
	version, err := snapshotFromPath("/ipfs/QmT5NvUtoM5nWFfrQdVrFtvGfKFmG7AHE8P34isapyhCxX")
	if err != nil {
		t.Fatal(err)
	}
	checked := time.Now().UTC()
	entry.ActiveID = version.ID
	entry.ActiveENSTarget = version.Path
	entry.Snapshots = []snapshot{version}
	entry.LastChecked = &checked
	if err := store.saveSync(entry); err != nil {
		t.Fatal(err)
	}
	stale, _ := store.get("editorial")

	requestSiteSettings(t, handler, http.MethodPut, endpoint, second, `{"displayName":"wrong account"}`, http.StatusNotFound)
	requestSiteSettings(t, handler, http.MethodPut, endpoint, first, `{"source":"https://unrelated.example"}`, http.StatusBadRequest)
	requestSiteSettings(t, handler, http.MethodPut, endpoint, first, `{"displayName":"uncommitted","source":"taken.eth"}`, http.StatusConflict)
	entry, _ = store.get("editorial")
	if entry.DisplayName != "" || entry.Source != "old.eth" {
		t.Fatal("a conflicting gateway update partially changed the site")
	}
	response := requestSiteSettings(t, handler, http.MethodPut, endpoint, first,
		`{"displayName":"  新站点  ","source":"NEW.ETH."}`, http.StatusOK)
	var updated siteView
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.DisplayName != "新站点" || updated.Source != "new.eth" || updated.Status != "syncing" ||
		updated.Gateway == nil || updated.Gateway.URL != "https://new.ethna.me/" || !updated.Gateway.Enabled ||
		updated.Current == nil || updated.Current.ID != version.ID || len(updated.Snapshots) != 1 {
		t.Fatalf("unexpected updated site: %+v", updated)
	}
	requestSiteSettings(t, handler, http.MethodPut, endpoint, first, `{"source":"old.eth"}`, http.StatusOK)
	stale.LastError = "obsolete check"
	if err := store.saveSync(stale); err != nil {
		t.Fatal(err)
	}
	entry, _ = store.get("editorial")
	if entry.DisplayName != "新站点" || entry.ActiveENSTarget != "" || entry.LastChecked != nil || entry.LastError != "" {
		t.Fatal("a stale check replaced the latest site information")
	}
	older := requestSiteSettings(t, handler, http.MethodGet, updated.Current.URL, "", "", http.StatusOK)
	if older.Header().Get("X-Kinpin-Snapshot") != version.ID {
		t.Fatal("editing site information broke the historical snapshot URL")
	}
	reopened := openTestSiteStore(t, dbFile)
	persisted, _ := reopened.get("editorial")
	if persisted.Source != "old.eth" || persisted.DisplayName != "新站点" || len(persisted.Snapshots) != 1 {
		t.Fatal("site edits or history did not survive reopening SQLite")
	}
}

func TestDeletingSiteProtectsOtherAccountsAndKeepsActivationSingleUse(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, dbFile)
	handler := siteSettingsTestHandler(store)
	const wallet = "0x7e5f4552091a69125d5dfcb7b8c2659029395bdf"
	const otherWallet = "0x0000000000000000000000000000000000000001"
	const slug = "typo"
	const oldToken = "kp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const activationID = "redeemed-activation"
	tokenHash, ok := customerTokenHash(oldToken)
	if !ok {
		t.Fatal("invalid test token")
	}
	siteOwner := siteAccess{wallet: wallet}
	old, _, err := store.redeem(slug, "writer.eth", siteOwner, activationID, storedSiteToken{hash: tokenHash})
	if err != nil {
		t.Fatal(err)
	}
	session := func(address string) string {
		t.Helper()
		sealed, err := handler.cfg.sealWallet(walletSessionPurpose,
			walletSession{Address: address, ExpiresAt: time.Now().Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return walletSessionPrefix + sealed
	}
	endpoint := siteSettingsOrigin + "/api/v1/sites/" + slug
	oldURL := endpoint + "?revision=" + url.QueryEscape(old.SourceRevision)
	handler.tracker.queue(slug)
	requestSiteSettings(t, handler, http.MethodDelete, oldURL, "", "", http.StatusUnauthorized)
	requestSiteSettings(t, handler, http.MethodDelete, oldURL, oldToken, "", http.StatusForbidden)
	requestSiteSettings(t, handler, http.MethodDelete, oldURL, session(otherWallet), "", http.StatusNotFound)
	requestSiteSettings(t, handler, http.MethodDelete, oldURL, session(wallet), "", http.StatusNoContent)
	if handler.tracker.syncing(slug) {
		t.Fatal("a deleted registration kept its queued check")
	}
	requestSiteSettings(t, handler, http.MethodGet, endpoint, siteSettingsAdmin, "", http.StatusNotFound)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = openTestSiteStore(t, dbFile)
	if _, ok := store.get(slug); ok {
		t.Fatal("deleted site reappeared after reopening SQLite")
	}
	if _, _, err := store.redeem("corrected", "writer.eth", siteOwner, activationID, storedSiteToken{hash: tokenHash}); !errors.Is(err, errCodeUsed) {
		t.Fatalf("deleting a site allowed its used activation code to be reused: %v", err)
	}
	if _, created, err := store.add(slug, "writer.eth"); err != nil || !created {
		t.Fatalf("could not reuse a deleted identifier: %v", err)
	}
	handler = siteSettingsTestHandler(store)
	requestSiteSettings(t, handler, http.MethodDelete, oldURL, siteSettingsAdmin, "", http.StatusConflict)
	requestSiteSettings(t, handler, http.MethodGet, endpoint, oldToken, "", http.StatusUnauthorized)
	old.ActiveID = "active-in-old-registration"
	if err := store.saveSync(old); err != nil {
		t.Fatal(err)
	}
	current, _ := store.get(slug)
	if current.ActiveID != "" || current.ActivationID != "" || current.TokenHash != "" {
		t.Fatal("the successor registration inherited state from a deleted site")
	}
}
