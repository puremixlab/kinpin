package main

import (
	"errors"
	"strconv"
	"strings"
)

type telegramVault struct {
	vault *secretVault
}

type telegramBotSecrets struct {
	token, secret string
}

func openTelegramVault(path string, hasBots bool) (*telegramVault, error) {
	vault, err := openSecretVault(path, hasBots)
	if err != nil {
		return nil, err
	}
	return &telegramVault{vault: vault}, nil
}

func (scope telegramScope) credentialsContext() []byte {
	return []byte(scope.slug + "/" + strconv.FormatInt(scope.botID, 10))
}

func (v *telegramVault) seal(scope telegramScope, secrets telegramBotSecrets) string {
	return v.vault.seal(secrets.token+"\x00"+secrets.secret, scope.credentialsContext())
}

func (v *telegramVault) open(scope telegramScope, ciphertext string) (telegramBotSecrets, error) {
	value, err := v.vault.open(ciphertext, scope.credentialsContext())
	if err != nil {
		return telegramBotSecrets{}, errors.New("could not decrypt Telegram credentials")
	}
	token, secret, ok := strings.Cut(value, "\x00")
	if !ok || !telegramBotTokenPattern.MatchString(token) || !telegramWebhookSecretPattern.MatchString(secret) {
		return telegramBotSecrets{}, errors.New("invalid Telegram credentials")
	}
	return telegramBotSecrets{token: token, secret: secret}, nil
}
