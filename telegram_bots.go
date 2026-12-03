package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	errTelegramBotMissing   = errors.New("Telegram bot is not configured")
	errTelegramBotSetup     = errors.New("site Telegram bot setup is unavailable")
	errTelegramBotToken     = errors.New("invalid Telegram bot token")
	errTelegramOtherWebhook = errors.New("Telegram bot already has another webhook")
	errTelegramConnection   = errors.New("could not configure the bot with Telegram")
)

type telegramBot struct {
	scope   telegramScope
	client  telegramClient
	webhook *url.URL
	secret  string
}

func (t *telegramReview) canConfigureBot() bool {
	return t.webhook != nil && t.vault != nil
}

func (t *telegramReview) sharedBot() telegramBot {
	return telegramBot{client: t.client, webhook: t.cfg.webhook, secret: t.cfg.secret}
}

func (t *telegramReview) botForSite(entry site) (telegramBot, error) {
	saved := entry.TelegramBot
	if saved == nil {
		if t.cfg == nil {
			return telegramBot{}, errTelegramBotMissing
		}
		return t.sharedBot(), nil
	}
	if !t.canConfigureBot() {
		return telegramBot{}, errTelegramBotSetup
	}
	scope := telegramScope{slug: entry.Slug, botID: saved.ID}
	secrets, err := t.vault.open(scope, saved.Credentials)
	if err != nil {
		return telegramBot{}, err
	}
	return t.siteBot(scope, secrets), nil
}

func (t *telegramReview) siteBot(scope telegramScope, secrets telegramBotSecrets) telegramBot {
	webhook := *t.webhook
	webhook.Path += "/" + scope.slug + "/" + strconv.FormatInt(scope.botID, 10)
	client := t.client
	client.token = secrets.token
	return telegramBot{scope: scope, client: client, webhook: &webhook, secret: secrets.secret}
}

func (bot telegramBot) webhookInfo(ctx context.Context) (string, error) {
	var info struct {
		URL string `json:"url"`
	}
	err := bot.client.call(ctx, "getWebhookInfo", nil, &info)
	return info.URL, err
}

func (bot telegramBot) register(ctx context.Context) (bool, error) {
	currentURL, err := bot.webhookInfo(ctx)
	if err != nil {
		return false, err
	}
	if currentURL != "" && currentURL != bot.webhook.String() {
		return false, errTelegramOtherWebhook
	}
	input := map[string]any{"url": bot.webhook.String(), "secret_token": bot.secret,
		"allowed_updates": []string{"channel_post", "callback_query"}}
	var registered bool
	if err := bot.client.call(ctx, "setWebhook", input, &registered); err != nil {
		return false, err
	}
	if !registered {
		return false, errors.New("Telegram did not register the webhook")
	}
	return currentURL == "", nil
}

func (bot telegramBot) unregister(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	currentURL, err := bot.webhookInfo(ctx)
	if err == nil && currentURL == bot.webhook.String() {
		var removed bool
		err = bot.client.call(ctx, "deleteWebhook", nil, &removed)
		if err == nil && !removed {
			err = errors.New("Telegram did not remove the webhook")
		}
	}
	if err != nil {
		log.Printf("clean up Telegram webhook for %s: %v", bot.scope.slug, err)
	}
}

func (t *telegramReview) configureSiteBot(ctx context.Context, slug, token string) error {
	if !t.canConfigureBot() {
		return errTelegramBotSetup
	}
	token = strings.TrimSpace(token)
	if !telegramBotTokenPattern.MatchString(token) {
		return errTelegramBotToken
	}
	client := t.client
	client.token = token
	var account struct {
		ID       int64  `json:"id"`
		IsBot    bool   `json:"is_bot"`
		Username string `json:"username"`
	}
	if err := client.call(ctx, "getMe", nil, &account); err != nil {
		if telegramPermanent(err) {
			return errTelegramBotToken
		}
		return fmt.Errorf("%w: %v", errTelegramConnection, err)
	}
	if !account.IsBot || account.ID <= 0 || account.Username == "" {
		return errTelegramBotToken
	}
	t.botMu.Lock()
	defer t.botMu.Unlock()
	entry, ok := t.store.get(slug)
	if !ok {
		return errSiteMissing
	}
	if t.cfg != nil {
		legacyID, _, _ := strings.Cut(t.cfg.token, ":")
		if legacyID == strconv.FormatInt(account.ID, 10) {
			return errTelegramBotUsed
		}
	}
	if t.store.telegramBotUsed(slug, account.ID) {
		return errTelegramBotUsed
	}
	previous, previousErr := t.botForSite(entry)
	scope := telegramScope{slug: slug, botID: account.ID}
	secrets := telegramBotSecrets{token: token}
	if previousErr == nil && previous.scope == scope {
		secrets.secret = previous.secret
	} else {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return err
		}
		secrets.secret = base64.RawURLEncoding.EncodeToString(secret[:])
	}
	bot := t.siteBot(scope, secrets)
	created, err := bot.register(ctx)
	if errors.Is(err, errTelegramOtherWebhook) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %v", errTelegramConnection, err)
	}
	record := telegramSiteBot{ID: account.ID, Username: account.Username, Credentials: t.vault.seal(scope, secrets)}
	if err := t.store.setSiteTelegramBot(slug, &record); err != nil {
		if created && entry.telegramBotID() != account.ID {
			bot.unregister(ctx)
		}
		return err
	}
	if previousErr == nil && previous.scope.botID != 0 && previous.scope != scope {
		previous.unregister(ctx)
	}
	return nil
}

func (t *telegramReview) removeSiteBot(ctx context.Context, slug string) error {
	t.botMu.Lock()
	defer t.botMu.Unlock()
	entry, ok := t.store.get(slug)
	if !ok {
		return errSiteMissing
	}
	if entry.TelegramBot == nil {
		return nil
	}
	bot, err := t.botForSite(entry)
	if err := t.store.setSiteTelegramBot(slug, nil); err != nil {
		return err
	}
	if err == nil {
		bot.unregister(ctx)
	} else {
		log.Printf("could not look up a removed Telegram webhook for %s: %v", slug, err)
	}
	return nil
}
