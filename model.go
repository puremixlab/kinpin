package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ipfs/go-cid"
	"github.com/multiformats/go-multibase"
	"github.com/multiformats/go-multihash"
)

var (
	labelPattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	snapshotPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

const (
	maxSlugLength     = 40
	maxSiteNameLength = 80
	snapshotIDLength  = 16
)

type snapshot struct {
	ID         string    `json:"id"`
	CID        string    `json:"cid"`
	Path       string    `json:"path"`
	VerifiedAt time.Time `json:"verifiedAt"`
	ensTarget  string
}

// Wallet and SocialAccounts carry the legacy import and export format.
type site struct {
	CommentsEnabled bool              `json:"commentsEnabled,omitempty"`
	Comments        []comment         `json:"comments,omitempty"`
	Telegram        telegramSite      `json:"telegram,omitzero"`
	TelegramBot     *telegramSiteBot  `json:"telegramBot,omitempty"`
	Slug            string            `json:"slug"`
	DisplayName     string            `json:"displayName,omitempty"`
	Source          string            `json:"source"`
	SourceRevision  string            `json:"sourceRevision,omitempty"`
	ActiveID        string            `json:"activeId,omitempty"`
	ActiveENSTarget string            `json:"activeEnsTarget,omitempty"`
	GatewayEnabled  bool              `json:"gatewayEnabled,omitempty"`
	TokenHash       string            `json:"tokenHash,omitempty"`
	TokenCiphertext string            `json:"tokenCiphertext,omitempty"`
	ActivationID    string            `json:"activationId,omitempty"`
	QuotaAccountID  string            `json:"quotaAccountId,omitempty"`
	AccountIDs      []string          `json:"accountIds,omitempty"`
	Wallet          string            `json:"wallet,omitempty"`
	SocialAccounts  map[string]string `json:"socialAccounts,omitempty"`
	LastChecked     *time.Time        `json:"lastChecked,omitempty"`
	Observed        string            `json:"observed,omitempty"`
	LastError       string            `json:"lastError,omitempty"`
	LastErrorCode   string            `json:"lastErrorCode,omitempty"`
	Snapshots       []snapshot        `json:"snapshots"`
}

func (s site) findSnapshot(id string) (snapshot, bool) {
	for _, version := range s.Snapshots {
		if version.ID == id {
			return version, true
		}
	}
	return snapshot{}, false
}

func validSlug(slug string) bool {
	return len(slug) <= maxSlugLength && labelPattern.MatchString(slug) && !strings.Contains(slug, "--")
}

// Keep Kinpin route and gateway names available when registering new sites.
func reservedSiteSlug(slug string) bool {
	switch slug {
	case "access", "activate", "activation-codes", "admin", "api", "assets", "auth", "brand",
		"claim", "comments", "console", "dns", "healthz", "ipfs", "ipns", "pin",
		"settings", "sites", "telegram", "wallet":
		return true
	default:
		return false
	}
}

func (cfg config) ensGatewayHost(source string) string {
	label, ok := strings.CutSuffix(source, ".eth")
	if cfg.ensGatewayDomain == "" || !ok || !labelPattern.MatchString(label) || label == "dns" {
		return ""
	}
	host := label + "." + cfg.ensGatewayDomain
	if host == cfg.baseURL.Hostname() || strings.HasSuffix(host, cfg.hostedSuffix()) {
		return ""
	}
	if len(label) >= 51 && strings.HasPrefix(label, "k") {
		if key, err := cid.Decode(label); err == nil && key.Type() == cid.Libp2pKey {
			return ""
		}
	}
	return host
}

func normalizeSource(value string) (string, error) {
	name := strings.TrimSpace(value)
	name = strings.TrimPrefix(strings.TrimPrefix(name, "ipns://"), "/ipns/")
	if name == "" || len(name) > 253 || strings.ContainsAny(name, "/\\?#%@:") {
		return "", errors.New("source must be an IPNS name or a .eth name")
	}
	ens := strings.ToLower(strings.TrimSuffix(name, "."))
	if strings.HasSuffix(ens, ".eth") {
		for _, label := range strings.Split(ens, ".") {
			if !labelPattern.MatchString(label) {
				return "", errors.New("use ASCII labels for the ENS name")
			}
		}
		return ens, nil
	}

	var hash multihash.Multihash
	parsed, err := cid.Decode(name)
	if err == nil && (parsed.Version() == 0 || parsed.Type() == cid.Libp2pKey) {
		hash = parsed.Hash()
	} else {
		_, raw, decodeErr := multibase.Decode("z" + name)
		if decodeErr == nil {
			hash = raw
		}
	}
	digest, err := multihash.Decode(hash)
	if err != nil || !((digest.Code == multihash.SHA2_256 && digest.Length == 32) ||
		(digest.Code == multihash.IDENTITY && digest.Length > 0 && digest.Length <= 42)) {
		return "", errors.New("invalid IPNS name")
	}
	return cid.NewCidV1(cid.Libp2pKey, hash).StringOfBase(multibase.Base36)
}

func snapshotFromPath(raw string) (snapshot, error) {
	if !strings.HasPrefix(raw, "/ipfs/") || strings.Contains(raw, "\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return snapshot{}, errors.New("source did not resolve to an IPFS path")
	}
	root, rest, _ := strings.Cut(strings.TrimPrefix(raw, "/ipfs/"), "/")
	key, err := cid.Decode(root)
	if err != nil {
		return snapshot{}, errors.New("resolved path contains an invalid CID")
	}
	for _, segment := range strings.Split(rest, "/") {
		if segment == "." || segment == ".." {
			return snapshot{}, errors.New("resolved path contains a relative segment")
		}
	}
	contentPath := path.Join("/ipfs", key.String(), rest)
	digest := sha256.Sum256([]byte(contentPath))
	return snapshot{ID: hex.EncodeToString(digest[:snapshotIDLength/2]), CID: key.String(), Path: contentPath}, nil
}
