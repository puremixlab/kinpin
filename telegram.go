package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	telegramBindAction    = "kinpin:bind"
	telegramApproveAction = "kinpin:approve"
	telegramHideAction    = "kinpin:hide"
	telegramBindCommand   = "/kinpin_bind"
)

var errTelegramPrivateChannel = errors.New("Telegram channel must be private")

type telegramReview struct {
	cfg    *telegramConfig
	client telegramClient
	store  *siteStore
	wake   chan struct{}
	pairMu sync.Mutex
}

func newTelegramReview(cfg *telegramConfig, store *siteStore) *telegramReview {
	if cfg == nil {
		return nil
	}
	return &telegramReview{cfg: cfg, client: newTelegramClient(cfg.token), store: store, wake: make(chan struct{}, 1)}
}

func (t *telegramReview) wakeDelivery() {
	if t == nil {
		return
	}
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *telegramReview) registerWebhook(ctx context.Context) error {
	var info struct {
		URL string `json:"url"`
	}
	if err := t.client.call(ctx, "getWebhookInfo", nil, &info); err != nil {
		return err
	}
	if info.URL != "" && info.URL != t.cfg.webhook.String() {
		return errors.New("this bot already has a different webhook")
	}
	input := map[string]any{"url": t.cfg.webhook.String(), "secret_token": t.cfg.secret,
		"allowed_updates": []string{"channel_post", "callback_query"}}
	return t.client.call(ctx, "setWebhook", input, nil)
}

func (t *telegramReview) run(ctx context.Context) {
	for {
		err := t.registerWebhook(ctx)
		if err == nil {
			log.Print("Telegram review webhook registered")
			break
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("Telegram webhook registration: %v", err)
		if !waitTelegram(ctx, 15*time.Second) {
			return
		}
	}
	for ctx.Err() == nil {
		job, next := t.store.nextTelegramJob(time.Now())
		if job.slug != "" {
			t.deliver(ctx, job)
			continue
		}
		var timer *time.Timer
		var alarm <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			alarm = timer.C
		}
		select {
		case <-t.wake:
		case <-alarm:
		case <-ctx.Done():
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func waitTelegram(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (t *telegramReview) moderationChannel(ctx context.Context, id int64, allowPublic bool) (telegramChat, error) {
	var chat telegramChat
	if err := t.client.call(ctx, "getChat", map[string]int64{"chat_id": id}, &chat); err != nil {
		return chat, err
	}
	if chat.ID != id || chat.Type != "channel" || (!allowPublic && chat.isPublic()) {
		return chat, errTelegramPrivateChannel
	}
	return chat, nil
}

func telegramStatus(status string) string {
	switch status {
	case commentApproved:
		return "已通过"
	case commentHidden:
		return "已隐藏"
	default:
		return "待审核"
	}
}

func (t *telegramReview) deliver(ctx context.Context, job telegramJob) {
	delivery := job.delivery
	if !job.discard {
		if delivery.MessageID == 0 {
			if _, err := t.moderationChannel(ctx, job.chatID, job.allowPublic); err != nil {
				t.recordDelivery(ctx, job, delivery, err)
				return
			}
			if !t.store.telegramSendCurrent(job) {
				return
			}
		}
		comment := job.comment
		name := comment.Name
		if name == "" {
			name = "读者"
		}
		text := fmt.Sprintf("Kinpin 文章留言 · %s\n站点 %s\n文章 %s\n昵称 %s\n\n%s",
			telegramStatus(comment.Status), job.slug, comment.ArticleID, name, comment.Body)
		var buttons []telegramButton
		if comment.Status == commentPending {
			buttons = []telegramButton{{"通过", telegramApproveAction}, {"隐藏", telegramHideAction}}
		}
		id, err := t.client.post(ctx, job.chatID, delivery.MessageID, text, buttons...)
		if err != nil {
			t.recordDelivery(ctx, job, delivery, err)
			return
		}
		delivery.MessageID, delivery.Rendered = id, comment.Status
	}
	t.recordDelivery(ctx, job, delivery, nil)
}

func (t *telegramReview) recordDelivery(ctx context.Context, job telegramJob, delivery telegramDelivery, failure error) {
	if ctx.Err() != nil {
		return
	}
	if failure == nil {
		delivery.resetRetry()
	} else {
		log.Printf("Telegram comment delivery for %s: %v", job.slug, failure)
		delivery.Attempts++
		delivery.Failed = delivery.Attempts >= 6 || telegramPermanent(failure) || errors.Is(failure, errTelegramPrivateChannel)
		if !delivery.Failed {
			delay := time.Second << delivery.Attempts
			var apiErr *telegramAPIError
			if errors.As(failure, &apiErr) && apiErr.retryAfter > 0 {
				delay = max(delay, time.Duration(apiErr.retryAfter)*time.Second)
			}
			delivery.RetryAt = time.Now().Add(delay)
		}
	}
	for {
		if err := t.store.finishTelegramJob(job, delivery); err == nil {
			return
		} else {
			log.Printf("save Telegram delivery for %s: %v", job.slug, err)
		}
		if !waitTelegram(ctx, time.Second) {
			return
		}
	}
}

func (t *telegramReview) serveWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")), []byte(t.cfg.secret)) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var update struct {
		Post     *telegramMessage  `json:"channel_post"`
		Callback *telegramCallback `json:"callback_query"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if decoder.Decode(&update) != nil || decoder.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var err error
	switch {
	case update.Callback != nil:
		err = t.handleCallback(r.Context(), *update.Callback)
	case update.Post != nil:
		err = t.handleChannelPost(r.Context(), *update.Post)
	}
	if err != nil {
		log.Printf("Telegram review webhook: %v", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (t *telegramReview) handleChannelPost(ctx context.Context, post telegramMessage) error {
	fields := strings.Fields(post.Text)
	if post.Chat.Type != "channel" || post.Chat.ID == 0 || len(fields) != 2 || fields[0] != telegramBindCommand {
		return nil
	}
	code := fields[1]
	t.pairMu.Lock()
	defer t.pairMu.Unlock()
	slug, pair := t.store.findTelegramPair(code, time.Now())
	if slug == "" || pair.MessageID != 0 || (pair.TargetChatID != 0 && pair.TargetChatID != post.Chat.ID) {
		return nil
	}
	_, err := t.moderationChannel(ctx, post.Chat.ID, pair.TargetChatID != 0)
	if errors.Is(err, errTelegramPrivateChannel) {
		return t.store.updateTelegramPair(slug, code, 0, 0, "请在私密频道发送绑定命令。", time.Now())
	}
	if err != nil {
		return err
	}
	text := "Kinpin Telegram 审核 · " + slug + "\n请由频道管理员确认绑定此站点。"
	messageID, err := t.client.post(ctx, post.Chat.ID, 0, text, telegramButton{"确认绑定", telegramBindAction})
	if telegramPermanent(err) {
		return t.store.updateTelegramPair(slug, code, 0, 0, "请确认 Bot 是频道管理员并开启发帖权限。", time.Now())
	}
	if err != nil {
		return err
	}
	return t.store.updateTelegramPair(slug, code, post.Chat.ID, messageID, "", time.Now())
}

func (t *telegramReview) handleCallback(ctx context.Context, query telegramCallback) error {
	if query.ID == "" || query.From.ID <= 0 || query.Message == nil || query.Message.ID <= 0 || query.Message.Chat.ID == 0 {
		return nil
	}
	var status string
	switch query.Data {
	case telegramBindAction:
		return t.confirmChannel(ctx, query)
	case telegramApproveAction:
		status = commentApproved
	case telegramHideAction:
		status = commentHidden
	default:
		return nil
	}
	current, err := t.store.reviewTelegramComment(query.Message.Chat.ID, query.Message.ID, query.From.ID, status)
	switch {
	case err == nil:
		t.wakeDelivery()
		t.answer(ctx, query.ID, telegramStatus(current), false)
	case errors.Is(err, errCommentChanged):
		t.answer(ctx, query.ID, "留言已处理 · "+telegramStatus(current), false)
	case errors.Is(err, errTelegramReviewer):
		t.answer(ctx, query.ID, "你没有此站点的审核权限。", true)
	case errors.Is(err, errTelegramMessage):
		t.answer(ctx, query.ID, "此通知已失效或尚未登记。", true)
	default:
		return err
	}
	return nil
}

func (t *telegramReview) confirmChannel(ctx context.Context, query telegramCallback) error {
	chatID, messageID := query.Message.Chat.ID, query.Message.ID
	slug, pair := t.store.findTelegramConfirmation(chatID, messageID, time.Now())
	if slug == "" {
		t.answer(ctx, query.ID, "确认已过期或已处理，请查看 Kinpin 设置。", true)
		return nil
	}
	chat, err := t.moderationChannel(ctx, chatID, pair.TargetChatID != 0)
	if errors.Is(err, errTelegramPrivateChannel) {
		t.answer(ctx, query.ID, "请将频道设为私密后再确认。", true)
		return nil
	}
	if err != nil {
		return err
	}
	var member struct {
		Status string `json:"status"`
	}
	if err := t.client.call(ctx, "getChatMember", map[string]int64{"chat_id": chatID, "user_id": query.From.ID}, &member); err != nil {
		return err
	}
	if member.Status != "creator" && member.Status != "administrator" {
		t.answer(ctx, query.ID, "请由频道管理员确认绑定。", true)
		return nil
	}
	err = t.store.confirmTelegramPair(slug, pair.Code, chat.Title, chatID, messageID, query.From.ID, time.Now())
	if errors.Is(err, errTelegramMessage) {
		t.answer(ctx, query.ID, "确认已过期或已处理，请查看 Kinpin 设置。", true)
		return nil
	}
	if err != nil {
		return err
	}
	t.answer(ctx, query.ID, "已绑定站点", false)
	if _, err := t.client.post(ctx, chatID, messageID, "Kinpin Telegram 审核已绑定 · "+slug); err != nil {
		log.Printf("edit Telegram binding confirmation for %s: %v", slug, err)
	}
	return nil
}

func (t *telegramReview) answer(ctx context.Context, id, text string, alert bool) {
	input := map[string]any{"callback_query_id": id, "text": text, "show_alert": alert}
	if err := t.client.call(ctx, "answerCallbackQuery", input, nil); err != nil {
		log.Printf("Telegram review callback answer: %v", err)
	}
}
