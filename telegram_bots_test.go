package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteTelegramBotsUseSeparateWebhookAndReviewState(t *testing.T) {
	const (
		origin      = "https://hosting.example"
		public      = "https://callbacks.example" + telegramWebhookPath
		admin       = "fixture-telegram-administrator-token"
		chatID      = int64(-10043210)
		reviewer    = int64(42)
		firstToken  = "1001:fixture_alpha_bot_token_123456"
		rotated     = "1001:fixture_alpha_rotated_token_456"
		secondToken = "1002:fixture_beta_bot_token_1234567"
		foreign     = "1003:fixture_foreign_bot_token_456"
		firstID     = "12345678-1234-4234-8234-123456789abc"
		secondID    = "22345678-1234-4234-8234-123456789abc"
	)
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "sites.sqlite")
	store := openTestSiteStore(t, dbFile)
	vault, err := openTelegramVault(dbFile+".telegram.key", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := store.add(slug, slug+".eth"); err != nil {
			t.Fatal(err)
		}
	}
	betaToken := "kp_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	betaHash, _ := customerTokenHash(betaToken)
	if err := store.setToken("beta", storedSiteToken{hash: betaHash}); err != nil {
		t.Fatal(err)
	}

	type remoteBot struct {
		id            int64
		username      string
		url, secret   string
		registrations int
		posts, edits  []int64
	}
	alpha := &remoteBot{id: 1001, username: "alpha_fixture_bot"}
	beta := &remoteBot{id: 1002, username: "beta_fixture_bot"}
	other := &remoteBot{id: 1003, username: "other_fixture_bot", url: "https://another.example/webhook"}
	bots := map[string]*remoteBot{firstToken: alpha, rotated: alpha, secondToken: beta, foreign: other}
	nextMessage := int64(20)
	transport := testTransport(func(r *http.Request) (*http.Response, error) {
		token, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/bot"), "/")
		bot, ok := bots[token]
		if !ok {
			return nil, fmt.Errorf("unexpected fixture bot")
		}
		result := any(true)
		switch method {
		case "getMe":
			result = map[string]any{"id": bot.id, "is_bot": true, "username": bot.username}
		case "getWebhookInfo":
			result = map[string]string{"url": bot.url}
		case "setWebhook":
			var input map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&input)
			_ = json.Unmarshal(input["url"], &bot.url)
			_ = json.Unmarshal(input["secret_token"], &bot.secret)
			bot.registrations++
		case "deleteWebhook":
			bot.url = ""
		case "getChat":
			result = telegramChat{ID: chatID, Type: "channel", Title: "测试频道"}
		case "getChatMember":
			result = map[string]string{"status": "administrator"}
		case "sendMessage", "editMessageText":
			var input telegramPost
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				return nil, err
			}
			id := input.MessageID
			if method == "sendMessage" {
				nextMessage++
				id = nextMessage
				bot.posts = append(bot.posts, id)
			} else {
				bot.edits = append(bot.edits, id)
			}
			result = telegramMessage{ID: id, Chat: telegramChat{ID: chatID}, Text: input.Text, ReplyMarkup: input.ReplyMarkup}
		case "answerCallbackQuery":
		default:
			return nil, fmt.Errorf("unexpected Bot API call: %s", method)
		}
		response := httptest.NewRecorder()
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "result": result})
		return response.Result(), nil
	})

	base, _ := url.Parse(origin)
	webhook, _ := url.Parse(public)
	newHandlerForStore := func(store *siteStore, vault *telegramVault) *hostingHandler {
		cfg := config{baseURL: base, token: admin, telegramWebhook: webhook, telegramVault: vault}
		h := newHandler(cfg, store, newTracker(store, &testNode{}, time.Minute, time.Second), nil)
		h.telegram.client.http.Transport = transport
		return h
	}
	h := newHandlerForStore(store, vault)
	request := func(method, address, bearer, secret string, input any, want int) string {
		t.Helper()
		var body []byte
		if input != nil {
			body, _ = json.Marshal(input)
		}
		r := httptest.NewRequest(method, address, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		if secret != "" {
			r.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, address, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	manage := func(slug string) string {
		return origin + "/api/v1/sites/" + slug + "/comments"
	}
	saveBot := func(slug, bearer, token string, want int) telegramSettingsView {
		t.Helper()
		body := request(http.MethodPut, manage(slug)+"/telegram/bot", bearer, "", map[string]string{"token": token}, want)
		var view telegramSettingsView
		if want == http.StatusOK && json.Unmarshal([]byte(body), &view) != nil {
			t.Fatalf("invalid Telegram settings: %s", body)
		}
		if strings.Contains(body, token) {
			t.Fatal("Telegram settings disclosed the token")
		}
		return view
	}
	request(http.MethodPost, manage("alpha")+"/telegram/pair", admin, "", nil, http.StatusConflict)
	saveBot("alpha", "", firstToken, http.StatusUnauthorized)
	saveBot("alpha", betaToken, firstToken, http.StatusNotFound)
	if len(alpha.posts) != 0 || alpha.registrations != 0 {
		t.Fatal("a different site reached the Bot API")
	}
	if view := saveBot("alpha", admin, firstToken, http.StatusOK); view.BotUsername != alpha.username || view.SharedBot {
		t.Fatalf("unexpected configured bot response: %+v", view)
	}
	saveBot("beta", betaToken, firstToken, http.StatusConflict)
	saveBot("beta", betaToken, foreign, http.StatusConflict)
	if alpha.registrations != 1 || other.registrations != 0 {
		t.Fatal("a rejected bot configuration changed another webhook")
	}
	saveBot("beta", betaToken, secondToken, http.StatusOK)
	if alpha.url != public+"/alpha/1001" || beta.url != public+"/beta/1002" || alpha.secret == "" || alpha.secret == beta.secret {
		t.Fatal("site webhook routing or secrets were not distinct")
	}
	var payload string
	if err := store.db.QueryRow("SELECT payload FROM sites WHERE slug = ?", "alpha").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, firstToken) || strings.Contains(payload, alpha.secret) {
		t.Fatal("SQLite contains plaintext Telegram credentials")
	}
	entry, _ := store.get("alpha")
	if _, err := vault.open(telegramScope{slug: "beta", botID: alpha.id}, entry.TelegramBot.Credentials); err == nil {
		t.Fatal("credentials could be moved between sites")
	}

	pair := func(slug string) string {
		t.Helper()
		var view telegramSettingsView
		body := request(http.MethodPost, manage(slug)+"/telegram/pair", admin, "", nil, http.StatusOK)
		if err := json.Unmarshal([]byte(body), &view); err != nil || view.Pairing == nil {
			t.Fatalf("invalid pairing response: %s", body)
		}
		return view.Pairing.Command
	}
	postCommand := func(bot *remoteBot, secret, command string, want int) {
		t.Helper()
		request(http.MethodPost, bot.url, "", secret, map[string]any{"channel_post": telegramMessage{
			ID: 3, Chat: telegramChat{ID: chatID, Type: "channel"}, Text: command,
		}}, want)
	}
	callback := func(bot *remoteBot, id int64, action string) {
		t.Helper()
		request(http.MethodPost, bot.url, "", bot.secret, map[string]any{"callback_query": map[string]any{
			"id": "fixture-query", "from": map[string]int64{"id": reviewer}, "data": action,
			"message": telegramMessage{ID: id, Chat: telegramChat{ID: chatID}},
		}}, http.StatusNoContent)
	}
	alphaCommand, betaCommand := pair("alpha"), pair("beta")
	postCommand(alpha, beta.secret, alphaCommand, http.StatusForbidden)
	postCommand(beta, beta.secret, alphaCommand, http.StatusNoContent)
	if len(alpha.posts)+len(beta.posts) != 0 {
		t.Fatal("another bot or its secret initiated the alpha pairing")
	}
	postCommand(alpha, alpha.secret, alphaCommand, http.StatusNoContent)
	postCommand(beta, beta.secret, betaCommand, http.StatusNoContent)
	if len(alpha.posts) != 1 || len(beta.posts) != 1 {
		t.Fatal("configured bots did not send their own confirmation posts")
	}
	callback(alpha, alpha.posts[0], telegramBindAction)
	callback(beta, beta.posts[0], telegramBindAction)
	for slug, commentID := range map[string]string{"alpha": firstID, "beta": secondID} {
		request(http.MethodPut, manage(slug)+"/settings", admin, "", map[string]bool{"enabled": true}, http.StatusOK)
		request(http.MethodPost, origin+"/api/v1/comments/"+slug+"/"+slug+".eth/article", "", "",
			map[string]string{"id": commentID, "body": "待审核留言"}, http.StatusAccepted)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestSiteStore(t, dbFile)
	vault, err = openTelegramVault(dbFile+".telegram.key", true)
	if err != nil {
		t.Fatal(err)
	}
	h = newHandlerForStore(store, vault)
	deliver := func(bot *remoteBot) {
		t.Helper()
		job, _ := store.nextTelegramJob(time.Now(), func(id int64) bool { return id == bot.id })
		if job.slug == "" {
			t.Fatal("site bot has no queued delivery after reopening the database")
		}
		h.telegram.deliver(context.Background(), job)
	}
	deliver(alpha)
	deliver(beta)
	alphaMessage, betaMessage := alpha.posts[1], beta.posts[1]
	callback(beta, alphaMessage, telegramHideAction)
	entry, _ = store.get("alpha")
	if entry.Comments[0].Status != commentPending {
		t.Fatal("another site's bot changed alpha's comment")
	}
	originalSecret := alpha.secret
	saveBot("alpha", admin, rotated, http.StatusOK)
	if alpha.secret != originalSecret {
		t.Fatal("rotating the same bot invalidated its existing webhook")
	}
	callback(alpha, alphaMessage, telegramApproveAction)
	callback(beta, betaMessage, telegramHideAction)
	deliver(alpha)
	deliver(beta)
	entry, _ = store.get("alpha")
	betaEntry, _ := store.get("beta")
	if entry.Comments[0].Status != commentApproved || betaEntry.Comments[0].Status != commentHidden ||
		alpha.edits[len(alpha.edits)-1] != alphaMessage || beta.edits[len(beta.edits)-1] != betaMessage {
		t.Fatal("review states and message edits did not stay with their respective bots")
	}
	request(http.MethodDelete, manage("alpha")+"/telegram/bot", admin, "", nil, http.StatusOK)
	entry, _ = store.get("alpha")
	if alpha.url != "" || beta.url == "" || entry.TelegramBot != nil || entry.Comments[0].Status != commentApproved {
		t.Fatal("removing one bot changed another webhook or removed its site's comment")
	}
	betaWebhook := beta.url
	request(http.MethodDelete, origin+"/api/v1/sites/beta", admin, "", nil, http.StatusNoContent)
	if _, ok := store.get("beta"); ok || beta.url != "" {
		t.Fatal("deleting a site kept its registration or owned webhook")
	}
	request(http.MethodPost, betaWebhook, "", beta.secret, map[string]any{}, http.StatusNotFound)
}
