package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	activationPrefix      = "ka_"
	activationPayloadSize = 32
	activationLifetime    = 7 * 24 * time.Hour
)

type activationCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (cfg config) signCredential(purpose string, payload []byte) []byte {
	mac := hmac.New(sha256.New, []byte(cfg.token))
	_, _ = mac.Write([]byte(purpose + "\x00" + cfg.baseURL.String() + "\x00"))
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func (cfg config) issueActivation(now time.Time) (activationCode, error) {
	expiresAt := now.UTC().Add(activationLifetime).Truncate(time.Second)
	payload := make([]byte, activationPayloadSize, activationPayloadSize+sha256.Size)
	binary.BigEndian.PutUint64(payload[:8], uint64(expiresAt.Unix()))
	if _, err := rand.Read(payload[8:]); err != nil {
		return activationCode{}, err
	}
	signed := append(payload, cfg.signCredential("kinpin-activation-v1", payload)...)
	return activationCode{
		Code: activationPrefix + base64.RawURLEncoding.EncodeToString(signed), ExpiresAt: expiresAt,
	}, nil
}

func (cfg config) activationID(value string, now time.Time) string {
	encoded, prefixed := strings.CutPrefix(value, activationPrefix)
	if !prefixed || len(encoded) != base64.RawURLEncoding.EncodedLen(activationPayloadSize+sha256.Size) {
		return ""
	}
	signed, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(signed) != activationPayloadSize+sha256.Size {
		return ""
	}
	payload, signature := signed[:activationPayloadSize], signed[activationPayloadSize:]
	if !hmac.Equal(signature, cfg.signCredential("kinpin-activation-v1", payload)) || now.Unix() >= int64(binary.BigEndian.Uint64(payload[:8])) {
		return ""
	}
	return hex.EncodeToString(payload[8:])
}

func (s *hostingHandler) createActivation(w http.ResponseWriter, r *http.Request) {
	if !accessForRequest(r).admin {
		writeError(w, http.StatusForbidden, "administrator access required")
		return
	}
	issued, err := s.issueActivationCode()
	if errors.Is(err, errLegacyCodeIssuanceDisabled) {
		writeErrorCode(w, http.StatusGone, "activation_code_issuance_disabled", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not issue activation code")
		return
	}
	writeJSON(w, http.StatusCreated, issued)
}
