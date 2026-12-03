package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
)

type secretVault struct {
	aead cipher.AEAD
}

func openSecretVault(path string, hasSecrets bool) (*secretVault, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !hasSecrets {
		key, err = createSecretKey(path)
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("invalid encryption key size")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &secretVault{aead: aead}, nil
}

func createSecretKey(path string) ([]byte, error) {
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

func (v *secretVault) seal(value string, context []byte) string {
	return base64.RawURLEncoding.EncodeToString(v.aead.Seal(nil, nil, []byte(value), context))
}

func (v *secretVault) open(ciphertext string, context []byte) (string, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}
	value, err := v.aead.Open(nil, nil, sealed, context)
	return string(value), err
}
