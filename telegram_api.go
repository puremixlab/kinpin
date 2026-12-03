package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const telegramWebhookPath = "/api/v1/integrations/telegram/webhook"

var (
	telegramBotTokenPattern      = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{20,128}$`)
	telegramWebhookSecretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,256}$`)
)

type telegramConfig struct {
	token, secret string
	webhook       *url.URL
}

func readTelegramWebhookURL(base *url.URL) (*url.URL, error) {
	rawURL := os.Getenv("KINPIN_TELEGRAM_WEBHOOK_URL")
	if rawURL == "" {
		if base.Scheme != "https" {
			return nil, nil
		}
		return base.ResolveReference(&url.URL{Path: telegramWebhookPath}), nil
	}
	webhook, err := url.Parse(rawURL)
	if err != nil || webhook.Scheme != "https" || webhook.Hostname() == "" || webhook.User != nil ||
		webhook.EscapedPath() != telegramWebhookPath || webhook.RawQuery != "" || webhook.ForceQuery || webhook.Fragment != "" {
		return nil, errors.New("KINPIN_TELEGRAM_WEBHOOK_URL must be a public HTTPS URL ending in " + telegramWebhookPath)
	}
	return webhook, nil
}

func readTelegramConfig(webhook *url.URL) (*telegramConfig, error) {
	token := os.Getenv("KINPIN_TELEGRAM_BOT_TOKEN")
	secret := os.Getenv("KINPIN_TELEGRAM_WEBHOOK_SECRET")
	if token == "" && secret == "" {
		return nil, nil
	}
	if !telegramBotTokenPattern.MatchString(token) {
		return nil, errors.New("KINPIN_TELEGRAM_BOT_TOKEN must be a BotFather token")
	}
	if !telegramWebhookSecretPattern.MatchString(secret) {
		return nil, errors.New("KINPIN_TELEGRAM_WEBHOOK_SECRET must contain 16–256 ASCII letters, digits, underscores or hyphens")
	}
	if webhook == nil {
		return nil, errors.New("the shared Telegram bot requires a public HTTPS webhook")
	}
	return &telegramConfig{token: token, secret: secret, webhook: webhook}, nil
}

type telegramClient struct {
	token    string
	endpoint string
	http     *http.Client
}

func newTelegramClient(token string) telegramClient {
	return telegramClient{
		token: token, endpoint: "https://api.telegram.org",
		http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
}

type telegramAPIError struct {
	method, description string
	code, retryAfter    int
}

func (err *telegramAPIError) Error() string {
	return fmt.Sprintf("Telegram %s (%d): %s", err.method, err.code, err.description)
}

func telegramPermanent(err error) bool {
	var failure *telegramAPIError
	return errors.As(err, &failure) && failure.code >= 400 && failure.code < 500 && failure.code != http.StatusTooManyRequests
}

func (client telegramClient) call(ctx context.Context, method string, input, output any) error {
	if input == nil {
		input = struct{}{}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode Telegram %s request: %w", method, err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.endpoint+"/bot"+client.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("invalid Telegram %s request", method)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.http.Do(request)
	if err != nil {
		return fmt.Errorf("could not connect to Telegram %s", method)
	}
	defer response.Body.Close()
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("invalid Telegram %s response (HTTP %d)", method, response.StatusCode)
	}
	if !envelope.OK || response.StatusCode != http.StatusOK {
		if envelope.Code == 0 {
			envelope.Code = response.StatusCode
		}
		return &telegramAPIError{method: method, code: envelope.Code, retryAfter: envelope.Parameters.RetryAfter,
			description: strings.ReplaceAll(envelope.Description, client.token, "[redacted]")}
	}
	if output != nil && json.Unmarshal(envelope.Result, output) != nil {
		return fmt.Errorf("invalid Telegram %s result", method)
	}
	return nil
}

type telegramChat struct {
	ID              int64    `json:"id"`
	Type            string   `json:"type"`
	Title           string   `json:"title"`
	Username        string   `json:"username"`
	ActiveUsernames []string `json:"active_usernames"`
}

func (chat telegramChat) isPublic() bool {
	return chat.Username != "" || len(chat.ActiveUsernames) != 0
}

type telegramMessage struct {
	ID          int64                         `json:"message_id"`
	Chat        telegramChat                  `json:"chat"`
	Text        string                        `json:"text"`
	ReplyMarkup map[string][][]telegramButton `json:"reply_markup"`
}

type telegramCallback struct {
	ID      string           `json:"id"`
	Data    string           `json:"data"`
	Message *telegramMessage `json:"message"`
	From    struct {
		ID int64 `json:"id"`
	} `json:"from"`
}

type telegramButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type telegramPost struct {
	ChatID         int64                         `json:"chat_id"`
	MessageID      int64                         `json:"message_id,omitempty"`
	Text           string                        `json:"text"`
	ProtectContent bool                          `json:"protect_content,omitempty"`
	LinkPreview    map[string]bool               `json:"link_preview_options"`
	ReplyMarkup    map[string][][]telegramButton `json:"reply_markup"`
}

func (client telegramClient) post(ctx context.Context, chatID, messageID int64, text string, buttons ...telegramButton) (int64, error) {
	keyboard := make([][]telegramButton, 0, 1)
	if len(buttons) > 0 {
		keyboard = append(keyboard, buttons)
	}
	input := telegramPost{ChatID: chatID, MessageID: messageID, Text: text, ProtectContent: messageID == 0,
		LinkPreview: map[string]bool{"is_disabled": true}, ReplyMarkup: map[string][][]telegramButton{"inline_keyboard": keyboard}}
	method := "sendMessage"
	if messageID != 0 {
		method = "editMessageText"
	}
	var message telegramMessage
	err := client.call(ctx, method, input, &message)
	var failure *telegramAPIError
	if messageID > 0 && errors.As(err, &failure) && failure.code == 400 && strings.Contains(failure.description, "message is not modified") {
		return messageID, nil
	}
	if err != nil {
		return 0, err
	}
	if message.ID <= 0 || message.Chat.ID != chatID || (messageID > 0 && message.ID != messageID) {
		return 0, fmt.Errorf("Telegram %s returned a different message", method)
	}
	if message.Text != text || (len(buttons) == 0 && len(message.ReplyMarkup["inline_keyboard"]) != 0) {
		return 0, fmt.Errorf("Telegram %s returned unexpected message content", method)
	}
	return message.ID, nil
}
