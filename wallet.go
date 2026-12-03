package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

const (
	walletChallengeLifetime = 5 * time.Minute
	walletSessionLifetime   = 8 * time.Hour
	walletSessionPrefix     = "kw_"
	walletSessionPurpose    = "kinpin-wallet-session-v1"
)

type walletChallenge struct {
	Address       string `json:"address"`
	ChainID       uint64 `json:"chainId"`
	Nonce         string `json:"nonce"`
	IssuedAt      int64  `json:"issuedAt"`
	LinkAccountID string `json:"linkAccountId,omitempty"`
	MergeAccounts bool   `json:"mergeAccounts,omitempty"`
}

type walletSession struct {
	Address   string `json:"address"`
	ExpiresAt int64  `json:"expiresAt"`
}

type walletSessionView struct {
	Token   string `json:"token"`
	Address string `json:"address"`
}

type walletProofs struct {
	mu               sync.Mutex
	challengePurpose string
	used             map[string]time.Time
}

func newWalletProofs() *walletProofs {
	// Restarting also expires challenges whose replay protection was held in memory.
	return &walletProofs{challengePurpose: "kinpin-wallet-challenge-v1/" + rand.Text(), used: make(map[string]time.Time)}
}

func (p *walletProofs) consume(nonce string, expiresAt, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, expiry := range p.used {
		if !expiry.After(now) {
			delete(p.used, key)
		}
	}
	if _, used := p.used[nonce]; used || !expiresAt.After(now) {
		return false
	}
	p.used[nonce] = expiresAt
	return true
}

func (c walletChallenge) expiresAt() time.Time {
	return time.Unix(c.IssuedAt, 0).UTC().Add(walletChallengeLifetime)
}

func (c walletChallenge) message(origin *url.URL) string {
	statement := "Sign in to manage your hosted sites."
	if c.LinkAccountID != "" {
		statement = "Link this wallet as a sign-in method for your Kinpin account."
		if c.MergeAccounts {
			statement += " If both accounts exist, merge their sign-in methods and site access."
		}
	}
	return fmt.Sprintf("%s://%s wants you to sign in with your Ethereum account:\n%s\n\n%s\n\nURI: %s\nVersion: 1\nChain ID: %d\nNonce: %s\nIssued At: %s\nExpiration Time: %s",
		origin.Scheme, origin.Host, checksumAddress(c.Address), statement, origin.String(), c.ChainID, c.Nonce,
		time.Unix(c.IssuedAt, 0).UTC().Format(time.RFC3339), c.expiresAt().Format(time.RFC3339))
}

func (cfg config) sealWallet(purpose string, claims any) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(append(payload, cfg.signCredential(purpose, payload)...)), nil
}

func (cfg config) openWallet(purpose, value string, claims any) bool {
	if len(value) > 512 {
		return false
	}
	signed, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(signed) <= sha256.Size {
		return false
	}
	payload, signature := signed[:len(signed)-sha256.Size], signed[len(signed)-sha256.Size:]
	return hmac.Equal(signature, cfg.signCredential(purpose, payload)) && json.Unmarshal(payload, claims) == nil
}

func (cfg config) sessionWallet(token string, now time.Time) string {
	return cfg.readWalletSession(token, now).Address
}

func (cfg config) readWalletSession(token string, now time.Time) walletSession {
	encoded, hasPrefix := strings.CutPrefix(token, walletSessionPrefix)
	var claims walletSession
	if !hasPrefix || !cfg.openWallet(walletSessionPurpose, encoded, &claims) || now.Unix() >= claims.ExpiresAt {
		return walletSession{}
	}
	return claims
}

func (cfg config) walletSessionView(session walletSession) (walletSessionView, error) {
	signed, err := cfg.sealWallet(walletSessionPurpose, session)
	if err != nil {
		return walletSessionView{}, err
	}
	return walletSessionView{Token: walletSessionPrefix + signed, Address: session.Address}, nil
}

func normalizeWalletAddress(address string) (string, bool) {
	address = strings.ToLower(strings.TrimSpace(address))
	if len(address) != 42 || !strings.HasPrefix(address, "0x") {
		return "", false
	}
	if _, err := hex.DecodeString(address[2:]); err != nil {
		return "", false
	}
	return address, true
}

func checksumAddress(address string) string {
	label := []byte(address[2:])
	hash := hex.EncodeToString(keccak(label))
	for i, digit := range label {
		if digit >= 'a' && digit <= 'f' && hash[i] >= '8' {
			label[i] -= 'a' - 'A'
		}
	}
	return "0x" + string(label)
}

func keccak(data []byte) []byte {
	hash := sha3.NewLegacyKeccak256()
	_, _ = hash.Write(data)
	return hash.Sum(nil)
}

func personalMessageHash(message string) []byte {
	return keccak([]byte("\x19Ethereum Signed Message:\n" + strconv.Itoa(len(message)) + message))
}

func signatureMatches(address, message, signature string) bool {
	value, ok := strings.CutPrefix(signature, "0x")
	if !ok || len(value) != 130 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	if err != nil {
		return false
	}
	recovery := decoded[64]
	if recovery < 2 {
		recovery += 27
	}
	if recovery != 27 && recovery != 28 {
		return false
	}
	var compact [65]byte
	compact[0] = recovery
	copy(compact[1:], decoded[:64])
	pub, _, err := ecdsa.RecoverCompact(compact[:], personalMessageHash(message))
	if err != nil {
		return false
	}
	digest := keccak(pub.SerializeUncompressed()[1:])
	return address == "0x"+hex.EncodeToString(digest[12:])
}

func (s *hostingHandler) walletOriginAllowed(w http.ResponseWriter, r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.cfg.baseURL.String() {
		writeError(w, http.StatusForbidden, "wallet sign-in must use the Kinpin origin")
		return false
	}
	return true
}

func (s *hostingHandler) issueWalletChallenge(w http.ResponseWriter, r *http.Request) {
	s.writeWalletChallenge(w, r, "")
}

func (s *hostingHandler) writeWalletChallenge(w http.ResponseWriter, r *http.Request, linkAccountID string) {
	if !s.walletOriginAllowed(w, r) {
		return
	}
	var input struct {
		Address string `json:"address"`
		ChainID string `json:"chainId"`
		Merge   bool   `json:"merge,omitempty"`
	}
	if !readObject(w, r, &input) || (input.Merge && linkAccountID == "") {
		writeError(w, http.StatusBadRequest, "expected an address and chainId")
		return
	}
	address, valid := normalizeWalletAddress(input.Address)
	chainID, err := strconv.ParseUint(input.ChainID, 10, 64)
	if !valid || err != nil || chainID == 0 {
		writeError(w, http.StatusBadRequest, "expected an Ethereum address and a positive chain ID")
		return
	}
	challenge := walletChallenge{
		Address: address, ChainID: chainID, Nonce: rand.Text(), IssuedAt: time.Now().Unix(),
		LinkAccountID: linkAccountID, MergeAccounts: input.Merge,
	}
	ticket, err := s.cfg.sealWallet(s.walletProofs.challengePurpose, challenge)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not issue wallet challenge")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": challenge.message(s.cfg.baseURL), "ticket": ticket})
}

func (s *hostingHandler) verifyWalletChallenge(w http.ResponseWriter, r *http.Request) {
	challenge, ok := s.verifyWalletProof(w, r, "")
	if !ok {
		return
	}
	session := walletSession{Address: challenge.Address, ExpiresAt: time.Now().Add(walletSessionLifetime).Unix()}
	view, err := s.cfg.walletSessionView(session)
	if err != nil || s.store.ensureAccount(loginIdentity{walletProvider, session.Address}) != nil {
		writeError(w, http.StatusInternalServerError, "could not open wallet session")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *hostingHandler) verifyWalletProof(w http.ResponseWriter, r *http.Request, linkAccountID string) (walletChallenge, bool) {
	if !s.walletOriginAllowed(w, r) {
		return walletChallenge{}, false
	}
	var input struct {
		Ticket    string `json:"ticket"`
		Signature string `json:"signature"`
	}
	if !readObject(w, r, &input) {
		writeError(w, http.StatusBadRequest, "expected a ticket and signature")
		return walletChallenge{}, false
	}
	var challenge walletChallenge
	if !s.cfg.openWallet(s.walletProofs.challengePurpose, input.Ticket, &challenge) || !challenge.expiresAt().After(time.Now()) ||
		challenge.LinkAccountID != linkAccountID ||
		!signatureMatches(challenge.Address, challenge.message(s.cfg.baseURL), input.Signature) {
		writeError(w, http.StatusUnauthorized, "wallet signature or challenge is invalid")
		return walletChallenge{}, false
	}
	now := time.Now()
	if !s.walletProofs.consume(challenge.Nonce, challenge.expiresAt(), now) {
		writeError(w, http.StatusUnauthorized, "wallet challenge expired or was already used")
		return walletChallenge{}, false
	}
	return challenge, true
}

func (s *hostingHandler) bindSiteWallet(w http.ResponseWriter, r *http.Request) {
	access := accessForRequest(r)
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var input struct {
		WalletSession string `json:"walletSession"`
	}
	if !readObject(w, r, &input) {
		writeError(w, http.StatusBadRequest, "expected a walletSession")
		return
	}
	address := s.cfg.sessionWallet(input.WalletSession, time.Now())
	if address == "" {
		writeError(w, http.StatusUnauthorized, "valid wallet session required")
		return
	}
	entry, err := s.store.bindWallet(entry.Slug, address, access.admin)
	if errors.Is(err, errSiteAccountLinked) {
		writeErrorCode(w, http.StatusConflict, "account_identity_linked", err.Error())
		return
	}
	if errors.Is(err, errWalletBound) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save wallet association")
		return
	}
	writeJSON(w, http.StatusOK, s.view(entry))
}
