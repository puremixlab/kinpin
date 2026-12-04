package main

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

const walletProvider = "wallet"

var (
	errAccountMissing          = errors.New("account sign-in required")
	errAccountChanged          = errors.New("the current account has changed")
	errAccountMergeRequired    = errors.New("confirm merging both accounts and their site access")
	errAccountProviderConflict = errors.New("both accounts already have a different sign-in for the same provider")
	errLastLoginMethod         = errors.New("keep at least one sign-in method")
	errSiteAccountLinked       = errors.New("manage this sign-in method from account settings")
)

type loginIdentity struct {
	provider string
	subject  string
}

func (i loginIdentity) valid() bool {
	return i.provider != "" && i.subject != ""
}

type accountIdentities map[loginIdentity]string

func (a accountIdentities) methods(accountID string) map[string]string {
	methods := make(map[string]string)
	for identity, owner := range a {
		if owner == accountID {
			methods[identity.provider] = identity.subject
		}
	}
	return methods
}

func (a accountIdentities) forSite(accountIDs []string) (map[string]string, bool) {
	methods := make(map[string]string)
	representable := true
	for identity, accountID := range a {
		if !slices.Contains(accountIDs, accountID) {
			continue
		}
		previous, exists := methods[identity.provider]
		if exists && previous != identity.subject {
			representable = false
		}
		if !exists || identity.subject < previous {
			methods[identity.provider] = identity.subject
		}
	}
	return methods, representable
}

func readAccountIdentities(query func(string, ...any) (*sql.Rows, error)) (accountIdentities, error) {
	rows, err := query("SELECT provider, subject, account_id FROM account_identities")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	identities := make(accountIdentities)
	for rows.Next() {
		var identity loginIdentity
		var accountID string
		if err := rows.Scan(&identity.provider, &identity.subject, &accountID); err != nil {
			return nil, err
		}
		identities[identity] = accountID
	}
	return identities, rows.Err()
}

func insertAccountIdentity(exec func(string, ...any) (sql.Result, error), accountID string, identity loginIdentity) error {
	_, err := exec("INSERT INTO account_identities (provider, subject, account_id) VALUES (?, ?, ?)",
		identity.provider, identity.subject, accountID)
	return err
}

func migrateSiteAccounts(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		CREATE TABLE account_identities (
			provider TEXT NOT NULL,
			subject TEXT NOT NULL,
			account_id TEXT NOT NULL,
			PRIMARY KEY (provider, subject),
			UNIQUE (account_id, provider)
		) WITHOUT ROWID
	`); err != nil {
		return err
	}
	sites, err := readSQLiteSites(tx.Query)
	if err != nil {
		return err
	}
	access := make(map[loginIdentity][]string)
	for slug, entry := range sites {
		if entry.Wallet != "" {
			wallet := loginIdentity{walletProvider, entry.Wallet}
			access[wallet] = append(access[wallet], slug)
		}
		for provider, subject := range entry.SocialAccounts {
			identity := loginIdentity{provider, subject}
			if identity.valid() {
				access[identity] = append(access[identity], slug)
			}
		}
	}

	// Legacy site grants establish access but do not establish shared identity ownership.
	for identity, slugs := range access {
		accountID := rand.Text()
		if err := insertAccountIdentity(tx.Exec, accountID, identity); err != nil {
			return err
		}
		for _, slug := range slugs {
			entry := sites[slug]
			entry.AccountIDs = append(entry.AccountIDs, accountID)
			sites[slug] = entry
		}
	}
	for slug, entry := range sites {
		if entry.Wallet == "" && len(entry.SocialAccounts) == 0 {
			continue
		}
		if slug != entry.Slug {
			return fmt.Errorf("stored site key %q differs from its slug", slug)
		}
		slices.Sort(entry.AccountIDs)
		entry.Wallet = ""
		entry.SocialAccounts = nil
		if err := saveSQLiteSite(tx.Exec, entry); err != nil {
			return err
		}
	}
	return nil
}

func (s *siteStore) accountID(identity loginIdentity) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.identities[identity]
}

func (s *siteStore) accountMethods(identity loginIdentity) map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.identities.methods(s.identities[identity])
}

func (s *siteStore) ensureAccount(identity loginIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.ensureAccountLocked(identity)
	return err
}

func (s *siteStore) ensureAccountLocked(identity loginIdentity) (string, error) {
	if !identity.valid() {
		return "", errAccountMissing
	}
	if existing := s.identities[identity]; existing != "" {
		return existing, nil
	}
	accountID := rand.Text()
	if err := insertAccountIdentity(s.db.Exec, accountID, identity); err != nil {
		return "", err
	}
	s.identities[identity] = accountID
	return accountID, nil
}

func (s *siteStore) linkIdentity(current loginIdentity, accountID string, incoming loginIdentity, merge bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if accountID == "" || s.identities[current] != accountID {
		return errAccountChanged
	}
	if !incoming.valid() {
		return errAccountMissing
	}
	otherID := s.identities[incoming]
	if otherID == accountID {
		return nil
	}
	methods := s.identities.methods(accountID)
	if methods[incoming.provider] != "" {
		return errAccountProviderConflict
	}
	if otherID == "" {
		if err := insertAccountIdentity(s.db.Exec, accountID, incoming); err != nil {
			return err
		}
		s.identities[incoming] = accountID
		return nil
	}
	if !merge {
		return errAccountMergeRequired
	}
	for provider := range s.identities.methods(otherID) {
		if methods[provider] != "" {
			return errAccountProviderConflict
		}
	}
	return s.mergeAccountsLocked(accountID, otherID)
}

func (s *siteStore) mergeAccountsLocked(accountID, otherID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE account_identities SET account_id = ? WHERE account_id = ?", accountID, otherID); err != nil {
		return err
	}
	if err := mergeActivationOverrides(tx, accountID, otherID); err != nil {
		return err
	}
	if err := mergeStorageRoots(tx, accountID, otherID); err != nil {
		return err
	}
	changedSites := make([]site, 0)
	for _, entry := range s.sites {
		owner := entry.quotaAccount()
		if owner != otherID && !slices.Contains(entry.AccountIDs, otherID) {
			continue
		}
		if owner == otherID {
			owner = accountID
		}
		entry.QuotaAccountID = owner
		if slices.Contains(entry.AccountIDs, otherID) {
			entry = replaceSiteAccount(entry, otherID, accountID)
		}
		if err := saveSQLiteSite(tx.Exec, entry); err != nil {
			return err
		}
		changedSites = append(changedSites, entry)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for identity, owner := range s.identities {
		if owner == otherID {
			s.identities[identity] = accountID
		}
	}
	for _, entry := range changedSites {
		s.sites[entry.Slug] = entry
	}
	return nil
}

func replaceSiteAccount(entry site, previous, accountID string) site {
	entry.AccountIDs = slices.DeleteFunc(slices.Clone(entry.AccountIDs), func(id string) bool {
		return id == previous
	})
	if accountID != "" && !slices.Contains(entry.AccountIDs, accountID) {
		entry.AccountIDs = append(entry.AccountIDs, accountID)
	}
	slices.Sort(entry.AccountIDs)
	return entry
}

func (s *siteStore) unlinkIdentity(current loginIdentity, accountID, provider string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if accountID == "" || s.identities[current] != accountID {
		return errAccountChanged
	}
	methods := s.identities.methods(accountID)
	subject := methods[provider]
	if subject == "" {
		return nil
	}
	if len(methods) <= 1 {
		return errLastLoginMethod
	}
	if _, err := s.db.Exec("DELETE FROM account_identities WHERE account_id = ? AND provider = ?", accountID, provider); err != nil {
		return err
	}
	delete(s.identities, loginIdentity{provider, subject})
	return nil
}
