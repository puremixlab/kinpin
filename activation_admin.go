package main

import (
	"errors"
	"net/http"
	"time"
)

func (s *hostingHandler) registerActivationPolicy() {
	s.admin.HandleFunc("GET /api/v1/admin/activation", s.getActivationPolicy)
	s.admin.HandleFunc("PUT /api/v1/admin/activation", s.putActivationPolicy)
	s.admin.HandleFunc("GET /api/v1/admin/activation/accounts/{accountId}", s.manageActivationAccount)
	s.admin.HandleFunc("PUT /api/v1/admin/activation/accounts/{accountId}", s.manageActivationAccount)
	s.admin.HandleFunc("PUT /api/v1/admin/activation/sites/{slug}", s.putActivationSiteOwner)
}

func activationAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !accessForRequest(r).admin {
		writeError(w, http.StatusForbidden, "administrator access required")
		return false
	}
	return true
}

func validStorageLimit(limit *int64) bool {
	return limit == nil || (*limit >= 0 && *limit <= maxStorageLimitBytes)
}

func (s *hostingHandler) getActivationPolicy(w http.ResponseWriter, r *http.Request) {
	if !activationAdmin(w, r) {
		return
	}
	policy, err := readActivationPolicy(s.store.db.QueryRow)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read activation policy")
		return
	}
	s.writeActivationPolicy(w, policy)
}

func (s *hostingHandler) putActivationPolicy(w http.ResponseWriter, r *http.Request) {
	if !activationAdmin(w, r) {
		return
	}
	var input struct {
		SelfServiceEnabled        *bool  `json:"selfServiceEnabled"`
		LegacyCodeIssuanceEnabled *bool  `json:"legacyCodeIssuanceEnabled"`
		DefaultSiteLimit          *int   `json:"defaultSiteLimit"`
		DefaultStorageLimitBytes  *int64 `json:"defaultStorageLimitBytes"`
	}
	if !readObject(w, r, &input) || input.SelfServiceEnabled == nil || input.LegacyCodeIssuanceEnabled == nil ||
		input.DefaultSiteLimit == nil || *input.DefaultSiteLimit < 0 || *input.DefaultSiteLimit > maxSiteLimit ||
		!validStorageLimit(input.DefaultStorageLimitBytes) {
		writeErrorCode(w, http.StatusBadRequest, "invalid_activation_policy", "invalid activation policy")
		return
	}
	policy := activationPolicy{*input.SelfServiceEnabled, *input.LegacyCodeIssuanceEnabled, *input.DefaultSiteLimit, input.DefaultStorageLimitBytes}
	if err := s.store.setActivationPolicy(policy); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save activation policy")
		return
	}
	s.writeActivationPolicy(w, policy)
}

func (s *hostingHandler) writeActivationPolicy(w http.ResponseWriter, policy activationPolicy) {
	writeJSON(w, http.StatusOK, struct {
		activationPolicy
		StorageEnforcementConfigured bool `json:"storageEnforcementConfigured"`
	}{policy, s.cfg.storage.configured()})
}

type activationOverrideView struct {
	activationOverride
	Eligible bool `json:"eligible"`
}

func (s *hostingHandler) manageActivationAccount(w http.ResponseWriter, r *http.Request) {
	if !activationAdmin(w, r) {
		return
	}
	var value *activationOverride
	if r.Method == http.MethodPut {
		var input *struct {
			activationOverride
			Eligible *bool `json:"eligible"` // Accepted for compatibility with older clients.
		}
		if !readObject(w, r, &input) || input == nil ||
			(input.SiteLimit != nil && (*input.SiteLimit < 0 || *input.SiteLimit > maxSiteLimit)) ||
			!validStorageLimit(input.StorageLimitBytes) {
			writeErrorCode(w, http.StatusBadRequest, "invalid_activation_account", "invalid account limits")
			return
		}
		value = &input.activationOverride
	}
	id := r.PathValue("accountId")
	settings, err := s.store.activationAccount(id, value)
	if errors.Is(err, errAccountMissing) {
		writeErrorCode(w, http.StatusNotFound, "account_not_found", "account not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not manage account activation")
		return
	}
	usage, err := s.store.activationForAccount(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read account activation")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		AccountID  string                 `json:"accountId"`
		Overrides  activationOverrideView `json:"overrides"`
		Activation activationSummary      `json:"activation"`
	}{id, activationOverrideView{activationOverride: settings, Eligible: true}, usage})
}

func (s *hostingHandler) putActivationSiteOwner(w http.ResponseWriter, r *http.Request) {
	if !activationAdmin(w, r) {
		return
	}
	var input struct {
		AccountID string `json:"accountId"`
	}
	if !readObject(w, r, &input) || input.AccountID == "" {
		writeErrorCode(w, http.StatusBadRequest, "invalid_activation_account", "accountId is required")
		return
	}
	slug := r.PathValue("slug")
	switch err := s.store.assignQuotaAccount(slug, input.AccountID); {
	case errors.Is(err, errAccountMissing):
		writeErrorCode(w, http.StatusNotFound, "account_not_found", "account not found")
	case errors.Is(err, errSiteMissing):
		writeErrorCode(w, http.StatusNotFound, "site_not_found", "site not found")
	case errors.Is(err, errQuotaOwnerConflict):
		writeErrorCode(w, http.StatusConflict, "quota_owner_conflict", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not assign quota owner")
	default:
		s.tracker.queue(slug)
		writeJSON(w, http.StatusOK, input)
	}
}

func (s *hostingHandler) issueActivationCode() (activationCode, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	policy, err := readActivationPolicy(s.store.db.QueryRow)
	if err != nil {
		return activationCode{}, err
	}
	if !policy.LegacyCodeIssuanceEnabled {
		return activationCode{}, errLegacyCodeIssuanceDisabled
	}
	return s.cfg.issueActivation(time.Now())
}

var errLegacyCodeIssuanceDisabled = errors.New("legacy activation code issuance is disabled")
