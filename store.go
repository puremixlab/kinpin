package main

import (
	"cmp"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

var (
	errSlugTaken          = errors.New("slug is already registered to a different source")
	errSlugReserved       = errors.New("slug is reserved by Kinpin")
	errSiteMissing        = errors.New("site not found")
	errGatewayUsed        = errors.New("public gateway is already enabled for this ENS name")
	errGatewayUnavailable = errors.New("public gateway is unavailable for this source")
	errTokenUsed          = errors.New("token is already assigned to another site")
	errCodeUsed           = errors.New("activation code has already been redeemed")
	errWalletBound        = errors.New("this site already belongs to a wallet")
	errSocialBound        = errors.New("this site already has a different account for this provider")
)

type siteStore struct {
	mu         sync.RWMutex
	db         *sql.DB
	sites      map[string]site
	identities accountIdentities
}

type storedSiteToken struct {
	hash       string
	ciphertext string
}

type siteSettingsUpdate struct {
	DisplayName    *string `json:"displayName"`
	Source         *string `json:"source"`
	GatewayEnabled *bool   `json:"gatewayEnabled"`
}

func (s *siteStore) Close() error {
	return s.db.Close()
}

func copySite(s site) site {
	s.Snapshots = slices.Clone(s.Snapshots)
	s.Comments = slices.Clone(s.Comments)
	s.AccountIDs = slices.Clone(s.AccountIDs)
	s.SocialAccounts = maps.Clone(s.SocialAccounts)
	return s
}

func (s *siteStore) get(slug string) (site, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.sites[slug]
	return copySite(entry), ok
}

func (s *siteStore) list(visible func(site) bool) []site {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]site, 0, len(s.sites))
	for _, entry := range s.sites {
		if visible == nil || visible(entry) {
			result = append(result, copySite(entry))
		}
	}
	slices.SortFunc(result, func(a, b site) int { return cmp.Compare(a.Slug, b.Slug) })
	return result
}

func (s *siteStore) add(slug, source string) (site, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, exists := s.sites[slug]; exists {
		if current.Source != source {
			return site{}, false, errSlugTaken
		}
		return copySite(current), false, nil
	}
	if reservedSiteSlug(slug) {
		return site{}, false, errSlugReserved
	}
	entry := site{Slug: slug, Source: source, SourceRevision: rand.Text(), Snapshots: []snapshot{}}
	return entry, true, s.saveLocked(entry)
}

func (s *siteStore) redeem(slug, source string, access siteAccess, activationID string, token storedSiteToken) (site, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	identity := access.loginIdentity()
	access.accountID = s.identities[identity]
	for _, entry := range s.sites {
		if entry.ActivationID == activationID {
			if entry.Slug == slug && entry.Source == source && access.canView(entry) &&
				subtle.ConstantTimeCompare([]byte(entry.TokenHash), []byte(token.hash)) == 1 {
				if entry.TokenCiphertext == "" && token.ciphertext != "" {
					entry.TokenCiphertext = token.ciphertext
					if err := s.saveLocked(entry); err != nil {
						return site{}, false, err
					}
				}
				return copySite(entry), false, nil
			}
			return site{}, false, errCodeUsed
		}
	}
	var deletedActivation bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM deleted_site_activations WHERE id = ?)", activationID).Scan(&deletedActivation); err != nil {
		return site{}, false, fmt.Errorf("check redeemed activation: %w", err)
	}
	if deletedActivation {
		return site{}, false, errCodeUsed
	}
	if _, exists := s.sites[slug]; exists {
		return site{}, false, errSlugTaken
	}
	if reservedSiteSlug(slug) {
		return site{}, false, errSlugReserved
	}
	if s.slugForTokenLocked(token.hash) != "" {
		return site{}, false, errTokenUsed
	}
	accountID, err := s.ensureAccountLocked(identity)
	if err != nil {
		return site{}, false, err
	}
	entry := site{
		Slug: slug, Source: source, AccountIDs: []string{accountID}, ActivationID: activationID, QuotaAccountID: accountID,
		TokenHash: token.hash, TokenCiphertext: token.ciphertext,
		SourceRevision: rand.Text(), Snapshots: []snapshot{},
	}
	// The new site and its activation ID are stored in one write.
	return entry, true, s.saveLocked(entry)
}

func (s *siteStore) saveSync(entry site) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.sites[entry.Slug]
	// A check belongs to the source and registration that started it.
	if !ok || current.SourceRevision != entry.SourceRevision {
		return nil
	}
	current.ActiveID = entry.ActiveID
	current.ActiveENSTarget = entry.ActiveENSTarget
	current.Snapshots = entry.Snapshots
	current.LastChecked = entry.LastChecked
	current.Observed = entry.Observed
	current.LastError = entry.LastError
	current.LastErrorCode = entry.LastErrorCode
	return s.saveLocked(current)
}

func (s *siteStore) bindWallet(slug, wallet string, replace bool) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	identity := loginIdentity{walletProvider, wallet}
	if accountID := s.identities[identity]; accountID != "" && slices.Contains(entry.AccountIDs, accountID) {
		return copySite(entry), nil
	}
	var previous string
	for _, accountID := range entry.AccountIDs {
		methods := s.identities.methods(accountID)
		if methods[walletProvider] == "" {
			continue
		}
		if !replace {
			return site{}, errWalletBound
		}
		if previous != "" || len(methods) > 1 {
			return site{}, errSiteAccountLinked
		}
		previous = accountID
	}
	accountID, err := s.ensureAccountLocked(identity)
	if err != nil {
		return site{}, err
	}
	entry = replaceSiteAccount(entry, previous, accountID)
	return copySite(entry), s.saveLocked(entry)
}

func (s *siteStore) claimSite(tokenHash string, identity loginIdentity) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slug := s.slugForTokenLocked(tokenHash)
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	if accountID := s.identities[identity]; accountID != "" && slices.Contains(entry.AccountIDs, accountID) {
		return copySite(entry), nil
	}
	methods, _ := s.identities.forSite(entry.AccountIDs)
	if methods[identity.provider] != "" {
		return site{}, errSocialBound
	}
	accountID, err := s.ensureAccountLocked(identity)
	if err != nil {
		return site{}, err
	}
	entry = replaceSiteAccount(entry, "", accountID)
	return entry, s.saveLocked(entry)
}

func (s *siteStore) removeSocial(slug, provider string) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	var previous string
	for _, accountID := range entry.AccountIDs {
		methods := s.identities.methods(accountID)
		if methods[provider] == "" || provider == walletProvider {
			continue
		}
		if previous != "" || len(methods) > 1 {
			return site{}, errSiteAccountLinked
		}
		previous = accountID
	}
	if previous == "" {
		return copySite(entry), nil
	}
	entry = replaceSiteAccount(entry, previous, "")
	return entry, s.saveLocked(entry)
}

func (s *siteStore) gatewaySite(source string) (site, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.sites {
		if entry.GatewayEnabled && entry.Source == source {
			return copySite(entry), true
		}
	}
	return site{}, false
}

func (s *siteStore) updateSettings(slug string, changes siteSettingsUpdate, ensGatewayHost func(string) string) (site, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, false, errSiteMissing
	}
	name, source, enabled := entry.DisplayName, entry.Source, entry.GatewayEnabled
	if changes.DisplayName != nil {
		name = *changes.DisplayName
	}
	if changes.Source != nil {
		source = *changes.Source
	}
	if changes.GatewayEnabled != nil {
		enabled = *changes.GatewayEnabled
	}
	sourceChanged := source != entry.Source
	if enabled && (sourceChanged || changes.GatewayEnabled != nil) && ensGatewayHost(source) == "" {
		if changes.GatewayEnabled != nil {
			return site{}, false, errGatewayUnavailable
		}
		enabled = false
	}
	if enabled && (sourceChanged || !entry.GatewayEnabled) {
		for _, other := range s.sites {
			if other.Slug != slug && other.GatewayEnabled && other.Source == source {
				return site{}, false, errGatewayUsed
			}
		}
	}
	if !sourceChanged && name == entry.DisplayName && enabled == entry.GatewayEnabled {
		return copySite(entry), false, nil
	}
	if sourceChanged {
		entry.Source = source
		entry.SourceRevision = rand.Text()
		entry.ActiveENSTarget = ""
		entry.LastChecked = nil
		entry.Observed = ""
		entry.LastError = ""
		entry.LastErrorCode = ""
	}
	entry.DisplayName = name
	entry.GatewayEnabled = enabled
	return copySite(entry), sourceChanged, s.saveLocked(entry)
}

func (s *siteStore) deleteSite(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if entry.ActivationID != "" {
		if _, err := tx.Exec("INSERT INTO deleted_site_activations (id) VALUES (?) ON CONFLICT (id) DO NOTHING", entry.ActivationID); err != nil {
			return err
		}
	}
	if owner := entry.quotaAccount(); owner != "" {
		for _, snap := range entry.Snapshots {
			if err := upsertStorageRoot(tx.Exec, owner, storageRootKey(snap.CID), storageUnmeasured); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("DELETE FROM sites WHERE slug = ?", slug); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	delete(s.sites, slug)
	return nil
}

func (s *siteStore) siteForToken(hash string) (slug string, needsCiphertext bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	slug = s.slugForTokenLocked(hash)
	return slug, slug != "" && s.sites[slug].TokenCiphertext == ""
}

func (s *siteStore) slugForTokenLocked(hash string) string {
	for _, entry := range s.sites {
		if subtle.ConstantTimeCompare([]byte(entry.TokenHash), []byte(hash)) == 1 {
			return entry.Slug
		}
	}
	return ""
}

func (s *siteStore) setToken(slug string, token storedSiteToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if entry.TokenHash != token.hash && token.hash != "" && s.slugForTokenLocked(token.hash) != "" {
		return errTokenUsed
	}
	if entry.TokenHash == token.hash && (entry.TokenCiphertext != "" || token.ciphertext == "") {
		return nil
	}
	entry.TokenHash = token.hash
	entry.TokenCiphertext = token.ciphertext
	return s.saveLocked(entry)
}

func (s *siteStore) saveLegacyToken(slug string, token storedSiteToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	// Authentication may race with a token change on the same site.
	if !ok || entry.TokenHash != token.hash || entry.TokenCiphertext != "" {
		return nil
	}
	entry.TokenCiphertext = token.ciphertext
	return s.saveLocked(entry)
}

func (s *siteStore) hasSavedSiteTokens() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.sites {
		if entry.TokenCiphertext != "" {
			return true
		}
	}
	return false
}

func (s *siteStore) saveLocked(entry site) error {
	if entry.QuotaAccountID == "" {
		entry.QuotaAccountID = s.sites[entry.Slug].quotaAccount()
		if entry.QuotaAccountID == "" {
			entry.QuotaAccountID = entry.quotaAccount()
		}
	}
	if err := saveSQLiteSite(s.db.Exec, entry); err != nil {
		return err
	}
	s.sites[entry.Slug] = copySite(entry)
	return nil
}

func saveSQLiteSite(exec func(string, ...any) (sql.Result, error), entry site) error {
	payload, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode site %q: %w", entry.Slug, err)
	}
	// The entire site is one row so comments and their delivery tasks commit together.
	_, err = exec(`
		INSERT INTO sites (slug, payload) VALUES (?, ?)
		ON CONFLICT (slug) DO UPDATE SET payload = excluded.payload
	`, entry.Slug, string(payload))
	if err != nil {
		return fmt.Errorf("save site %q in SQLite: %w", entry.Slug, err)
	}
	return nil
}

func writeStateFile(filename string, value any) error {
	file, err := os.CreateTemp(filepath.Dir(filename), ".kinpin-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err = encoder.Encode(value); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}
