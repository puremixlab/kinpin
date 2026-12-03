package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

func assertAccountSites(t *testing.T, h http.Handler, request socialTestRequest, want ...string) {
	t.Helper()
	request.path, request.status = "/api/v1/sites", http.StatusOK
	response := socialRequest(t, h, request)
	var sites []siteView
	if err := json.Unmarshal(response.Body.Bytes(), &sites); err != nil {
		t.Fatal(err)
	}
	slugs := make([]string, 0, len(sites))
	for _, entry := range sites {
		slugs = append(slugs, entry.Slug)
	}
	if !slices.Equal(slugs, want) {
		t.Fatalf("got sites %v, want %v", slugs, want)
	}
}

func TestAccountOAuthLinkRequiresConsentAndKeepsSiteGrantsAfterUnlink(t *testing.T) {
	h := newSocialTestHandler(t)
	const address = "0x0000000000000000000000000000000000004321"
	const siteToken = "kp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	digest := sha256.Sum256([]byte("github\x0071"))
	github := socialAccount{"github", hex.EncodeToString(digest[:])}
	siteHash, _ := customerTokenHash(siteToken)
	if _, _, err := h.store.redeem("wallet-site", "wallet.eth", siteAccess{wallet: address}, "open-wallet", storedSiteToken{hash: siteHash}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.redeem("github-site", "github.eth", siteAccess{social: github}, "open-github", storedSiteToken{hash: "fixture-github-site-token"}); err != nil {
		t.Fatal(err)
	}
	packed, err := h.cfg.sealWallet(walletSessionPurpose, walletSession{address, time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	wallet := socialTestRequest{token: walletSessionPrefix + packed}
	assertAccountSites(t, h, wallet, "wallet-site")
	socialRequest(t, h, socialTestRequest{path: "/api/v1/account", token: siteToken, status: http.StatusForbidden})
	socialRequest(t, h, socialTestRequest{method: http.MethodPost, path: "/api/v1/account/social/github", token: siteToken,
		body: `{"merge":true}`, status: http.StatusForbidden})

	h.social.client.Transport = testTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://github.com/login/oauth/access_token":
			return socialProviderJSON(`{"access_token":"fixture-token","token_type":"bearer"}`)
		case githubUserURL:
			return socialProviderJSON(`{"id":71}`)
		default:
			return nil, fmt.Errorf("unexpected OAuth URL %s", request.URL)
		}
	})
	finishLink := func(merge bool, result string) *http.Cookie {
		t.Helper()
		begin := wallet
		begin.method, begin.path, begin.body, begin.status = http.MethodPost, "/api/v1/account/social/github",
			fmt.Sprintf(`{"merge":%t}`, merge), http.StatusOK
		started := socialRequest(t, h, begin)
		var response struct{ URL string }
		if err := json.Unmarshal(started.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		target, err := url.Parse(response.URL)
		if err != nil || target.Query().Get("state") == "" || target.Query().Get("code_challenge") == "" {
			t.Fatalf("missing OAuth challenge: %v", err)
		}
		flow := socialTestCookie(t, started, "oauth-flow")
		path := socialCallback("github", target.Query().Get("state"))
		incorrect := socialRequest(t, h, socialTestRequest{path: path, status: http.StatusSeeOther})
		if incorrect.Header().Get("Location") != "/console?socialLogin=expired" {
			t.Fatal("an OAuth response without its own browser cookie was accepted")
		}
		callback := socialRequest(t, h, socialTestRequest{path: path, cookie: flow, status: http.StatusSeeOther})
		if callback.Header().Get("Location") != accountSettingsPath+"?socialLogin="+result {
			t.Fatalf("unexpected OAuth linking result: %s", callback.Header().Get("Location"))
		}
		if result != "account_linked" {
			return socialTestCookie(t, callback, "wallet-return")
		}
		return socialTestCookie(t, callback, "social-session")
	}

	returnCookie := finishLink(false, "account_merge_required")
	returnWallet := func(includeHeader bool) *walletSessionView {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, socialTestOrigin+"/api/v1/auth/session", nil)
		request.AddCookie(returnCookie)
		if includeHeader {
			request.Header.Set("X-Kinpin-Wallet-Return", "1")
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		var payload struct{ WalletReturn *walletSessionView }
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil {
			t.Fatalf("wallet return session request failed: %d", response.Code)
		}
		return payload.WalletReturn
	}
	if returnWallet(false) != nil {
		t.Fatal("wallet session was included in an ordinary login-options request")
	}
	returned := returnWallet(true)
	if returned == nil || returned.Address != address || returned.Token != wallet.token || returnWallet(true) != nil {
		t.Fatal("wallet return must restore the original session exactly once")
	}
	assertAccountSites(t, h, wallet, "wallet-site")
	if _, err := h.store.db.Exec(`CREATE TRIGGER prevent_account_merge BEFORE UPDATE ON sites
		BEGIN SELECT RAISE(ABORT, 'fixture write failed'); END`); err != nil {
		t.Fatal(err)
	}
	finishLink(true, "account_link_failed")
	assertAccountSites(t, h, wallet, "wallet-site")
	if h.store.accountID(loginIdentity{walletProvider, address}) == h.store.accountID(loginIdentity{github.provider, github.hash}) {
		t.Fatal("a failed merge committed new identity ownership")
	}
	if _, err := h.store.db.Exec("DROP TRIGGER prevent_account_merge"); err != nil {
		t.Fatal(err)
	}
	cookie := finishLink(true, "account_linked")
	session := socialRequest(t, h, socialTestRequest{path: "/api/v1/auth/session", cookie: cookie, status: http.StatusOK})
	var sessionData struct{ Session socialSessionView }
	if err := json.Unmarshal(session.Body.Bytes(), &sessionData); err != nil || sessionData.Session.Ref == "" {
		t.Fatal("OAuth link did not establish a social session")
	}
	social := socialTestRequest{cookie: cookie, ref: sessionData.Session.Ref}
	assertAccountSites(t, h, social, "github-site", "wallet-site")
	assertAccountSites(t, h, wallet, "github-site", "wallet-site")
	socialRequest(t, h, socialTestRequest{path: "/api/v1/account", cookie: cookie, status: http.StatusUnauthorized})
	check := social
	check.path, check.status = "/api/v1/account", http.StatusOK
	var account accountView
	resp := socialRequest(t, h, check)
	if err := json.Unmarshal(resp.Body.Bytes(), &account); err != nil || account.Wallet != address ||
		!slices.Equal(account.SocialProviders, []string{"github"}) {
		t.Fatalf("unexpected linked sign-in methods: %s", resp.Body)
	}
	reopened := openTestSiteStore(t, h.cfg.sqliteFile)
	if reopened.accountID(loginIdentity{github.provider, github.hash}) != reopened.accountID(loginIdentity{walletProvider, address}) {
		t.Fatal("merged identity ownership was not persisted")
	}

	remove := wallet
	remove.method, remove.path, remove.status = http.MethodDelete, "/api/v1/account/identities/github", http.StatusNoContent
	socialRequest(t, h, remove)
	assertAccountSites(t, h, social)
	assertAccountSites(t, h, wallet, "github-site", "wallet-site")
	remove.path, remove.status = "/api/v1/account/identities/wallet", http.StatusConflict
	if response := socialRequest(t, h, remove); !strings.Contains(response.Body.String(), "last_login_method") {
		t.Fatal("the last sign-in method could be removed")
	}
	site := socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/wallet-site", token: siteToken, status: http.StatusOK})
	if strings.Contains(site.Body.String(), address) || strings.Contains(site.Body.String(), "socialProviders") {
		t.Fatal("site tokens can inspect account sign-in methods")
	}
}

func TestLinkWalletChallengeIsScopedToOneAccountAndOneUse(t *testing.T) {
	h := newSocialTestHandler(t)
	key := secp256k1.PrivKeyFromBytes([]byte{1})
	const address = "0x7e5f4552091a69125d5dfcb7b8c2659029395bdf"
	account := socialAccount{"github", "first-fixture"}
	if _, _, err := h.store.redeem("owner-site", "owner.eth", siteAccess{social: account}, "owner-activation", storedSiteToken{hash: "owner-fixture"}); err != nil {
		t.Fatal(err)
	}
	createSession := func(identity socialAccount) socialTestRequest {
		t.Helper()
		if err := h.store.ensureAccount(loginIdentity{identity.provider, identity.hash}); err != nil {
			t.Fatal(err)
		}
		value := h.social.createSession(identity, "", time.Now())
		return socialTestRequest{
			cookie: &http.Cookie{Name: h.socialCookieName("social-session"), Value: value},
			ref:    h.social.sessions[value].ref,
		}
	}
	owner := createSession(account)
	other := createSession(socialAccount{"github", "second-fixture"})
	begin := owner
	begin.method, begin.path, begin.status = http.MethodPost, "/api/v1/account/wallet/challenge", http.StatusOK
	begin.body = fmt.Sprintf(`{"address":%q,"chainId":"1","merge":true}`, address)
	challenge := socialRequest(t, h, begin)
	var issued map[string]string
	if err := json.Unmarshal(challenge.Body.Bytes(), &issued); err != nil || !strings.Contains(issued["message"], "Link this wallet") {
		t.Fatalf("expected a link-specific wallet challenge: %s", challenge.Body)
	}
	compact := ecdsa.SignCompact(key, personalMessageHash(issued["message"]), false)
	signature := append(append(make([]byte, 0, 65), compact[1:]...), compact[0])
	proof := fmt.Sprintf(`{"ticket":%q,"signature":%q}`, issued["ticket"], "0x"+hex.EncodeToString(signature))
	socialRequest(t, h, socialTestRequest{method: http.MethodPost, path: "/api/v1/sites/wallet/verify", body: proof, status: http.StatusUnauthorized})
	other.method, other.path, other.body, other.status = http.MethodPost, "/api/v1/account/wallet", proof, http.StatusUnauthorized
	socialRequest(t, h, other)
	link := owner
	link.method, link.path, link.body, link.status = http.MethodPost, "/api/v1/account/wallet", proof, http.StatusOK
	socialRequest(t, h, link)
	link.status = http.StatusUnauthorized
	socialRequest(t, h, link)
	linked := h.store.accountID(loginIdentity{walletProvider, address})
	if linked == "" || linked != h.store.accountID(loginIdentity{account.provider, account.hash}) {
		t.Fatal("wallet does not belong to the verified account")
	}
}
