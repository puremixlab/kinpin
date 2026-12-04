package main

import (
	"crypto/rand"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

const accountSettingsPath = "/console/access"

type accountView struct {
	AccountID       string             `json:"accountId,omitempty"`
	Activation      *activationSummary `json:"activation,omitempty"`
	Wallet          string             `json:"wallet,omitempty"`
	SocialProviders []string           `json:"socialProviders"`
	CurrentProvider string             `json:"currentProvider"`
}

type socialAccountLink struct {
	identity   loginIdentity
	accountID  string
	sessionRef string
	wallet     walletSession
	merge      bool
}

func (s *hostingHandler) registerAccount() {
	s.admin.HandleFunc("GET /api/v1/account", s.getAccount)
	s.admin.HandleFunc("POST /api/v1/account/wallet/challenge", s.issueAccountWalletChallenge)
	s.admin.HandleFunc(linkWalletPattern, s.linkAccountWallet)
	s.admin.HandleFunc("POST /api/v1/account/social/{provider}", s.startAccountSocialLink)
	s.admin.HandleFunc(unlinkIdentityPattern, s.unlinkAccountIdentity)
}

func userAccountAccess(w http.ResponseWriter, r *http.Request) (siteAccess, bool) {
	access := accessForRequest(r)
	if access.admin || !access.hasAccount() {
		writeError(w, http.StatusForbidden, errAccountMissing.Error())
		return siteAccess{}, false
	}
	if access.socialRef != "" && r.Header.Get("X-Kinpin-Session") != access.socialRef {
		writeError(w, http.StatusUnauthorized, "account session reference required")
		return siteAccess{}, false
	}
	return access, true
}

func (s *hostingHandler) currentAccountID(w http.ResponseWriter, access siteAccess) (string, bool) {
	if access.accountID != "" {
		return access.accountID, true
	}
	// A verified session from before the upgrade may have had no site yet.
	identity := access.loginIdentity()
	if err := s.store.ensureAccount(identity); err != nil {
		writeAccountError(w, err)
		return "", false
	}
	return s.store.accountID(identity), true
}

func (s *hostingHandler) accountView(identity loginIdentity) accountView {
	methods := s.store.accountMethods(identity)
	if len(methods) == 0 {
		methods[identity.provider] = identity.subject
	}
	wallet := methods[walletProvider]
	delete(methods, walletProvider)
	providers := slices.Sorted(maps.Keys(methods))
	if providers == nil {
		providers = []string{}
	}
	return accountView{Wallet: wallet, SocialProviders: providers, CurrentProvider: identity.provider}
}

func (s *hostingHandler) getAccount(w http.ResponseWriter, r *http.Request) {
	access, ok := userAccountAccess(w, r)
	if !ok {
		return
	}
	id, ok := s.currentAccountID(w, access)
	if !ok {
		return
	}
	activation, err := s.store.activationForAccount(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read account activation")
		return
	}
	view := s.accountView(access.loginIdentity())
	view.AccountID, view.Activation = id, &activation
	writeJSON(w, http.StatusOK, view)
}

func (s *hostingHandler) issueAccountWalletChallenge(w http.ResponseWriter, r *http.Request) {
	access, ok := userAccountAccess(w, r)
	if !ok {
		return
	}
	accountID, ok := s.currentAccountID(w, access)
	if ok {
		s.writeWalletChallenge(w, r, accountID)
	}
}

func (s *hostingHandler) linkAccountWallet(w http.ResponseWriter, r *http.Request) {
	access, ok := userAccountAccess(w, r)
	if !ok {
		return
	}
	if access.accountID == "" {
		writeAccountError(w, errAccountChanged)
		return
	}
	challenge, ok := s.verifyWalletProof(w, r, access.accountID)
	if !ok {
		return
	}
	current := access.loginIdentity()
	wallet := loginIdentity{walletProvider, challenge.Address}
	if err := s.store.linkIdentity(current, access.accountID, wallet, challenge.MergeAccounts); err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.accountView(current))
}

func (s *hostingHandler) startAccountSocialLink(w http.ResponseWriter, r *http.Request) {
	access, ok := userAccountAccess(w, r)
	if !ok {
		return
	}
	var input struct {
		Merge bool `json:"merge"`
	}
	if !readObject(w, r, &input) {
		writeError(w, http.StatusBadRequest, "expected account linking options")
		return
	}
	name := r.PathValue("provider")
	provider, ok := s.social.providerConfig(name)
	if !ok {
		writeError(w, http.StatusNotFound, "social sign-in is not configured for this provider")
		return
	}
	accountID, ok := s.currentAccountID(w, access)
	if !ok {
		return
	}
	flow := socialFlow{
		provider: name, returnTo: accountSettingsPath,
		link: socialAccountLink{identity: access.loginIdentity(), accountID: accountID, sessionRef: access.socialRef, merge: input.Merge},
	}
	if access.wallet != "" {
		_, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		flow.link.wallet = s.cfg.readWalletSession(token, time.Now())
	}
	target, ok := s.prepareSocialFlow(w, r, provider, flow)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "too many sign-in requests")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": target})
}

func (s *hostingHandler) finishAccountSocialLink(r *http.Request, link socialAccountLink, identity loginIdentity) error {
	s.siteLifecycle.Lock()
	defer s.siteLifecycle.Unlock()
	if link.sessionRef != "" && s.currentSocialSession(r).ref != link.sessionRef {
		return errAccountChanged
	}
	return s.store.linkIdentity(link.identity, link.accountID, identity, link.merge)
}

type walletReturn struct {
	Wallet    walletSession `json:"wallet"`
	AccountID string        `json:"accountId"`
	Nonce     string        `json:"nonce"`
	ExpiresAt int64         `json:"expiresAt"`
}

func (s *hostingHandler) walletReturnPurpose() string {
	return s.walletProofs.challengePurpose + "/oauth-return"
}

func (s *hostingHandler) returnAfterSocialFailure(w http.ResponseWriter, r *http.Request, flow socialFlow, result string) {
	if link := flow.link; link.wallet.Address != "" {
		const lifetime = time.Minute
		resume := walletReturn{
			Wallet: link.wallet, AccountID: link.accountID, Nonce: rand.Text(),
			ExpiresAt: time.Now().Add(lifetime).Unix(),
		}
		if ticket, err := s.cfg.sealWallet(s.walletReturnPurpose(), resume); err == nil {
			s.setSocialCookie(w, "wallet-return", ticket, lifetime)
		}
	}
	socialRedirect(w, r, flow.returnTo, result)
}

func (s *hostingHandler) resumeWalletAfterSocialFailure(w http.ResponseWriter, r *http.Request) *walletSessionView {
	if r.Header.Get("X-Kinpin-Wallet-Return") != "1" {
		return nil
	}
	ticket := s.readSocialCookie(r, "wallet-return")
	if ticket == "" {
		return nil
	}
	s.setSocialCookie(w, "wallet-return", "", 0)
	now := time.Now()
	var resume walletReturn
	if !s.cfg.openWallet(s.walletReturnPurpose(), ticket, &resume) || resume.Wallet.ExpiresAt <= now.Unix() ||
		resume.AccountID == "" || s.store.accountID(loginIdentity{walletProvider, resume.Wallet.Address}) != resume.AccountID ||
		!s.walletProofs.consume("return/"+resume.Nonce, time.Unix(resume.ExpiresAt, 0), now) {
		return nil
	}
	view, err := s.cfg.walletSessionView(resume.Wallet)
	if err != nil {
		return nil
	}
	return &view
}

func (s *hostingHandler) unlinkAccountIdentity(w http.ResponseWriter, r *http.Request) {
	access, ok := userAccountAccess(w, r)
	if !ok {
		return
	}
	provider := r.PathValue("provider")
	if provider != walletProvider && !slices.Contains(socialProviderNames[:], provider) {
		writeError(w, http.StatusNotFound, "unknown sign-in provider")
		return
	}
	if err := s.store.unlinkIdentity(access.loginIdentity(), access.accountID, provider); err != nil {
		writeAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func accountErrorCode(err error) string {
	switch {
	case errors.Is(err, errAccountMergeRequired):
		return "account_merge_required"
	case errors.Is(err, errAccountProviderConflict):
		return "account_provider_conflict"
	case errors.Is(err, errLastLoginMethod):
		return "last_login_method"
	case errors.Is(err, errAccountMissing), errors.Is(err, errAccountChanged):
		return "account_changed"
	default:
		return "account_link_failed"
	}
}

func writeAccountError(w http.ResponseWriter, err error) {
	code := accountErrorCode(err)
	if code == "account_link_failed" {
		writeErrorCode(w, http.StatusInternalServerError, code, "could not update account sign-in methods")
		return
	}
	writeErrorCode(w, http.StatusConflict, code, err.Error())
}
