package main

import (
	"log"
	"net/http"
)

func siteTokenContext(slug, hash string) []byte {
	return []byte("kinpin-site-token-v1\x00" + slug + "\x00" + hash)
}

func (s *hostingHandler) protectSiteToken(slug, hash, token string) storedSiteToken {
	protected := storedSiteToken{hash: hash}
	if s.cfg.siteTokenVault != nil {
		protected.ciphertext = s.cfg.siteTokenVault.seal(token, siteTokenContext(slug, hash))
	}
	return protected
}

func (s *hostingHandler) rememberLegacySiteToken(slug, hash, token string) {
	if s.cfg.siteTokenVault == nil {
		return
	}
	if err := s.store.saveLegacyToken(slug, s.protectSiteToken(slug, hash, token)); err != nil {
		log.Printf("Could not save a viewable site token for %q: %v", slug, err)
	}
}

func (s *hostingHandler) getSiteToken(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	if !access.admin && !access.hasAccount() {
		writeError(w, http.StatusForbidden, "administrator or account sign-in required")
		return
	}
	if (access.adminRef != "" || access.socialRef != "") && r.Header.Get("X-Kinpin-Session") == "" {
		writeError(w, http.StatusUnauthorized, "account session reference required")
		return
	}
	entry, ok := s.visibleSite(r)
	switch {
	case !ok:
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	case entry.TokenHash == "":
		writeErrorCode(w, http.StatusNotFound, "site_token_not_configured", "a site token has not been configured")
		return
	case s.cfg.siteTokenVault == nil:
		writeErrorCode(w, http.StatusServiceUnavailable, "site_token_unavailable", "could not read the site token")
		return
	case entry.TokenCiphertext == "":
		writeErrorCode(w, http.StatusNotFound, "site_token_not_saved", "the existing site token has not been saved for viewing")
		return
	}
	token, err := s.cfg.siteTokenVault.open(entry.TokenCiphertext, siteTokenContext(entry.Slug, entry.TokenHash))
	hash, valid := s.newSiteTokenHash(token)
	if err != nil || !valid || hash != entry.TokenHash {
		writeErrorCode(w, http.StatusServiceUnavailable, "site_token_unavailable", "could not read the site token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}
