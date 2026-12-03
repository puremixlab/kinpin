package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCustomerActivationUsesOneCodeAndIssuesScopedAccess(t *testing.T) {
	const admin = "an-administrator-testing-token-32"
	const origin = "https://pin.ethna.me"
	const api = origin + "/api/v1/sites"
	const address = "0x0000000000000000000000000000000000004321"
	key := "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	statePath := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, statePath)
	baseURL, _ := url.Parse(origin)
	gatewayURL, _ := url.Parse("http://127.0.0.1:8080")
	cfg := config{baseURL: baseURL, ensGatewayDomain: "ethna.me", publicHostSuffix: "--pin.ethna.me", token: admin, gatewayURL: gatewayURL}
	vault, err := openSecretVault(statePath+".site-token.key", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg.siteTokenVault = vault
	session, err := cfg.sealWallet(walletSessionPurpose, walletSession{Address: address, ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	makeHandler := func(s *siteStore) http.Handler {
		return newHandler(cfg, s, newTracker(s, &testNode{}, time.Minute, time.Second), nil)
	}
	handler := makeHandler(store)
	do := func(method, target, auth, body string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Authorization", auth)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != expected {
			t.Fatalf("%s %s returned %d, expected %d: %s", method, target, response.Code, expected, response.Body)
		}
		return response
	}
	adminAuth := "Bearer " + admin
	customerAuth := "Bearer " + key
	checkReserved := func(auth, body string) {
		t.Helper()
		response := do(http.MethodPost, api, auth, body, http.StatusBadRequest)
		var failure struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || failure.Code != "slug_reserved" {
			t.Fatalf("expected slug_reserved, got %s", response.Body)
		}
	}
	do(http.MethodGet, origin+"/activate", "", "", http.StatusOK)
	for _, slug := range []string{"comments", "activation-codes", "claim", "wallet", "admin", "api", "console"} {
		checkReserved(adminAuth, `{"slug":"`+slug+`","source":"example.eth"}`)
	}
	do(http.MethodPost, api, adminAuth, `{"slug":"comments-blog","source":"example.eth"}`, http.StatusCreated)
	do(http.MethodPost, api, adminAuth, `{"slug":"existing","source":"existing.eth"}`, http.StatusCreated)
	if role := do(http.MethodGet, api, adminAuth, "", http.StatusOK).Header().Get("X-Kinpin-Access"); role != "administrator" {
		t.Fatalf("expected administrator role, got %q", role)
	}
	do(http.MethodPost, api+"/activation-codes", "", "", http.StatusUnauthorized)
	issued := do(http.MethodPost, api+"/activation-codes", adminAuth, "", http.StatusCreated)
	var invitation activationCode
	if err := json.Unmarshal(issued.Body.Bytes(), &invitation); err != nil || invitation.Code == "" {
		t.Fatalf("invalid activation response: %v", err)
	}
	walletAuth := "Bearer " + walletSessionPrefix + session
	registration := `{"slug":"customer","source":"customer.eth","token":"` + key + `","activationCode":"` + invitation.Code + `"}`
	do(http.MethodPost, api, "", registration, http.StatusUnauthorized)
	do(http.MethodPost, api, walletAuth, strings.Replace(registration, invitation.Code, invitation.Code+"x", 1), http.StatusBadRequest)
	do(http.MethodGet, api, "Bearer "+invitation.Code, "", http.StatusUnauthorized)
	do(http.MethodPost, api+"/activation-codes", walletAuth, "", http.StatusForbidden)
	do(http.MethodPost, api, walletAuth, strings.Replace(registration, `"customer"`, `"existing"`, 1), http.StatusConflict)
	checkReserved(walletAuth, strings.Replace(registration, `"customer"`, `"comments"`, 1))
	created := do(http.MethodPost, api, walletAuth, registration, http.StatusCreated)
	var view siteView
	if err := json.Unmarshal(created.Body.Bytes(), &view); err != nil || view.Current != nil ||
		view.Gateway == nil || view.Gateway.Enabled || view.Gateway.URL != "https://customer.ethna.me/" {
		t.Fatalf("unexpected initial site response: %s", created.Body)
	}
	account := do(http.MethodGet, origin+"/api/v1/account", walletAuth, "", http.StatusOK)
	var methods accountView
	if err := json.Unmarshal(account.Body.Bytes(), &methods); err != nil || methods.Wallet != address {
		t.Fatalf("unexpected account sign-in methods: %s", account.Body)
	}

	reopened := openTestSiteStore(t, statePath)
	cfg.siteTokenVault, err = openSecretVault(statePath+".site-token.key", reopened.hasSavedSiteTokens())
	if err != nil {
		t.Fatal(err)
	}
	handler = makeHandler(reopened)
	revealed := do(http.MethodGet, api+"/customer/access", walletAuth, "", http.StatusOK)
	assertRevealedSiteToken(t, revealed, key)
	database, err := os.ReadFile(statePath)
	if err != nil || strings.Contains(string(database), key) {
		t.Fatalf("the active site's plaintext token was stored in SQLite: %v", err)
	}
	do(http.MethodPost, api, walletAuth, registration, http.StatusOK)
	do(http.MethodPost, api, walletAuth, strings.Replace(registration, `"customer"`, `"another"`, 1), http.StatusConflict)
	listing := do(http.MethodGet, api, customerAuth, "", http.StatusOK)
	if strings.Contains(listing.Body.String(), key) || strings.Contains(listing.Body.String(), "tokenCiphertext") {
		t.Fatal("site listings must not include secret fields")
	}
	var sites []siteView
	if err := json.Unmarshal(listing.Body.Bytes(), &sites); err != nil || len(sites) != 1 || sites[0].Slug != "customer" ||
		listing.Header().Get("X-Kinpin-Access") != "" {
		t.Fatalf("unexpected customer listing: %s", listing.Body)
	}
	do(http.MethodGet, api+"/existing", customerAuth, "", http.StatusNotFound)
	do(http.MethodGet, api+"/existing", walletAuth, "", http.StatusNotFound)
	do(http.MethodGet, api+"/customer", walletAuth, "", http.StatusOK)
	do(http.MethodPost, api+"/activation-codes", customerAuth, "", http.StatusForbidden)
	do(http.MethodPut, api+"/customer/settings", customerAuth, `{"gatewayEnabled":true}`, http.StatusOK)
	do(http.MethodPut, api+"/customer/access", adminAuth, `{"token":""}`, http.StatusNoContent)
	do(http.MethodPost, api, walletAuth, registration, http.StatusConflict)
	do(http.MethodGet, api, customerAuth, "", http.StatusUnauthorized)
	data, err := os.ReadFile(statePath)
	if err != nil || strings.Contains(string(data), invitation.Code) || strings.Contains(string(data), key) {
		t.Fatalf("state must not contain the original credentials: %v", err)
	}
	expired, err := cfg.issueActivation(time.Now().Add(-activationLifetime - time.Second))
	if err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, api, walletAuth, strings.Replace(registration, invitation.Code, expired.Code, 1), http.StatusBadRequest)
}

func TestActivationCannotCreateTwoSitesConcurrently(t *testing.T) {
	store := openTestSiteStore(t, filepath.Join(t.TempDir(), "sites.sqlite"))
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, slug := range []string{"first-site", "second-site"} {
		go func() {
			<-start
			_, _, err := store.redeem(slug, slug+".eth", siteAccess{wallet: "wallet-" + slug}, "same-opening", storedSiteToken{hash: "hash-" + slug})
			results <- err
		}()
	}
	close(start)
	var successes, conflicts int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, errCodeUsed):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 || len(store.list(nil)) != 1 {
		t.Fatalf("got %d successful activations, %d conflicts and %d saved sites", successes, conflicts, len(store.list(nil)))
	}
}
