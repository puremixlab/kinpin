package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	socialTestOrigin = "https://pin.example"
	socialTestAdmin  = "administrator-fixture-only-token-123456"
)

func newSocialTestHandler(t *testing.T) *hostingHandler {
	t.Helper()
	base, _ := url.Parse(socialTestOrigin)
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	dbFile := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, dbFile)
	cfg := config{
		baseURL: base, token: socialTestAdmin, gatewayURL: gateway, sqliteFile: dbFile,
		socialProviders: map[string]oauthCredentials{
			"github": {id: "test-github-id", secret: "test-github-secret"},
			"google": {id: "test-google-id", secret: "test-google-secret"},
		},
	}
	return newHandler(cfg, store, newTracker(store, &testNode{}, time.Minute, time.Second), nil)
}

type socialTestRequest struct {
	method, path, body, origin, token, ref string
	cookie                                 *http.Cookie
	status                                 int
}

func socialRequest(t *testing.T, h http.Handler, input socialTestRequest) *httptest.ResponseRecorder {
	t.Helper()
	method := input.method
	if method == "" {
		method = http.MethodGet
	}
	r := httptest.NewRequest(method, socialTestOrigin+input.path, strings.NewReader(input.body))
	if input.origin == "" {
		input.origin = socialTestOrigin
	}
	r.Header.Set("Origin", input.origin)
	r.Header.Set("Content-Type", "application/json")
	if input.token != "" {
		r.Header.Set("Authorization", "Bearer "+input.token)
	}
	if input.ref != "" {
		r.Header.Set("X-Kinpin-Session", input.ref)
	}
	if input.cookie != nil {
		r.AddCookie(input.cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != input.status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, input.path, w.Code, input.status, w.Body)
	}
	return w
}

func socialTestCookie(t *testing.T, w *httptest.ResponseRecorder, kind string) *http.Cookie {
	t.Helper()
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "__Host-kinpin-"+kind && cookie.Value != "" {
			if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Domain != "" || cookie.Path != "/" {
				t.Fatal("OAuth cookie attributes are incorrect")
			}
			return cookie
		}
	}
	t.Fatalf("missing %s cookie", kind)
	return nil
}

func socialStart(t *testing.T, h http.Handler, provider, next string) (url.Values, *http.Cookie) {
	t.Helper()
	w := socialRequest(t, h, socialTestRequest{
		path: "/auth/social/" + provider + "/start?next=" + url.QueryEscape(next), status: http.StatusSeeOther,
	})
	endpoint, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid authorization redirect")
	}
	query := endpoint.Query()
	if query.Get("state") == "" || query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256" ||
		query.Get("redirect_uri") != socialTestOrigin+"/auth/social/"+provider+"/callback" {
		t.Fatal("missing state, verifier challenge or exact callback URI")
	}
	return query, socialTestCookie(t, w, "oauth-flow")
}

func socialCallback(provider, state string) string {
	return "/auth/social/" + provider + "/callback?" + url.Values{"state": {state}, "code": {"fixture-code"}}.Encode()
}

func socialProviderJSON(body string) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestGitHubSocialLoginScopesSitesAndRevokesSessions(t *testing.T) {
	const existingToken = "kp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const secondToken = "kp_AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE"
	h := newSocialTestHandler(t)
	vault, err := openSecretVault(h.cfg.sqliteFile+".site-token.key", false)
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.siteTokenVault = vault
	old, _, err := h.store.add("previous", "previous.eth")
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := customerTokenHash(existingToken)
	if err := h.store.setToken("previous", storedSiteToken{hash: hash}); err != nil {
		t.Fatal(err)
	}

	var challenge string
	var githubID int64 = 71
	exchanges := 0
	h.social.client.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://github.com/login/oauth/access_token":
			exchanges++
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			encoded := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(encoded[:]) != challenge || r.Form.Get("code") != "fixture-code" ||
				r.Form.Get("redirect_uri") != socialTestOrigin+"/auth/social/github/callback" {
				return nil, fmt.Errorf("invalid PKCE exchange payload")
			}
			return socialProviderJSON(`{"access_token":"transient-fixture","token_type":"bearer"}`)
		case githubUserURL:
			if r.Header.Get("Authorization") != "Bearer transient-fixture" {
				return nil, fmt.Errorf("missing GitHub authorization")
			}
			return socialProviderJSON(fmt.Sprintf(`{"id":%d,"email":"ignored@example.test"}`, githubID))
		default:
			return nil, fmt.Errorf("unexpected OAuth request")
		}
	})

	login := func(next, target string) (*http.Cookie, string) {
		t.Helper()
		q, flow := socialStart(t, h, "github", next)
		challenge = q.Get("code_challenge")
		callback := socialCallback("github", q.Get("state"))
		numExchanges := exchanges
		for _, bad := range []socialTestRequest{
			{path: callback},
			{path: socialCallback("github", "incorrect-state"), cookie: flow},
			{path: socialCallback("google", q.Get("state")), cookie: flow},
		} {
			bad.status = http.StatusSeeOther
			invalid := socialRequest(t, h, bad)
			if invalid.Header().Get("Location") != "/console?socialLogin=expired" || exchanges != numExchanges {
				t.Fatal("an uncorrelated callback was exchanged")
			}
		}
		w := socialRequest(t, h, socialTestRequest{path: callback, cookie: flow, status: http.StatusSeeOther})
		if w.Header().Get("Location") != target || exchanges != numExchanges+1 {
			t.Fatal("OAuth callback failed or redirected to an unexpected location")
		}
		cookie := socialTestCookie(t, w, "social-session")
		replay := socialRequest(t, h, socialTestRequest{path: callback, cookie: flow, status: http.StatusSeeOther})
		if replay.Header().Get("Location") != "/console?socialLogin=expired" || exchanges != numExchanges+1 {
			t.Fatal("OAuth transaction could be replayed")
		}
		response := socialRequest(t, h, socialTestRequest{
			path: "/api/v1/auth/session", cookie: cookie, status: http.StatusOK,
		})
		var parsed struct{ Session socialSessionView }
		if err := json.Unmarshal(response.Body.Bytes(), &parsed); err != nil || parsed.Session.Provider != "github" ||
			parsed.Session.Ref == "" || parsed.Session.Ref == cookie.Value {
			t.Fatal("incorrect session reference")
		}
		return cookie, parsed.Session.Ref
	}

	cookie, ref := login("//elsewhere.example/redirect", "/console")
	otherSite := socialRequest(t, h, socialTestRequest{path: "/api/v1/sites", cookie: cookie, ref: ref, status: http.StatusOK})
	if strings.TrimSpace(otherSite.Body.String()) != "[]" {
		t.Fatal("new social account can see unassociated sites")
	}
	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites", cookie: cookie, token: "invalid", status: http.StatusUnauthorized})
	socialRequest(t, h, socialTestRequest{method: http.MethodPost, path: "/api/v1/sites/activation-codes", cookie: cookie, ref: ref, status: http.StatusForbidden})

	claim := socialTestRequest{
		method: http.MethodPost, path: "/api/v1/sites/claim", body: fmt.Sprintf(`{"token":%q}`, existingToken), cookie: cookie, ref: ref,
	}
	claim.origin, claim.status = "https://previous.pin.example", http.StatusForbidden
	socialRequest(t, h, claim)
	claim.origin, claim.ref, claim.status = socialTestOrigin, "stale-session", http.StatusUnauthorized
	socialRequest(t, h, claim)
	claim.ref, claim.status = ref, http.StatusOK
	socialRequest(t, h, claim)
	socialRequest(t, h, claim)
	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/previous/access", cookie: cookie, status: http.StatusUnauthorized})
	assertRevealedSiteToken(t, socialRequest(t, h, socialTestRequest{
		path: "/api/v1/sites/previous/access", cookie: cookie, ref: ref, status: http.StatusOK,
	}), existingToken)
	if err := h.store.saveSync(old); err != nil {
		t.Fatal(err)
	}
	view := socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/previous", cookie: cookie, ref: ref, status: http.StatusOK})
	if !strings.Contains(view.Body.String(), `"slug":"previous"`) || strings.Contains(view.Body.String(), existingToken) ||
		strings.Contains(view.Body.String(), "socialProviders") ||
		strings.Contains(view.Body.String(), "ignored@example.test") {
		t.Fatal("linked site is inaccessible or discloses private auth material")
	}
	account := socialRequest(t, h, socialTestRequest{
		path: "/api/v1/account", cookie: cookie, ref: ref, status: http.StatusOK,
	})
	if !strings.Contains(account.Body.String(), `"socialProviders":["github"]`) {
		t.Fatalf("missing account sign-in method: %s", account.Body)
	}

	activation, err := h.cfg.issueActivation(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	create := socialTestRequest{
		method: http.MethodPost, path: "/api/v1/sites", cookie: cookie, ref: ref,
		body:   fmt.Sprintf(`{"slug":"new-site","source":"new-site.eth","activationCode":%q,"token":%q}`, activation.Code, secondToken),
		status: http.StatusCreated,
	}
	socialRequest(t, h, create)
	create.status = http.StatusOK
	socialRequest(t, h, create)

	githubID = 72
	other, otherRef := login("/console/sites?site=previous", "/console/sites?site=previous")
	socialRequest(t, h, socialTestRequest{
		path: "/api/v1/sites/previous/access", cookie: other, ref: otherRef, status: http.StatusNotFound,
	})
	claim.cookie, claim.ref, claim.status = other, otherRef, http.StatusConflict
	socialRequest(t, h, claim)
	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/new-site", cookie: other, ref: otherRef, status: http.StatusNotFound})

	disconnection := socialTestRequest{
		method: http.MethodDelete, path: "/api/v1/sites/previous/social/github", cookie: cookie, ref: ref, status: http.StatusForbidden,
	}
	socialRequest(t, h, disconnection)
	disconnection.token, disconnection.status = existingToken, http.StatusOK
	socialRequest(t, h, disconnection)
	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/previous", cookie: cookie, status: http.StatusNotFound})

	logout := socialTestRequest{method: http.MethodPost, path: "/api/v1/auth/logout", cookie: cookie, ref: ref, status: http.StatusNoContent}
	socialRequest(t, h, logout)
	socialRequest(t, h, socialTestRequest{path: "/api/v1/sites/new-site", cookie: cookie, status: http.StatusUnauthorized})
	reopened := openTestSiteStore(t, h.cfg.sqliteFile)
	site, ok := reopened.get("new-site")
	digest := sha256.Sum256([]byte("github\x0071"))
	accountID := reopened.accountID(loginIdentity{"github", fmt.Sprintf("%x", digest)})
	if !ok || accountID == "" || len(site.AccountIDs) != 1 || site.AccountIDs[0] != accountID {
		t.Fatal("social ownership did not survive reopening the store")
	}
}

func TestGoogleSocialLoginVerifiesSignatureAudienceAndNonce(t *testing.T) {
	h := newSocialTestHandler(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString
	jwks := fmt.Sprintf(`{"keys":[{"kty":"RSA","kid":"fixture","use":"sig","alg":"RS256","n":%q,"e":%q}]}`,
		encoded(key.N.Bytes()), encoded(big.NewInt(int64(key.E)).Bytes()))
	issueIDToken := func(nonce, audience string) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"iss": googleIssuer, "sub": "provider-only-subject", "aud": audience, "nonce": nonce,
			"iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		})
		message := encoded([]byte(`{"alg":"RS256","kid":"fixture"}`)) + "." + encoded(payload)
		digest := sha256.Sum256([]byte(message))
		signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return message + "." + encoded(signature)
	}
	var credential string
	h.social.client.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://oauth2.googleapis.com/token":
			return socialProviderJSON(fmt.Sprintf(`{"access_token":"transient-fixture","id_token":%q,"token_type":"Bearer"}`, credential))
		case googleKeysURL:
			return socialProviderJSON(jwks)
		default:
			return nil, fmt.Errorf("unexpected OAuth request")
		}
	})
	for _, variant := range []string{"valid", "wrong nonce", "wrong audience", "bad signature"} {
		t.Run(variant, func(t *testing.T) {
			q, flow := socialStart(t, h, "google", "/activate")
			nonce, audience := q.Get("nonce"), q.Get("client_id")
			if nonce == "" || q.Get("scope") != "openid" {
				t.Fatal("Google authorization must include a nonce and request identity only")
			}
			if variant == "wrong nonce" {
				nonce = "another-transaction"
			}
			if variant == "wrong audience" {
				audience = "another-client"
			}
			credential = issueIDToken(nonce, audience)
			if variant == "bad signature" {
				start, _, _ := strings.Cut(credential, ".")
				parts := strings.Split(credential, ".")
				credential = start + "." + parts[1] + "." + encoded([]byte("invalid"))
			}
			w := socialRequest(t, h, socialTestRequest{
				path: socialCallback("google", q.Get("state")), cookie: flow, status: http.StatusSeeOther,
			})
			if variant == "valid" {
				if w.Header().Get("Location") != "/activate" {
					t.Fatal("Google sign-in did not return to site activation")
				}
				socialTestCookie(t, w, "social-session")
			} else if w.Header().Get("Location") != "/activate?socialLogin=failed" || len(w.Result().Cookies()) != 1 {
				t.Fatal("Google accepted an invalid ID token")
			}
		})
	}
}
