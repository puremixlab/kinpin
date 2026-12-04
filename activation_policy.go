package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
)

const maxSiteLimit = 10000
const maxStorageLimitBytes int64 = 1<<53 - 1

var (
	errSelfServiceDisabled = errors.New("self-service activation is paused")
	errAccountNotEligible  = errors.New("this account is not enrolled for self-service activation")
	errSiteQuotaExceeded   = errors.New("this account has reached its site limit")
	errQuotaOwnerConflict  = errors.New("this site already has a quota owner")
)

const activationPolicySchema = `
	CREATE TABLE IF NOT EXISTS activation_policy (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		self_service INTEGER NOT NULL,
		code_issuance INTEGER NOT NULL,
		sites INTEGER NOT NULL,
		storage_bytes INTEGER
	);
	CREATE TABLE IF NOT EXISTS activation_accounts (
		account_id TEXT PRIMARY KEY NOT NULL,
		eligible INTEGER NOT NULL,
		sites INTEGER,
		storage_bytes INTEGER
	) WITHOUT ROWID;
`

type activationPolicy struct {
	SelfServiceEnabled        bool   `json:"selfServiceEnabled"`
	LegacyCodeIssuanceEnabled bool   `json:"legacyCodeIssuanceEnabled"`
	DefaultSiteLimit          int    `json:"defaultSiteLimit"`
	DefaultStorageLimitBytes  *int64 `json:"defaultStorageLimitBytes"`
}

type activationOverride struct {
	Eligible          bool   `json:"eligible"`
	SiteLimit         *int   `json:"siteLimit"`
	StorageLimitBytes *int64 `json:"storageLimitBytes"`
}

type activationSummary struct {
	Eligible          bool                `json:"eligible"`
	CanRegister       bool                `json:"canRegister"`
	Reason            string              `json:"reason,omitempty"`
	SiteLimit         int                 `json:"siteLimit"`
	UsedSites         int                 `json:"usedSites"`
	RemainingSites    int                 `json:"remainingSites"`
	StorageLimitBytes *int64              `json:"-"`
	Storage           accountStorageUsage `json:"storage"`
}

func defaultActivationPolicy() activationPolicy {
	return activationPolicy{SelfServiceEnabled: true, LegacyCodeIssuanceEnabled: true, DefaultSiteLimit: 1}
}

func readActivationPolicy(row func(string, ...any) *sql.Row) (activationPolicy, error) {
	var policy activationPolicy
	err := row("SELECT self_service, code_issuance, sites, storage_bytes FROM activation_policy WHERE id = 1").Scan(
		&policy.SelfServiceEnabled, &policy.LegacyCodeIssuanceEnabled, &policy.DefaultSiteLimit, &policy.DefaultStorageLimitBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultActivationPolicy(), nil
	}
	return policy, err
}

func readActivationOverride(row func(string, ...any) *sql.Row, id string) (activationOverride, error) {
	var settings activationOverride
	err := row("SELECT eligible, sites, storage_bytes FROM activation_accounts WHERE account_id = ?", id).Scan(
		&settings.Eligible, &settings.SiteLimit, &settings.StorageLimitBytes)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return settings, err
}

func writeActivationOverride(exec func(string, ...any) (sql.Result, error), id string, value activationOverride) error {
	_, err := exec(`INSERT INTO activation_accounts (account_id, eligible, sites, storage_bytes)
		VALUES (?, ?, ?, ?) ON CONFLICT(account_id) DO UPDATE SET
		eligible = excluded.eligible, sites = excluded.sites, storage_bytes = excluded.storage_bytes`,
		id, value.Eligible, value.SiteLimit, value.StorageLimitBytes)
	return err
}

func accountExists(row func(string, ...any) *sql.Row, id string) (bool, error) {
	var exists bool
	err := row("SELECT EXISTS (SELECT 1 FROM account_identities WHERE account_id = ?)", id).Scan(&exists)
	return exists, err
}

func (s *siteStore) setActivationPolicy(value activationPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO activation_policy (id, self_service, code_issuance, sites, storage_bytes)
		VALUES (1, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET self_service = excluded.self_service,
		code_issuance = excluded.code_issuance, sites = excluded.sites, storage_bytes = excluded.storage_bytes`,
		value.SelfServiceEnabled, value.LegacyCodeIssuanceEnabled, value.DefaultSiteLimit, value.DefaultStorageLimitBytes)
	return err
}

func (s *siteStore) activationAccount(id string, value *activationOverride) (activationOverride, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exists, err := accountExists(s.db.QueryRow, id)
	if err != nil {
		return activationOverride{}, err
	}
	if !exists {
		return activationOverride{}, errAccountMissing
	}
	if value == nil {
		return readActivationOverride(s.db.QueryRow, id)
	}
	return *value, writeActivationOverride(s.db.Exec, id, *value)
}

func mergeActivationOverrides(tx *sql.Tx, id, otherID string) error {
	policy, err := readActivationPolicy(tx.QueryRow)
	if err != nil {
		return err
	}
	first, err := readActivationOverride(tx.QueryRow, id)
	if err != nil {
		return err
	}
	second, err := readActivationOverride(tx.QueryRow, otherID)
	if err != nil {
		return err
	}
	if !first.Eligible && !second.Eligible && first.SiteLimit == nil && second.SiteLimit == nil &&
		first.StorageLimitBytes == nil && second.StorageLimitBytes == nil {
		return nil
	}
	merged := activationOverride{Eligible: first.Eligible || second.Eligible}
	if first.SiteLimit != nil || second.SiteLimit != nil {
		current, incoming := policy.DefaultSiteLimit, policy.DefaultSiteLimit
		if first.SiteLimit != nil {
			current = *first.SiteLimit
		}
		if second.SiteLimit != nil {
			incoming = *second.SiteLimit
		}
		limit := max(current, incoming)
		merged.SiteLimit = &limit
	}
	if first.StorageLimitBytes != nil || second.StorageLimitBytes != nil {
		current, incoming := policy.DefaultStorageLimitBytes, policy.DefaultStorageLimitBytes
		if first.StorageLimitBytes != nil {
			current = first.StorageLimitBytes
		}
		if second.StorageLimitBytes != nil {
			incoming = second.StorageLimitBytes
		}
		merged.StorageLimitBytes = current
		if current == nil || (incoming != nil && *incoming > *current) {
			merged.StorageLimitBytes = incoming
		}
	}
	if err := writeActivationOverride(tx.Exec, id, merged); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM activation_accounts WHERE account_id = ?", otherID)
	return err
}

func (entry site) quotaAccount() string {
	if entry.QuotaAccountID != "" {
		return entry.QuotaAccountID
	}
	if len(entry.AccountIDs) == 1 {
		return entry.AccountIDs[0]
	}
	return ""
}

func (s *siteStore) assignQuotaAccount(slug, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if owner := entry.quotaAccount(); owner != "" && owner != id {
		return errQuotaOwnerConflict
	}
	exists, err := accountExists(s.db.QueryRow, id)
	if err != nil {
		return err
	}
	if !exists {
		return errAccountMissing
	}
	entry.QuotaAccountID = id
	return s.saveLocked(entry)
}

func (s *siteStore) activationForAccount(id string) (activationSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result, err := s.activationForAccountLocked(s.db.QueryRow, id)
	if err != nil {
		return activationSummary{}, err
	}
	result.Storage, err = s.accountStorageLocked(id, result.StorageLimitBytes)
	return result, err
}

func (s *siteStore) activationForAccountLocked(row func(string, ...any) *sql.Row, id string) (activationSummary, error) {
	policy, err := readActivationPolicy(row)
	if err != nil {
		return activationSummary{}, err
	}
	settings, err := readActivationOverride(row, id)
	if err != nil {
		return activationSummary{}, err
	}
	result := activationSummary{Eligible: settings.Eligible, SiteLimit: policy.DefaultSiteLimit, StorageLimitBytes: policy.DefaultStorageLimitBytes}
	if settings.SiteLimit != nil {
		result.SiteLimit = *settings.SiteLimit
	}
	if settings.StorageLimitBytes != nil {
		result.StorageLimitBytes = settings.StorageLimitBytes
	}
	if id != "" {
		for _, entry := range s.sites {
			if entry.quotaAccount() == id {
				result.UsedSites++
			}
		}
	}
	result.RemainingSites = max(result.SiteLimit-result.UsedSites, 0)
	switch {
	case !policy.SelfServiceEnabled:
		result.Reason = "self_service_disabled"
	case !result.Eligible:
		result.Reason = "activation_not_eligible"
	case result.RemainingSites == 0:
		result.Reason = "site_quota_exceeded"
	default:
		result.CanRegister = true
	}
	return result, nil
}

func (s *siteStore) registerSelfService(slug, source string, identity loginIdentity, token storedSiteToken) (site, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	accountID := s.identities[identity]
	if current, exists := s.sites[slug]; exists && accountID != "" && current.QuotaAccountID == accountID &&
		current.ActivationID == "" && current.Source == source &&
		subtle.ConstantTimeCompare([]byte(current.TokenHash), []byte(token.hash)) == 1 {
		return copySite(current), false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return site{}, false, err
	}
	defer tx.Rollback()
	access, err := s.activationForAccountLocked(tx.QueryRow, accountID)
	if err != nil {
		return site{}, false, err
	}
	switch access.Reason {
	case "self_service_disabled":
		return site{}, false, errSelfServiceDisabled
	case "activation_not_eligible":
		return site{}, false, errAccountNotEligible
	}
	if reservedSiteSlug(slug) {
		return site{}, false, errSlugReserved
	}
	if _, exists := s.sites[slug]; exists {
		return site{}, false, errSlugTaken
	}
	if access.RemainingSites == 0 {
		return site{}, false, errSiteQuotaExceeded
	}
	if s.slugForTokenLocked(token.hash) != "" {
		return site{}, false, errTokenUsed
	}
	entry := site{
		Slug: slug, Source: source, SourceRevision: rand.Text(), Snapshots: []snapshot{},
		QuotaAccountID: accountID, AccountIDs: []string{accountID}, TokenHash: token.hash, TokenCiphertext: token.ciphertext,
	}
	if err := saveSQLiteSite(tx.Exec, entry); err != nil {
		return site{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return site{}, false, err
	}
	s.sites[slug] = copySite(entry)
	return entry, true, nil
}
