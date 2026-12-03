package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"strconv"
	"strings"
)

type telegramVault struct {
	aead cipher.AEAD
}

type telegramBotSecrets struct {
	token, secret string
}

func openTelegramVault(path string, hasBots bool) (*telegramVault, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if hasBots {
			return nil, errors.New("Telegram encryption key is missing for configured site bots")
		}
		key, err = createTelegramKey(path)
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid Telegram encryption key size")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &telegramVault{aead: aead}, nil
}

func createTelegramKey(path string) ([]byte, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if _, err = file.Write(key[:]); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return key[:], nil
}

func (scope telegramScope) credentialsContext() []byte {
	return []byte(scope.slug + "/" + strconv.FormatInt(scope.botID, 10))
}

func (v *telegramVault) seal(scope telegramScope, secrets telegramBotSecrets) string {
	sealed := v.aead.Seal(nil, nil, []byte(secrets.token+"\x00"+secrets.secret), scope.credentialsContext())
	return base64.RawURLEncoding.EncodeToString(sealed)
}

func (v *telegramVault) open(scope telegramScope, ciphertext string) (telegramBotSecrets, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(ciphertext)
	if err != nil {
		return telegramBotSecrets{}, errors.New("invalid encrypted Telegram credentials")
	}
	value, err := v.aead.Open(nil, nil, sealed, scope.credentialsContext())
	if err != nil {
		return telegramBotSecrets{}, errors.New("could not decrypt Telegram credentials")
	}
	token, secret, ok := strings.Cut(string(value), "\x00")
	if !ok || !telegramBotTokenPattern.MatchString(token) || !telegramWebhookSecretPattern.MatchString(secret) {
		return telegramBotSecrets{}, errors.New("invalid Telegram credentials")
	}
	return telegramBotSecrets{token: token, secret: secret}, nil
}
