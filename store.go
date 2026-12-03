package main

import (
	"cmp"
	"crypto/subtle"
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
	errSlugTaken   = errors.New("slug is already registered to a different source")
	errSiteMissing = errors.New("site not found")
	errGatewayUsed = errors.New("public gateway is already enabled for this ENS name")
	errTokenUsed   = errors.New("token is already assigned to another site")
	errCodeUsed    = errors.New("activation code has already been redeemed")
	errWalletBound = errors.New("this site already belongs to a wallet")
	errSocialBound = errors.New("this site already has a different account for this provider")
)

type siteStore struct {
	mu    sync.RWMutex
	file  string
	sites map[string]site
}

func openStore(file string) (*siteStore, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	store := &siteStore{file: file, sites: map[string]site{}}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &store.sites); err != nil {
		return nil, fmt.Errorf("read site state: %w", err)
	}
	if store.sites == nil {
		return nil, errors.New("site state file is not an object")
	}
	return store, nil
}

func copySite(s site) site {
	s.Snapshots = slices.Clone(s.Snapshots)
	s.Comments = slices.Clone(s.Comments)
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
	entry := site{Slug: slug, Source: source, Snapshots: []snapshot{}}
	return entry, true, s.saveLocked(entry)
}

func (s *siteStore) redeem(slug, source string, access siteAccess, activationID, tokenHash string) (site, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.sites {
		if entry.ActivationID == activationID {
			if entry.Slug == slug && entry.Source == source && access.canView(entry) &&
				subtle.ConstantTimeCompare([]byte(entry.TokenHash), []byte(tokenHash)) == 1 {
				return copySite(entry), false, nil
			}
			return site{}, false, errCodeUsed
		}
	}
	if _, exists := s.sites[slug]; exists {
		return site{}, false, errSlugTaken
	}
	if s.slugForTokenLocked(tokenHash) != "" {
		return site{}, false, errTokenUsed
	}
	entry := site{
		Slug: slug, Source: source, Wallet: access.wallet, ActivationID: activationID, TokenHash: tokenHash,
		Snapshots: []snapshot{},
	}
	if access.social.provider != "" {
		entry.SocialAccounts = map[string]string{access.social.provider: access.social.hash}
	}
	// A single state replacement creates the site and consumes its activation code.
	return entry, true, s.saveLocked(entry)
}

func (s *siteStore) saveSync(entry site) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A sync can finish after the customer has saved settings or changed credentials.
	current := s.sites[entry.Slug]
	entry.GatewayEnabled = current.GatewayEnabled
	entry.TokenHash = current.TokenHash
	entry.Wallet = current.Wallet
	entry.SocialAccounts = current.SocialAccounts
	entry.CommentsEnabled = current.CommentsEnabled
	entry.Comments = current.Comments
	entry.Telegram = current.Telegram
	return s.saveLocked(entry)
}

func (s *siteStore) bindWallet(slug, wallet string, replace bool) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	if entry.Wallet == wallet {
		return copySite(entry), nil
	}
	if entry.Wallet != "" && !replace {
		return site{}, errWalletBound
	}
	entry.Wallet = wallet
	return copySite(entry), s.saveLocked(entry)
}

func (s *siteStore) bindSocial(tokenHash string, account socialAccount) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slug := s.slugForTokenLocked(tokenHash)
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	bound := entry.SocialAccounts[account.provider]
	if bound == account.hash {
		return copySite(entry), nil
	}
	if bound != "" {
		return site{}, errSocialBound
	}
	entry = copySite(entry)
	if entry.SocialAccounts == nil {
		entry.SocialAccounts = make(map[string]string)
	}
	entry.SocialAccounts[account.provider] = account.hash
	return entry, s.saveLocked(entry)
}

func (s *siteStore) removeSocial(slug, provider string) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	entry = copySite(entry)
	if _, bound := entry.SocialAccounts[provider]; !bound {
		return entry, nil
	}
	delete(entry.SocialAccounts, provider)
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

func (s *siteStore) setGateway(slug string, enabled bool) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	if entry.GatewayEnabled == enabled {
		return copySite(entry), nil
	}
	if enabled {
		for _, other := range s.sites {
			if other.GatewayEnabled && other.Source == entry.Source {
				return site{}, errGatewayUsed
			}
		}
	}
	entry.GatewayEnabled = enabled
	return copySite(entry), s.saveLocked(entry)
}

func (s *siteStore) slugForToken(hash string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.slugForTokenLocked(hash)
}

func (s *siteStore) slugForTokenLocked(hash string) string {
	for _, entry := range s.sites {
		if subtle.ConstantTimeCompare([]byte(entry.TokenHash), []byte(hash)) == 1 {
			return entry.Slug
		}
	}
	return ""
}

func (s *siteStore) setToken(slug, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if entry.TokenHash == hash {
		return nil
	}
	if hash != "" && s.slugForTokenLocked(hash) != "" {
		return errTokenUsed
	}
	entry.TokenHash = hash
	return s.saveLocked(entry)
}

func (s *siteStore) saveLocked(entry site) error {
	next := maps.Clone(s.sites)
	next[entry.Slug] = copySite(entry)
	if err := writeStateFile(s.file, next); err != nil {
		return err
	}
	s.sites = next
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
