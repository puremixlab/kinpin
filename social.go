package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	socialFlowLifetime    = 10 * time.Minute
	socialSessionLifetime = 8 * time.Hour
	socialFlowLimit       = 1024
	socialSessionLimit    = 4096
	googleIssuer          = "https://accounts.google.com"
	googleKeysURL         = "https://www.googleapis.com/oauth2/v3/certs"
	githubUserURL         = "https://api.github.com/user"
)

var socialProviderNames = [...]string{"google", "github"}

type oauthCredentials struct {
	id, secret string
}

type socialAccount struct {
	provider string
	hash     string
}

type socialFlow struct {
	provider, returnTo, state, verifier, nonce string
	expiresAt                                  time.Time
}

type socialSession struct {
	account   socialAccount
	ref       string
	expiresAt time.Time
}

type socialSessionView struct {
	Provider string `json:"provider"`
	Ref      string `json:"ref"`
}

type socialAuth struct {
	client         *http.Client
	providers      map[string]oauth2.Config
	googleVerifier *oidc.IDTokenVerifier
	mu             sync.Mutex
	flows          map[string]socialFlow
	sessions       map[string]socialSession
}

func readSocialConfig(origin *url.URL) (map[string]oauthCredentials, error) {
	configured := make(map[string]oauthCredentials)
	for _, name := range socialProviderNames {
		prefix := "KINPIN_" + strings.ToUpper(name) + "_"
		id := strings.TrimSpace(os.Getenv(prefix + "CLIENT_ID"))
		secret := strings.TrimSpace(os.Getenv(prefix + "CLIENT_SECRET"))
		if id == "" && secret == "" {
			continue
		}
		if id == "" || secret == "" {
			return nil, fmt.Errorf("configure both %sCLIENT_ID and %sCLIENT_SECRET", prefix, prefix)
		}
		if origin.Scheme != "https" && origin.Hostname() != "localhost" {
			return nil, errors.New("social sign-in requires an HTTPS Kinpin origin or localhost")
		}
		configured[name] = oauthCredentials{id: id, secret: secret}
	}
	return configured, nil
}

func newSocialAuth(cfg config) *socialAuth {
	a := &socialAuth{
		client: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		providers: make(map[string]oauth2.Config, len(cfg.socialProviders)),
		flows:     make(map[string]socialFlow),
		sessions:  make(map[string]socialSession),
	}
	for name, credentials := range cfg.socialProviders {
		redirect := *cfg.baseURL
		redirect.Path = "/auth/social/" + name + "/callback"
		provider := oauth2.Config{
			ClientID: credentials.id, ClientSecret: credentials.secret, RedirectURL: redirect.String(),
		}
		switch name {
		case "google":
			provider.Endpoint = oauth2.Endpoint{
				AuthURL: googleIssuer + "/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
				AuthStyle: oauth2.AuthStyleInParams,
			}
			provider.Scopes = []string{oidc.ScopeOpenID}
			keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), a.client), googleKeysURL)
			a.googleVerifier = oidc.NewVerifier(googleIssuer, keys, &oidc.Config{
				ClientID: credentials.id, SupportedSigningAlgs: []string{oidc.RS256},
			})
		case "github":
			provider.Endpoint = oauth2.Endpoint{
				AuthURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
				AuthStyle: oauth2.AuthStyleInParams,
			}
		default:
			continue
		}
		a.providers[name] = provider
	}
	return a
}

func (s *hostingHandler) registerSocial() {
	s.admin.HandleFunc("GET /auth/social/{provider}/start", s.startSocialLogin)
	s.admin.HandleFunc("GET /auth/social/{provider}/callback", s.finishSocialLogin)
	s.admin.HandleFunc("GET /api/v1/auth/session", s.socialOptions)
	s.admin.HandleFunc("POST /api/v1/auth/logout", s.socialLogout)
	s.admin.HandleFunc("POST /api/v1/sites/claim", s.claimSocialSite)
	s.admin.HandleFunc("DELETE /api/v1/sites/{slug}/social/{provider}", s.disconnectSiteSocial)
}

func safeSocialReturn(value string) string {
	if len(value) > 256 {
		return "/console"
	}
	u, err := url.ParseRequestURI(value)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawPath != "" {
		return "/console"
	}
	switch u.Path {
	case "/activate", "/console", "/console/access":
		return u.Path
	case "/console/sites", "/settings":
		slug := u.Query().Get("site")
		if validSlug(slug) {
			return u.Path + "?site=" + slug
		}
		return u.Path
	default:
		return "/console"
	}
}

func (s *hostingHandler) socialCookieName(kind string) string {
	name := "kinpin-" + kind
	if s.cfg.baseURL.Scheme == "https" {
		return "__Host-" + name
	}
	return name
}

func (s *hostingHandler) readSocialCookie(r *http.Request, kind string) string {
	cookie, err := r.Cookie(s.socialCookieName(kind))
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *hostingHandler) setSocialCookie(w http.ResponseWriter, kind, value string, lifetime time.Duration) {
	maxAge := int(lifetime.Seconds())
	if lifetime <= 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.socialCookieName(kind), Value: value, Path: "/",
		HttpOnly: true, Secure: s.cfg.baseURL.Scheme == "https", SameSite: http.SameSiteLaxMode,
		MaxAge: maxAge, Expires: time.Now().Add(lifetime),
	})
}

func (s *hostingHandler) startSocialLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	name := r.PathValue("provider")
	provider, ok := s.social.providers[name]
	if !ok {
		writeError(w, http.StatusNotFound, "social sign-in is not configured for this provider")
		return
	}
	now := time.Now()
	flow := socialFlow{
		provider: name, returnTo: safeSocialReturn(r.URL.Query().Get("next")), state: rand.Text(),
		verifier: oauth2.GenerateVerifier(), nonce: rand.Text(), expiresAt: now.Add(socialFlowLifetime),
	}
	browserKey := rand.Text()
	a := s.social
	a.mu.Lock()
	delete(a.flows, s.readSocialCookie(r, "oauth-flow"))
	for key, pending := range a.flows {
		if !pending.expiresAt.After(now) {
			delete(a.flows, key)
		}
	}
	if len(a.flows) >= socialFlowLimit {
		a.mu.Unlock()
		socialRedirect(w, r, flow.returnTo, "busy")
		return
	}
	a.flows[browserKey] = flow
	a.mu.Unlock()
	s.setSocialCookie(w, "oauth-flow", browserKey, socialFlowLifetime)
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(flow.verifier)}
	if name == "google" {
		options = append(options, oidc.Nonce(flow.nonce), oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	http.Redirect(w, r, provider.AuthCodeURL(flow.state, options...), http.StatusSeeOther)
}

func (a *socialAuth) consumeFlow(key, state, provider string, now time.Time) (socialFlow, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	flow, ok := a.flows[key]
	if !ok || !flow.expiresAt.After(now) || provider != flow.provider ||
		subtle.ConstantTimeCompare([]byte(state), []byte(flow.state)) != 1 {
		return socialFlow{}, false
	}
	delete(a.flows, key)
	return flow, true
}

func socialRedirect(w http.ResponseWriter, r *http.Request, target, issue string) {
	destination, _ := url.Parse(target)
	if issue != "" {
		query := destination.Query()
		query.Set("socialLogin", issue)
		destination.RawQuery = query.Encode()
	}
	http.Redirect(w, r, destination.RequestURI(), http.StatusSeeOther)
}

func (s *hostingHandler) finishSocialLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	query := r.URL.Query()
	flow, ok := s.social.consumeFlow(s.readSocialCookie(r, "oauth-flow"), query.Get("state"), r.PathValue("provider"), time.Now())
	if !ok {
		socialRedirect(w, r, "/console", "expired")
		return
	}
	s.setSocialCookie(w, "oauth-flow", "", 0)
	if query.Get("error") == "access_denied" {
		socialRedirect(w, r, flow.returnTo, "cancelled")
		return
	}
	code := query.Get("code")
	if query.Get("error") != "" || code == "" || len(code) > 4096 {
		socialRedirect(w, r, flow.returnTo, "failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	account, err := s.social.exchange(ctx, flow, code)
	if err != nil {
		socialRedirect(w, r, flow.returnTo, "failed")
		return
	}
	session := s.social.createSession(account, s.readSocialCookie(r, "social-session"), time.Now())
	if session == "" {
		socialRedirect(w, r, flow.returnTo, "busy")
		return
	}
	s.setSocialCookie(w, "social-session", session, socialSessionLifetime)
	socialRedirect(w, r, flow.returnTo, "")
}

func (a *socialAuth) exchange(ctx context.Context, flow socialFlow, code string) (socialAccount, error) {
	provider := a.providers[flow.provider]
	ctx = context.WithValue(ctx, oauth2.HTTPClient, a.client)
	token, err := provider.Exchange(ctx, code, oauth2.VerifierOption(flow.verifier))
	if err != nil {
		return socialAccount{}, err
	}
	var subject string
	if flow.provider == "google" {
		raw, ok := token.Extra("id_token").(string)
		if !ok || len(raw) > 16384 {
			return socialAccount{}, errors.New("missing Google ID token")
		}
		proof, err := a.googleVerifier.Verify(ctx, raw)
		if err != nil || subtle.ConstantTimeCompare([]byte(proof.Nonce), []byte(flow.nonce)) != 1 {
			return socialAccount{}, errors.New("invalid Google ID token or nonce")
		}
		subject = proof.Subject
	} else {
		userID, err := a.githubUserID(ctx, token)
		if err != nil {
			return socialAccount{}, err
		}
		subject = strconv.FormatInt(userID, 10)
	}
	if subject == "" || len(subject) > 255 {
		return socialAccount{}, errors.New("missing provider account identifier")
	}
	hash := sha256.Sum256([]byte(flow.provider + "\x00" + subject))
	return socialAccount{provider: flow.provider, hash: hex.EncodeToString(hash[:])}, nil
}

func (a *socialAuth) githubUserID(ctx context.Context, token *oauth2.Token) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubUserURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Kinpin")
	res, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	var user struct{ ID int64 }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&user) != nil || user.ID <= 0 {
		return 0, errors.New("could not establish a GitHub identity")
	}
	return user.ID, nil
}

func (a *socialAuth) createSession(account socialAccount, previous string, now time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, previous)
	for key, session := range a.sessions {
		if !session.expiresAt.After(now) {
			delete(a.sessions, key)
		}
	}
	if len(a.sessions) >= socialSessionLimit {
		return ""
	}
	key := rand.Text()
	a.sessions[key] = socialSession{account: account, ref: rand.Text(), expiresAt: now.Add(socialSessionLifetime)}
	return key
}

func (s *hostingHandler) currentSocialSession(r *http.Request) socialSession {
	key := s.readSocialCookie(r, "social-session")
	if key == "" {
		return socialSession{}
	}
	a := s.social
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[key]
	if !ok || !session.expiresAt.After(time.Now()) {
		delete(a.sessions, key)
		return socialSession{}
	}
	return session
}

func (s *hostingHandler) socialOptions(w http.ResponseWriter, r *http.Request) {
	providers := make([]string, 0, len(socialProviderNames))
	for _, name := range socialProviderNames {
		if _, ok := s.social.providers[name]; ok {
			providers = append(providers, name)
		}
	}
	var session *socialSessionView
	if current := s.currentSocialSession(r); current.ref != "" {
		session = &socialSessionView{Provider: current.account.provider, Ref: current.ref}
	}
	writeJSON(w, http.StatusOK, struct {
		Providers []string           `json:"providers"`
		Session   *socialSessionView `json:"session,omitempty"`
	}{providers, session})
}

func (s *hostingHandler) socialLogout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.cfg.baseURL.String() {
		writeError(w, http.StatusForbidden, "sign out from the Kinpin origin")
		return
	}
	a := s.social
	a.mu.Lock()
	key := s.readSocialCookie(r, "social-session")
	if current, ok := a.sessions[key]; ok && current.expiresAt.After(time.Now()) && r.Header.Get("X-Kinpin-Session") != current.ref {
		a.mu.Unlock()
		writeError(w, http.StatusUnauthorized, "social session has changed")
		return
	}
	delete(a.sessions, key)
	delete(a.flows, s.readSocialCookie(r, "oauth-flow"))
	a.mu.Unlock()
	s.setSocialCookie(w, "social-session", "", 0)
	s.setSocialCookie(w, "oauth-flow", "", 0)
	w.WriteHeader(http.StatusNoContent)
}

func (s *hostingHandler) claimSocialSite(w http.ResponseWriter, r *http.Request) {
	account := accessForRequest(r).social
	if account.provider == "" {
		writeError(w, http.StatusForbidden, "social sign-in required")
		return
	}
	var body struct{ Token string }
	if !readObject(w, r, &body) {
		writeError(w, http.StatusBadRequest, "expected a site token")
		return
	}
	hash, ok := s.newSiteTokenHash(body.Token)
	if !ok {
		writeErrorCode(w, http.StatusBadRequest, "invalid_site_token", "valid site token required")
		return
	}
	entry, err := s.store.bindSocial(hash, account)
	switch {
	case errors.Is(err, errSiteMissing):
		writeErrorCode(w, http.StatusBadRequest, "invalid_site_token", "valid site token required")
	case errors.Is(err, errSocialBound):
		writeErrorCode(w, http.StatusConflict, "social_already_bound", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save social sign-in")
	default:
		writeJSON(w, http.StatusOK, s.view(entry))
	}
}

func (s *hostingHandler) disconnectSiteSocial(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if !access.admin && access.wallet == "" && access.slug == "" {
		writeError(w, http.StatusForbidden, "wallet or site access token required to disconnect a provider")
		return
	}
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	entry, err := s.store.removeSocial(entry.Slug, r.PathValue("provider"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save social sign-in")
		return
	}
	writeJSON(w, http.StatusOK, s.view(entry))
}
