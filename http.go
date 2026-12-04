package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type hostingHandler struct {
	commentsPublic *http.ServeMux
	cfg            config
	store          *siteStore
	tracker        *tracker
	admin          *http.ServeMux
	gateway        http.Handler
	swarmProxy     http.Handler
	swarmPeerID    string
	walletProofs   *walletProofs
	social         *socialAuth
	adminAuth      *adminAuth
	brand          *brandState
	telegram       *telegramReview
	siteLifecycle  sync.RWMutex
}

type snapshotView struct {
	snapshot
	URL string `json:"url"`
}

type siteView struct {
	CommentsEnabled         bool               `json:"commentsEnabled,omitempty"`
	CommentCounts           *commentCountsView `json:"commentCounts,omitempty"`
	TelegramReviewAvailable bool               `json:"telegramReviewAvailable,omitempty"`
	Slug                    string             `json:"slug"`
	DisplayName             string             `json:"displayName,omitempty"`
	Source                  string             `json:"source"`
	Revision                string             `json:"revision,omitempty"`
	Status                  string             `json:"status"`
	SwarmPeerID             string             `json:"swarmPeerId,omitempty"`
	URL                     string             `json:"url"`
	Gateway                 *gatewayView       `json:"gateway,omitempty"`
	LastChecked             *time.Time         `json:"lastChecked,omitempty"`
	Observed                string             `json:"observed,omitempty"`
	LastError               string             `json:"lastError,omitempty"`
	LastErrorCode           string             `json:"lastErrorCode,omitempty"`
	Current                 *snapshotView      `json:"current,omitempty"`
	Snapshots               []snapshotView     `json:"snapshots"`
}

type gatewayView struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

type siteAccess struct {
	admin     bool
	adminRef  string
	adminUser string
	slug      string
	wallet    string
	social    socialAccount
	socialRef string
	accountID string
}

func (a siteAccess) loginIdentity() loginIdentity {
	if a.wallet != "" {
		return loginIdentity{walletProvider, a.wallet}
	}
	return loginIdentity{a.social.provider, a.social.hash}
}

func (a siteAccess) hasAccount() bool {
	return a.loginIdentity().valid()
}

func (a siteAccess) canView(entry site) bool {
	return a.admin || (a.slug != "" && a.slug == entry.Slug) ||
		(a.accountID != "" && slices.Contains(entry.AccountIDs, a.accountID))
}

type siteAccessKey struct{}

const (
	deleteSitePattern     = "DELETE /api/v1/sites/{slug}"
	linkWalletPattern     = "POST /api/v1/account/wallet"
	unlinkIdentityPattern = "DELETE /api/v1/account/identities/{provider}"
)

func newHandler(cfg config, store *siteStore, tracker *tracker, transport http.RoundTripper) *hostingHandler {
	brand := cfg.brand
	if brand == nil {
		brand, _ = openBrandState("", cfg.ensGatewayDomain, branding{})
	}
	s := &hostingHandler{
		cfg: cfg, store: store, tracker: tracker,
		admin: http.NewServeMux(), gateway: newGatewayProxy(cfg, transport),
		walletProofs: newWalletProofs(),
		social:       newSocialAuth(cfg),
		adminAuth:    newAdminAuth(cfg),
		brand:        brand,
		telegram:     newTelegramReview(cfg, store),
	}
	s.admin.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.admin.HandleFunc("GET /api/v1/sites", s.listSites)
	s.admin.HandleFunc("POST /api/v1/sites", s.registerSite)
	s.admin.HandleFunc("POST /api/v1/sites/activation-codes", s.createActivation)
	s.admin.HandleFunc("POST /api/v1/sites/wallet/challenge", s.issueWalletChallenge)
	s.admin.HandleFunc("POST /api/v1/sites/wallet/verify", s.verifyWalletChallenge)
	s.admin.HandleFunc("GET /api/v1/sites/{slug}", s.getSite)
	s.admin.HandleFunc("GET /api/v1/sites/{slug}/storage", s.getSiteStorage)
	s.admin.HandleFunc(deleteSitePattern, s.deleteSite)
	s.admin.HandleFunc("POST /api/v1/sites/{slug}/sync", s.syncSite)
	s.admin.HandleFunc("PUT /api/v1/sites/{slug}/settings", s.updateSettings)
	s.admin.HandleFunc("GET /api/v1/sites/{slug}/access", s.getSiteToken)
	s.admin.HandleFunc("PUT /api/v1/sites/{slug}/access", s.updateAccess)
	s.admin.HandleFunc("PUT /api/v1/sites/{slug}/wallet", s.bindSiteWallet)
	s.registerSettingsPage()
	s.registerBrand()
	s.registerComments()
	if s.telegram != nil {
		s.registerTelegramSettings()
	}
	s.registerSocial()
	s.registerAccount()
	s.registerActivationPolicy()
	s.registerAdminAuth()
	return s
}

func newSwarmProxy(target *url.URL, transport http.RoundTripper) http.Handler {
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.Header.Del("Authorization")
			request.Out.Header.Del("Cookie")
		},
	}
}

func (s *hostingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	baseHost := s.cfg.baseURL.Hostname()
	if s.telegram != nil && s.telegram.matchesWebhook(host, r.URL.Path) {
		defer s.lockSiteRequest(r)()
		s.telegram.serveWebhook(w, r)
		return
	}
	if host == baseHost {
		if s.swarmProxy != nil && r.Method == http.MethodGet && r.URL.Path == "/" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			s.swarmProxy.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/sites") || strings.HasPrefix(r.URL.Path, "/api/v1/comments/") ||
			strings.HasPrefix(r.URL.Path, "/api/v1/account") {
			defer s.lockSiteRequest(r)()
		}
		if publicCommentPath(r.URL.Path) {
			s.commentsPublic.ServeHTTP(w, r)
			return
		}
		if !publicAdminPath(r.URL.Path) {
			access := s.authorize(r)
			if !access.admin && access.slug == "" && !access.hasAccount() {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "valid access token required")
				return
			}
			if access.adminRef != "" || access.socialRef != "" {
				write := r.Method != http.MethodGet && r.Method != http.MethodHead
				if write && r.Header.Get("Origin") != s.cfg.baseURL.String() {
					writeError(w, http.StatusForbidden, "signed-in changes must use the Kinpin origin")
					return
				}
				ref := r.Header.Get("X-Kinpin-Session")
				switch {
				case ref != "" && access.adminRef != "" && ref == access.adminRef:
				case ref != "" && access.socialRef != "" && ref == access.socialRef:
					access.admin = false
					access.adminRef = ""
					access.adminUser = ""
				case !write && ref == "":
				default:
					writeError(w, http.StatusUnauthorized, "social session has changed")
					return
				}
			}
			access.accountID = s.store.accountID(access.loginIdentity())
			r = r.WithContext(context.WithValue(r.Context(), siteAccessKey{}, access))
		}
		s.admin.ServeHTTP(w, r)
		return
	}

	label, isHosted := strings.CutSuffix(host, s.cfg.hostedSuffix())
	if isHosted && labelPattern.MatchString(label) {
		s.serveSite(w, r, label)
		return
	}
	if cfgDomain := s.cfg.ensGatewayDomain; cfgDomain != "" {
		if label, ok := strings.CutSuffix(host, "."+cfgDomain); ok {
			source := label + ".eth"
			if s.cfg.ensGatewayHost(source) == host {
				s.serveENSGateway(w, r, source)
				return
			}
			w.WriteHeader(http.StatusMisdirectedRequest)
			return
		}
	}
	http.NotFound(w, r)
}

// Keep authorization and request writes within the same lifetime of a registration or account grant.
func (s *hostingHandler) lockSiteRequest(r *http.Request) func() {
	if r.Method == http.MethodDelete || r.Method == http.MethodPost {
		_, pattern := s.admin.Handler(r)
		switch pattern {
		case deleteSitePattern, linkWalletPattern, unlinkIdentityPattern:
			s.siteLifecycle.Lock()
			return s.siteLifecycle.Unlock
		}
	}
	s.siteLifecycle.RLock()
	return s.siteLifecycle.RUnlock
}

func (s *hostingHandler) authorize(r *http.Request) siteAccess {
	authorization := r.Header.Get("Authorization")
	if authorization == "" {
		adminSess := s.currentAdminSession(r)
		socialSess := s.currentSocialSession(r)
		return siteAccess{
			admin:     adminSess.ref != "",
			adminRef:  adminSess.ref,
			adminUser: adminSess.username,
			social:    socialSess.account,
			socialRef: socialSess.ref,
		}
	}
	scheme, token, _ := strings.Cut(authorization, " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return siteAccess{}
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.token)) == 1 {
		return siteAccess{admin: true}
	}
	if address := s.cfg.sessionWallet(token, time.Now()); address != "" {
		return siteAccess{wallet: address}
	}
	if hash, ok := customerTokenHash(token); ok {
		slug, legacy := s.store.siteForToken(hash)
		if legacy {
			s.rememberLegacySiteToken(slug, hash, token)
		}
		return siteAccess{slug: slug}
	}
	return siteAccess{}
}

func customerTokenHash(token string) (string, bool) {
	encoded, prefixed := strings.CutPrefix(token, "kp_")
	if !prefixed || len(encoded) != 43 {
		return "", false
	}
	if decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded); err != nil || len(decoded) != 32 {
		return "", false
	}
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:]), true
}

func accessForRequest(r *http.Request) siteAccess {
	access, _ := r.Context().Value(siteAccessKey{}).(siteAccess)
	return access
}

func (s *hostingHandler) visibleSite(r *http.Request) (site, bool) {
	slug := r.PathValue("slug")
	access := accessForRequest(r)
	if entry, ok := s.store.get(slug); ok && access.canView(entry) {
		return entry, true
	}
	return site{}, false
}

func (s *hostingHandler) visibleEntries(access siteAccess) []site {
	if access.slug != "" {
		if entry, ok := s.store.get(access.slug); ok {
			return []site{entry}
		}
		return nil
	}
	return s.store.list(access.canView)
}

func (s *hostingHandler) listSites(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if access.admin {
		w.Header().Set("X-Kinpin-Access", "administrator")
	}
	entries := s.visibleEntries(access)
	views := make([]siteView, 0, len(entries))
	for _, entry := range entries {
		views = append(views, s.view(entry))
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *hostingHandler) registerSite(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if !access.admin && !access.hasAccount() {
		writeError(w, http.StatusForbidden, "administrator or account sign-in required")
		return
	}
	var input struct {
		Slug, Source   string
		Token          *string `json:"token"`
		ActivationCode *string `json:"activationCode"`
	}
	if !readObject(w, r, &input) || (access.admin && (input.Token != nil || input.ActivationCode != nil)) {
		writeError(w, http.StatusBadRequest, "expected slug and source, with a site token for customer activation")
		return
	}
	if !validSlug(input.Slug) {
		writeErrorCode(w, http.StatusBadRequest, "invalid_slug", "slug must be 1–40 lowercase letters, digits or hyphens, with no leading, trailing or double hyphens")
		return
	}
	source, err := normalizeSource(input.Source)
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_source", err.Error())
		return
	}
	var entry site
	var created bool
	if access.admin {
		entry, created, err = s.store.add(input.Slug, source)
	} else {
		var activationID string
		if input.ActivationCode != nil {
			activationID = s.cfg.activationID(*input.ActivationCode, time.Now())
			if activationID == "" {
				writeErrorCode(w, http.StatusBadRequest, "invalid_activation", "activation code is invalid or expired")
				return
			}
		}
		if input.Token == nil {
			writeError(w, http.StatusBadRequest, "a site token is required for customer activation")
			return
		}
		hash, ok := s.newSiteTokenHash(*input.Token)
		if !ok {
			writeError(w, http.StatusBadRequest, "use kp_ followed by 32 random bytes encoded as base64url")
			return
		}
		token := s.protectSiteToken(input.Slug, hash, *input.Token)
		if activationID != "" {
			entry, created, err = s.store.redeem(input.Slug, source, access, activationID, token)
		} else {
			if token.ciphertext == "" {
				writeErrorCode(w, http.StatusServiceUnavailable, "site_token_storage_unavailable", "site token storage is unavailable")
				return
			}
			entry, created, err = s.store.registerSelfService(input.Slug, source, access.loginIdentity(), token)
		}
	}
	switch {
	case errors.Is(err, errSlugReserved):
		writeErrorCode(w, http.StatusBadRequest, "slug_reserved", err.Error())
		return
	case errors.Is(err, errSlugTaken):
		writeErrorCode(w, http.StatusConflict, "slug_taken", "slug is already registered")
		return
	case errors.Is(err, errSelfServiceDisabled):
		writeErrorCode(w, http.StatusForbidden, "self_service_disabled", err.Error())
		return
	case errors.Is(err, errAccountNotEligible):
		writeErrorCode(w, http.StatusForbidden, "activation_not_eligible", err.Error())
		return
	case errors.Is(err, errSiteQuotaExceeded):
		writeErrorCode(w, http.StatusConflict, "site_quota_exceeded", err.Error())
		return
	case errors.Is(err, errCodeUsed):
		writeErrorCode(w, http.StatusConflict, "activation_used", err.Error())
		return
	case errors.Is(err, errTokenUsed):
		writeErrorCode(w, http.StatusConflict, "token_taken", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save site")
		return
	}
	if created {
		s.tracker.queue(entry.Slug)
		w.Header().Set("Location", "/api/v1/sites/"+entry.Slug)
		writeJSON(w, http.StatusCreated, s.view(entry))
		return
	}
	writeJSON(w, http.StatusOK, s.view(entry))
}

func (s *hostingHandler) getSite(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, "site not found")
		return
	}
	writeJSON(w, http.StatusOK, s.view(entry))
}

func (s *hostingHandler) getSiteStorage(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, "site not found")
		return
	}
	usage, err := s.store.siteStorage(entry)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read site storage")
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (s *hostingHandler) deleteSite(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if !access.admin && !access.hasAccount() {
		writeError(w, http.StatusForbidden, "administrator or account sign-in required")
		return
	}
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	if revision, set := r.URL.Query()["revision"]; set && (len(revision) != 1 || revision[0] != entry.SourceRevision) {
		writeErrorCode(w, http.StatusConflict, "site_changed", "站点信息已更新，请刷新后再确认删除。")
		return
	}
	if err := s.store.deleteSite(entry.Slug); err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete site")
		return
	}
	s.tracker.removePending(entry.Slug)
	if entry.TelegramBot != nil {
		if bot, err := s.telegram.botForSite(entry); err == nil {
			bot.unregister(r.Context())
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *hostingHandler) syncSite(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, "site not found")
		return
	}
	s.tracker.queue(entry.Slug)
	writeJSON(w, http.StatusAccepted, s.view(entry))
}

func (s *hostingHandler) updateSettings(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var input siteSettingsUpdate
	if !readObject(w, r, &input) || (input.DisplayName == nil && input.Source == nil && input.GatewayEnabled == nil) {
		writeError(w, http.StatusBadRequest, "expected displayName, source or gatewayEnabled")
		return
	}
	if input.DisplayName != nil {
		name := strings.TrimSpace(*input.DisplayName)
		if utf8.RuneCountInString(name) > maxSiteNameLength || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			writeErrorCode(w, http.StatusBadRequest, "invalid_display_name", "displayName must be up to 80 characters without control characters")
			return
		}
		input.DisplayName = &name
	}
	if input.Source != nil {
		source, err := normalizeSource(*input.Source)
		if err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_source", err.Error())
			return
		}
		input.Source = &source
	}
	entry, sourceChanged, err := s.store.updateSettings(entry.Slug, input, s.cfg.ensGatewayHost)
	switch {
	case errors.Is(err, errGatewayUnavailable):
		writeErrorCode(w, http.StatusBadRequest, "gateway_unavailable", err.Error())
		return
	case errors.Is(err, errGatewayUsed):
		writeErrorCode(w, http.StatusConflict, "gateway_in_use", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	if sourceChanged || (input.GatewayEnabled != nil && entry.GatewayEnabled && entry.ActiveENSTarget == "") {
		s.tracker.queue(entry.Slug)
	}
	writeJSON(w, http.StatusOK, s.view(entry))
}

func (s *hostingHandler) updateAccess(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if !access.admin && !access.hasAccount() {
		writeError(w, http.StatusForbidden, "administrator or account sign-in required")
		return
	}
	if _, ok := s.visibleSite(r); !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var input struct {
		Token *string `json:"token"`
	}
	if !readObject(w, r, &input) || input.Token == nil {
		writeError(w, http.StatusBadRequest, "expected a token string")
		return
	}
	slug := r.PathValue("slug")
	var token storedSiteToken
	if *input.Token != "" {
		hash, ok := s.newSiteTokenHash(*input.Token)
		if !ok {
			writeError(w, http.StatusBadRequest, "use kp_ followed by 32 random bytes encoded as base64url")
			return
		}
		token = s.protectSiteToken(slug, hash, *input.Token)
	}
	switch err := s.store.setToken(slug, token); {
	case errors.Is(err, errSiteMissing):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errTokenUsed):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save access settings")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *hostingHandler) newSiteTokenHash(token string) (string, bool) {
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.token)) == 1 {
		return "", false
	}
	return customerTokenHash(token)
}

func readObject(w http.ResponseWriter, r *http.Request, out any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	return decoder.Decode(out) == nil && decoder.Decode(new(any)) == io.EOF
}

func (s *hostingHandler) view(entry site) siteView {
	view := siteView{
		CommentsEnabled:         entry.CommentsEnabled,
		TelegramReviewAvailable: s.telegram != nil,
		Slug:                    entry.Slug, DisplayName: entry.DisplayName, Source: entry.Source, Revision: entry.SourceRevision,
		Status: "pending", URL: s.siteURL(entry.Slug), SwarmPeerID: s.swarmPeerID,
		LastChecked: entry.LastChecked, Observed: entry.Observed, LastError: entry.LastError, LastErrorCode: entry.LastErrorCode,
		Snapshots: make([]snapshotView, 0, len(entry.Snapshots)),
	}
	if len(entry.Comments) > 0 {
		counts := countComments(entry)
		view.CommentCounts = &counts
	}
	if host := s.cfg.ensGatewayHost(entry.Source); host != "" {
		view.Gateway = &gatewayView{URL: "https://" + host + "/", Enabled: entry.GatewayEnabled}
	}
	for _, version := range entry.Snapshots {
		item := snapshotView{snapshot: version, URL: s.siteURL(entry.Slug + "--" + version.ID)}
		view.Snapshots = append(view.Snapshots, item)
		if version.ID == entry.ActiveID {
			view.Current = &item
		}
	}
	switch {
	case s.tracker.syncing(entry.Slug):
		view.Status = "syncing"
	case entry.LastError != "" && view.Current != nil:
		view.Status = "degraded"
	case entry.LastError != "":
		view.Status = "error"
	case view.Current != nil:
		view.Status = "ready"
	}
	return view
}

func (s *hostingHandler) siteURL(label string) string {
	u := *s.cfg.baseURL
	u.Host = label + s.cfg.hostedSuffix()
	if port := s.cfg.baseURL.Port(); port != "" {
		u.Host = net.JoinHostPort(u.Host, port)
	}
	u.Path = "/"
	return u.String()
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeErrorCode(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func writeJSON(w http.ResponseWriter, status int, response any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}
