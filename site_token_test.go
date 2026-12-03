package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func assertRevealedSiteToken(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct{ Token string }
	if response.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Token != want {
		t.Fatal("the expected site token was not returned with caching disabled")
	}
}

func TestLegacySiteTokenSurvivesViewingRotationAndKeyLoss(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, file)
	h := siteSettingsTestHandler(store)
	vault, err := openSecretVault(file+".site-token.key", false)
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.siteTokenVault = vault
	owner := "0x0000000000000000000000000000000000004321"
	sessionFor := func(address string) string {
		t.Helper()
		session, err := h.cfg.sealWallet(walletSessionPurpose, walletSession{Address: address, ExpiresAt: time.Now().Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return walletSessionPrefix + session
	}
	wallet := sessionFor(owner)
	old := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	next := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	hash, _ := customerTokenHash(old)
	if _, _, err := store.redeem("legacy", "legacy.eth", siteAccess{wallet: owner}, "fixture-activation", storedSiteToken{hash: hash}); err != nil {
		t.Fatal(err)
	}
	path := siteSettingsOrigin + "/api/v1/sites/legacy"
	reveal := path + "/access"
	requestSiteSettings(t, h, http.MethodGet, reveal, "", "", http.StatusUnauthorized)
	requestSiteSettings(t, h, http.MethodGet, reveal, sessionFor("0x0000000000000000000000000000000000005678"), "", http.StatusNotFound)
	result := requestSiteSettings(t, h, http.MethodGet, reveal, wallet, "", http.StatusNotFound)
	if !strings.Contains(result.Body.String(), "site_token_not_saved") || store.hasSavedSiteTokens() {
		t.Fatal("a legacy hash was treated as a viewable token")
	}

	metadata := requestSiteSettings(t, h, http.MethodGet, path, old, "", http.StatusOK)
	if strings.Contains(metadata.Body.String(), old) || strings.Contains(metadata.Body.String(), "tokenCiphertext") {
		t.Fatal("site metadata must not reveal token fields")
	}
	requestSiteSettings(t, h, http.MethodGet, reveal, old, "", http.StatusForbidden)
	assertRevealedSiteToken(t, requestSiteSettings(t, h, http.MethodGet, reveal, wallet, "", http.StatusOK), old)
	assertRevealedSiteToken(t, requestSiteSettings(t, h, http.MethodGet, reveal, siteSettingsAdmin, "", http.StatusOK), old)

	stale := h.protectSiteToken("legacy", hash, old)
	requestSiteSettings(t, h, http.MethodPut, reveal, wallet, `{"token":"`+next+`"}`, http.StatusNoContent)
	if err := store.saveLegacyToken("legacy", stale); err != nil {
		t.Fatal(err)
	}
	requestSiteSettings(t, h, http.MethodGet, path, old, "", http.StatusUnauthorized)
	assertRevealedSiteToken(t, requestSiteSettings(t, h, http.MethodGet, reveal, wallet, "", http.StatusOK), next)

	missing := filepath.Join(t.TempDir(), "missing.key")
	if _, err := openSecretVault(missing, store.hasSavedSiteTokens()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing key for existing credentials must not be replaced: %v", err)
	}
	h.cfg.siteTokenVault = nil
	requestSiteSettings(t, h, http.MethodGet, reveal, wallet, "", http.StatusServiceUnavailable)
	requestSiteSettings(t, h, http.MethodGet, path, next, "", http.StatusOK)
	requestSiteSettings(t, h, http.MethodPut, reveal, wallet, `{"token":""}`, http.StatusNoContent)
	if store.hasSavedSiteTokens() {
		t.Fatal("revocation left a token ciphertext")
	}
	requestSiteSettings(t, h, http.MethodGet, reveal, wallet, "", http.StatusNotFound)
	requestSiteSettings(t, h, http.MethodGet, path, next, "", http.StatusUnauthorized)
}
