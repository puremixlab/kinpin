package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSelfServiceActivationAPI(t *testing.T) {
	const origin = "https://pin.example.org"
	const admin = "an-administrator-testing-token-32"
	const wallet = "0x0000000000000000000000000000000000004321"
	const sites = "/api/v1/sites"
	const adminSettings = "/api/v1/admin/activation"
	db := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, db)
	base, _ := url.Parse(origin)
	gateway, _ := url.Parse("http://localhost:8080")
	vault, err := openSecretVault(db+".site-token.key", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{baseURL: base, gatewayURL: gateway, token: admin, siteTokenVault: vault}
	token, err := cfg.sealWallet(walletSessionPurpose, walletSession{Address: wallet, ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	adminAuth, walletAuth := "Bearer "+admin, "Bearer "+walletSessionPrefix+token
	tracker := newTracker(store, &testNode{}, time.Minute, time.Second)
	handler := newHandler(cfg, store, tracker, nil)
	request := func(method, path, auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	require := func(method, path, auth, body string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		rec := request(method, path, auth, body)
		if rec.Code != status || (code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("%s %s returned %d: %s", method, path, rec.Code, rec.Body)
		}
		return rec
	}
	defaults := require("GET", adminSettings, adminAuth, "", 200, "")
	var defaultPolicy activationPolicy
	if err := json.Unmarshal(defaults.Body.Bytes(), &defaultPolicy); err != nil || !defaultPolicy.SelfServiceEnabled {
		t.Fatalf("expected self-service enabled by default: %s", defaults.Body)
	}
	account := require("GET", "/api/v1/account", walletAuth, "", 200, "")
	var view accountView
	if err := json.Unmarshal(account.Body.Bytes(), &view); err != nil || view.AccountID == "" || view.Activation == nil ||
		view.Activation.SiteLimit != 1 || view.Activation.RemainingSites != 1 || !view.Activation.CanRegister || view.Activation.Reason != "" {
		t.Fatalf("unexpected initial activation: %s", account.Body)
	}
	newToken := func(c string) string {
		return "kp_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(c, 32)))
	}
	reg := func(slug, key string) string {
		b, _ := json.Marshal(map[string]string{"slug": slug, "source": "example.eth", "token": key})
		return string(b)
	}
	policy := `{"selfServiceEnabled":true,"legacyCodeIssuanceEnabled":true,"defaultSiteLimit":1,"defaultStorageLimitBytes":null}`
	require("POST", sites, "", reg("first", newToken("a")), 401, "")
	require("PUT", adminSettings, walletAuth, policy, 403, "")
	paused := strings.Replace(policy, `"selfServiceEnabled":true`, `"selfServiceEnabled":false`, 1)
	require("PUT", adminSettings, adminAuth, paused, 200, "")
	require("POST", sites, walletAuth, reg("first", newToken("a")), 403, "self_service_disabled")
	require("PUT", adminSettings, adminAuth, policy, 200, "")
	require("GET", adminSettings+"/accounts/missing", adminAuth, "", 404, "account_not_found")
	codes := require("POST", sites+"/activation-codes", adminAuth, "", 201, "")
	var invitation activationCode
	if err := json.Unmarshal(codes.Body.Bytes(), &invitation); err != nil {
		t.Fatal(err)
	}
	require("PUT", adminSettings, adminAuth, strings.Replace(policy, `"legacyCodeIssuanceEnabled":true`, `"legacyCodeIssuanceEnabled":false`, 1), 200, "")
	require("POST", sites+"/activation-codes", adminAuth, "", 410, "activation_code_issuance_disabled")

	replies := make(chan *httptest.ResponseRecorder, 2)
	for _, spec := range []struct{ slug, key string }{{"first", newToken("a")}, {"second", newToken("b")}} {
		go func() { replies <- request("POST", sites, walletAuth, reg(spec.slug, spec.key)) }()
	}
	var created siteView
	for i := 0; i < 2; i++ {
		response := <-replies
		if response.Code == 201 {
			if created.Slug != "" {
				t.Fatal("more than one registration used the last slot")
			}
			if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
		} else if response.Code != 409 || !strings.Contains(response.Body.String(), "site_quota_exceeded") {
			t.Fatalf("unexpected competing request: %d %s", response.Code, response.Body)
		}
	}
	var key string
	switch created.Slug {
	case "first":
		key = newToken("a")
	case "second":
		key = newToken("b")
	default:
		t.Fatalf("no successful registration: %+v", created)
	}
	require("POST", sites, walletAuth, reg(created.Slug, key), 200, "")
	assertRevealedSiteToken(t, require("GET", sites+"/"+created.Slug+"/access", walletAuth, "", 200, ""), key)
	require("POST", sites, "Bearer "+key, reg("blocked", newToken("c")), 403, "")
	require("DELETE", sites+"/"+created.Slug, walletAuth, "", 204, "")
	accountPath := adminSettings + "/accounts/" + view.AccountID
	require("PUT", accountPath, adminAuth, "null", 400, "invalid_activation_account")
	require("PUT", accountPath, adminAuth, `{"siteLimit":0,"storageLimitBytes":null}`, 200, "")
	require("POST", sites, walletAuth, reg("corrected", newToken("d")), 409, "site_quota_exceeded")
	require("PUT", accountPath, adminAuth, `{"eligible":false,"siteLimit":1,"storageLimitBytes":null}`, 200, "")
	require("POST", sites, walletAuth, reg("corrected", newToken("d")), 201, "")
	legacy := strings.TrimSuffix(reg("legacy", newToken("e")), "}") + `,"activationCode":"` + invitation.Code + `"}`
	require("POST", sites, walletAuth, legacy, 201, "")
	reopened := openTestSiteStore(t, db)
	activation, err := reopened.activationForAccount(view.AccountID)
	if err != nil || activation.UsedSites != 2 || activation.RemainingSites != 0 || activation.CanRegister {
		t.Fatalf("activation not preserved: %+v %v", activation, err)
	}

	previousSession, err := cfg.sealWallet(walletSessionPurpose, walletSession{
		Address: "0x0000000000000000000000000000000000004322", ExpiresAt: time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	previousAuth := "Bearer " + walletSessionPrefix + previousSession
	require("POST", sites, previousAuth, reg("existing-session", newToken("f")), 201, "")
	require("GET", sites+"/existing-session", previousAuth, "", 200, "")
}
