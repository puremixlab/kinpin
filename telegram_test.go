package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTelegramReviewThroughCommentRoutes(t *testing.T) {
	const (
		origin    = "https://hosting.example"
		hook      = "https://webhook.example" + telegramWebhookPath
		admin     = "fixture-admin-token-abcdefghijklmnopqrstuvwxyz"
		secret    = "fixture-webhook-secret"
		manager   = origin + "/api/v1/sites/example/comments"
		submit    = origin + "/api/v1/comments/example/example.eth/article"
		approveID = "12345678-1234-4234-8234-123456789abc"
		hideID    = "22345678-1234-4234-8234-123456789abc"
		publicID  = "32345678-1234-4234-8234-123456789abc"
		chatID    = int64(-10012345)
		reviewer  = int64(42)
	)
	file := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, file)
	stale, _, err := store.add("example", "example.eth")
	if err != nil {
		t.Fatal(err)
	}
	var posts, edits []telegramPost
	var answers []string
	var publicChannel, rateLimit bool
	var webhookRegistration map[string]any
	bot := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := any(true)
		method := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		switch method {
		case "getWebhookInfo":
			result = map[string]string{"url": ""}
		case "setWebhook":
			if err := json.NewDecoder(r.Body).Decode(&webhookRegistration); err != nil {
				t.Error(err)
			}
		case "getChat":
			chat := telegramChat{ID: chatID, Type: "channel", Title: "审核频道"}
			if publicChannel {
				chat.ActiveUsernames = []string{"public_channel"}
			}
			result = chat
		case "getChatMember":
			var input map[string]int64
			_ = json.NewDecoder(r.Body).Decode(&input)
			status := "member"
			if input["user_id"] == reviewer {
				status = "administrator"
			}
			result = map[string]string{"status": status}
		case "sendMessage", "editMessageText":
			var input telegramPost
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input.ChatID != chatID || !input.LinkPreview["is_disabled"] {
				t.Errorf("unexpected message routing: %+v", input)
			}
			id := input.MessageID
			if method == "sendMessage" {
				if rateLimit {
					rateLimit = false
					writeJSON(w, http.StatusTooManyRequests, map[string]any{
						"ok": false, "error_code": 429, "parameters": map[string]int{"retry_after": 7},
					})
					return
				}
				posts = append(posts, input)
				id = int64(len(posts))
			} else {
				edits = append(edits, input)
			}
			result = telegramMessage{ID: id, Chat: telegramChat{ID: chatID}, Text: input.Text, ReplyMarkup: input.ReplyMarkup}
		case "answerCallbackQuery":
			var input struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			answers = append(answers, input.Text)
		default:
			t.Errorf("unexpected Bot API call: %s", method)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
	})

	base, _ := url.Parse(origin)
	webhookURL, _ := url.Parse(hook)
	cfg := config{baseURL: base, token: admin, telegram: &telegramConfig{webhook: webhookURL, secret: secret, token: "fixture"}}
	h := newHandler(cfg, store, newTracker(store, &testNode{}, time.Minute, time.Second), http.DefaultTransport)
	h.telegram.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		bot.ServeHTTP(recorder, r)
		return recorder.Result(), nil
	})
	ctx := context.Background()
	if err := h.telegram.registerWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	if webhookRegistration["url"] != hook || webhookRegistration["secret_token"] != secret {
		t.Fatalf("unexpected webhook registration: %+v", webhookRegistration)
	}

	request := func(method, address, auth string, input any, want int) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if input != nil {
			body, _ = json.Marshal(input)
		}
		r := httptest.NewRequest(method, address, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Telegram-Bot-Api-Secret-Token", auth)
		if auth != "" && auth != secret {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, address, w.Code, want, w.Body)
		}
		return w
	}
	readSettings := func(w *httptest.ResponseRecorder) telegramSettingsView {
		t.Helper()
		var view telegramSettingsView
		if err := json.NewDecoder(w.Body).Decode(&view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	callback := func(id int64, actor int64, action, auth string, want int) {
		t.Helper()
		request(http.MethodPost, hook, auth, map[string]any{"callback_query": map[string]any{
			"id": "query", "from": map[string]int64{"id": actor}, "data": action,
			"message": telegramMessage{ID: id, Chat: telegramChat{ID: chatID}},
		}}, want)
	}
	request(http.MethodPut, manager+"/settings", admin, map[string]bool{"enabled": true}, http.StatusOK)
	request(http.MethodPost, manager+"/telegram/pair", "", nil, http.StatusUnauthorized)
	pair := readSettings(request(http.MethodPost, manager+"/telegram/pair", admin, nil, http.StatusOK)).Pairing
	if pair == nil || !strings.HasPrefix(pair.Command, telegramBindCommand+" ") {
		t.Fatalf("no pairing command: %+v", pair)
	}
	update := map[string]any{"channel_post": telegramMessage{ID: 20, Chat: telegramChat{ID: chatID, Type: "channel"}, Text: pair.Command}}
	request(http.MethodPost, hook, "", update, http.StatusForbidden)
	publicChannel = true
	request(http.MethodPost, hook, secret, update, http.StatusNoContent)
	if view := readSettings(request(http.MethodGet, manager+"/telegram", admin, nil, http.StatusOK)); len(posts) != 0 || view.Pairing.Error == "" {
		t.Fatalf("a public channel could begin pairing: %+v", view)
	}
	publicChannel = false
	request(http.MethodPost, hook, secret, update, http.StatusNoContent)
	request(http.MethodPost, hook, secret, update, http.StatusNoContent)
	if len(posts) != 1 || posts[0].ReplyMarkup["inline_keyboard"][0][0].Data != telegramBindAction {
		t.Fatalf("unexpected confirmation posts: %+v", posts)
	}
	callback(1, 43, telegramBindAction, secret, http.StatusNoContent)
	if view := readSettings(request(http.MethodGet, manager+"/telegram", admin, nil, http.StatusOK)); view.Channel != nil {
		t.Fatal("a non-administrator confirmed pairing")
	}
	callback(1, reviewer, telegramBindAction, secret, http.StatusNoContent)
	view := readSettings(request(http.MethodGet, manager+"/telegram", admin, nil, http.StatusOK))
	if view.Channel == nil || view.Pairing != nil || len(view.Channel.ReviewerIDs) != 1 || view.Channel.ReviewerIDs[0] != "42" {
		t.Fatalf("binding or reviewer list is incorrect: %+v", view)
	}
	select {
	case <-h.telegram.wake:
	default:
	}
	post := func(id string) {
		t.Helper()
		request(http.MethodPost, submit, "", map[string]string{"id": id, "body": "留言"}, http.StatusAccepted)
	}
	post(approveID)
	select {
	case <-h.telegram.wake:
	default:
		t.Fatal("new comment did not wake delivery")
	}
	post(approveID)
	select {
	case <-h.telegram.wake:
		t.Fatal("replayed comment woke delivery")
	default:
	}
	if err := store.saveSync(stale); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestSiteStore(t, file)
	h.store, h.telegram.store = store, store
	job, _ := store.nextTelegramJob(time.Now(), nil)
	if job.comment.ID != approveID {
		t.Fatalf("queued comment did not survive snapshot write and reopen: %+v", job)
	}
	rateLimit = true
	h.telegram.deliver(ctx, job)
	if next, retryAt := store.nextTelegramJob(time.Now(), nil); next.slug != "" || time.Until(retryAt) < 6*time.Second {
		t.Fatalf("Telegram retry-after was not honored: %+v %s", next, retryAt)
	}
	job, _ = store.nextTelegramJob(time.Now().Add(12*time.Second), nil)
	h.telegram.deliver(ctx, job)
	if len(posts) != 2 || !posts[1].ProtectContent || len(posts[1].ReplyMarkup["inline_keyboard"][0]) != 2 {
		t.Fatalf("pending comment post is incorrect: %+v", posts)
	}
	callback(2, 43, telegramApproveAction, secret, http.StatusNoContent)
	request(http.MethodGet, manager+"?status=pending", admin, nil, http.StatusOK)
	if last := answers[len(answers)-1]; !strings.Contains(last, "权限") {
		t.Fatalf("unauthorized reviewer was not denied: %q", last)
	}
	callback(2, reviewer, telegramApproveAction, secret, http.StatusNoContent)
	callback(2, reviewer, telegramHideAction, secret, http.StatusNoContent)
	public := request(http.MethodGet, submit, "", nil, http.StatusOK)
	if !strings.Contains(public.Body.String(), approveID) || strings.Contains(public.Body.String(), "telegram") {
		t.Fatalf("public comments show incorrect data: %s", public.Body)
	}
	request(http.MethodPut, manager+"/"+approveID, admin, map[string]string{
		"status": commentHidden, "expectedStatus": commentPending,
	}, http.StatusConflict)
	job, _ = store.nextTelegramJob(time.Now(), nil)
	if job.comment.Status != commentApproved {
		t.Fatal("an old button changed the existing review")
	}
	h.telegram.deliver(ctx, job)

	post(hideID)
	job, _ = store.nextTelegramJob(time.Now(), nil)
	h.telegram.deliver(ctx, job)
	callback(3, reviewer, telegramHideAction, secret, http.StatusNoContent)
	job, _ = store.nextTelegramJob(time.Now(), nil)
	h.telegram.deliver(ctx, job)
	if len(edits) != 3 || edits[1].MessageID != 2 || !strings.Contains(edits[1].Text, "已通过") ||
		edits[2].MessageID != 3 || !strings.Contains(edits[2].Text, "已隐藏") || len(edits[2].ReplyMarkup["inline_keyboard"]) != 0 {
		t.Fatalf("review did not update the original messages and remove their buttons: %+v", edits)
	}
	if public := request(http.MethodGet, submit, "", nil, http.StatusOK); strings.Contains(public.Body.String(), hideID) {
		t.Fatalf("hidden comment was published: %s", public.Body)
	}
	request(http.MethodPut, manager+"/"+hideID, admin, map[string]string{
		"status": commentApproved, "expectedStatus": commentHidden,
	}, http.StatusOK)
	job, _ = store.nextTelegramJob(time.Now(), nil)
	h.telegram.deliver(ctx, job)
	if last := edits[len(edits)-1]; last.MessageID != 3 || !strings.Contains(last.Text, "已通过") {
		t.Fatalf("web review did not sync to Telegram: %+v", last)
	}
	request(http.MethodDelete, manager+"/telegram", admin, nil, http.StatusOK)
	callback(2, reviewer, telegramHideAction, secret, http.StatusNoContent)
	if last := answers[len(answers)-1]; !strings.Contains(last, "失效") {
		t.Fatalf("old binding still recognizes the original post: %q", last)
	}
	publicChannel = true
	pair = readSettings(request(http.MethodPost, manager+"/telegram/pair", admin,
		map[string]string{"publicChannel": "@public_channel"}, http.StatusOK)).Pairing
	if pair == nil || pair.PublicChannel != "@public_channel" {
		t.Fatalf("public channel was not selected: %+v", pair)
	}
	confirmationCount := len(posts)
	copiedCode := map[string]any{"channel_post": telegramMessage{ID: 21, Chat: telegramChat{ID: chatID - 1, Type: "channel"}, Text: pair.Command}}
	request(http.MethodPost, hook, secret, copiedCode, http.StatusNoContent)
	view = readSettings(request(http.MethodGet, manager+"/telegram", admin, nil, http.StatusOK))
	if len(posts) != confirmationCount || view.Pairing.Confirm || view.Pairing.Error != "" {
		t.Fatalf("a different channel affected the public pairing: %+v", view)
	}
	designated := map[string]any{"channel_post": telegramMessage{ID: 22, Chat: telegramChat{ID: chatID, Type: "channel"}, Text: pair.Command}}
	request(http.MethodPost, hook, secret, designated, http.StatusNoContent)
	callback(int64(confirmationCount+1), reviewer, telegramBindAction, secret, http.StatusNoContent)
	post(publicID)
	job, _ = store.nextTelegramJob(time.Now(), nil)
	h.telegram.deliver(ctx, job)
	if job.comment.ID != publicID || !job.allowPublic || len(posts) != confirmationCount+2 {
		t.Fatalf("comment was not delivered to the designated public channel: %+v", job)
	}
}

func TestTelegramConcurrentReviewKeepsFirstDecision(t *testing.T) {
	store := openTestSiteStore(t, filepath.Join(t.TempDir(), "sites.sqlite"))
	entry := site{Slug: "example", Comments: []comment{{ID: "comment", Status: commentPending}}, Telegram: telegramSite{
		Binding:    &telegramBinding{ID: "binding", ChatID: -100, ReviewerIDs: []int64{10, 11}},
		Deliveries: map[string]telegramDelivery{"comment": {MessageID: 3, Rendered: commentPending}},
	}}
	if err := store.saveLocked(entry); err != nil {
		t.Fatal(err)
	}
	type result struct {
		status string
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for i, status := range []string{commentApproved, commentHidden} {
		go func() {
			<-start
			current, err := store.reviewTelegramComment(telegramScope{}, -100, 3, int64(10+i), status)
			results <- result{current, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, errCommentChanged) || first.status != second.status {
		t.Fatalf("concurrent reviews did not keep one decision: %+v, %+v", first, second)
	}
	saved, _ := store.get(entry.Slug)
	if saved.Comments[0].Status != first.status {
		t.Fatalf("stored review does not match winning decision: %+v", saved.Comments)
	}
}
