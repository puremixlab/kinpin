package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const telegramSettingsPath = "/api/v1/sites/{slug}/comments/telegram"

var telegramPublicUsername = regexp.MustCompile(`^@[A-Za-z0-9_]{1,32}$`)

type telegramSettingsView struct {
	CanConfigureBot bool                 `json:"canConfigureBot"`
	BotUsername     string               `json:"botUsername,omitempty"`
	SharedBot       bool                 `json:"sharedBot,omitempty"`
	Channel         *telegramChannelView `json:"channel,omitempty"`
	Pairing         *telegramPairingView `json:"pairing,omitempty"`
	Failed          int                  `json:"failedDeliveries"`
}

type telegramChannelView struct {
	Title       string   `json:"title"`
	ReviewerIDs []string `json:"reviewerIds"`
}

type telegramPairingView struct {
	Command       string    `json:"command"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Confirm       bool      `json:"confirm,omitempty"`
	PublicChannel string    `json:"publicChannel,omitempty"`
	Error         string    `json:"error,omitempty"`
}

func (t *telegramReview) settings(entry site, now time.Time) telegramSettingsView {
	view := telegramSettingsView{CanConfigureBot: t.canConfigureBot(), SharedBot: entry.TelegramBot == nil && t.cfg != nil}
	if entry.TelegramBot != nil {
		view.BotUsername = entry.TelegramBot.Username
	}
	state := entry.telegramState()
	if binding := state.Binding; binding != nil {
		channel := telegramChannelView{Title: binding.Title, ReviewerIDs: make([]string, len(binding.ReviewerIDs))}
		for i, id := range binding.ReviewerIDs {
			channel.ReviewerIDs[i] = strconv.FormatInt(id, 10)
		}
		view.Channel = &channel
	}
	if pairing := state.Pairing; pairing != nil && now.Before(pairing.ExpiresAt) {
		view.Pairing = &telegramPairingView{Command: telegramBindCommand + " " + pairing.Code, ExpiresAt: pairing.ExpiresAt,
			Confirm: pairing.MessageID != 0, PublicChannel: pairing.PublicChannel, Error: pairing.Error}
	}
	for _, delivery := range state.Deliveries {
		if delivery.Failed {
			view.Failed++
		}
	}
	return view
}

func (s *hostingHandler) registerTelegramSettings() {
	for _, pattern := range []string{
		"GET " + telegramSettingsPath,
		"PUT " + telegramSettingsPath + "/bot",
		"DELETE " + telegramSettingsPath + "/bot",
		"POST " + telegramSettingsPath + "/pair",
		"PUT " + telegramSettingsPath + "/reviewers",
		"POST " + telegramSettingsPath + "/retry",
		"DELETE " + telegramSettingsPath,
	} {
		s.admin.HandleFunc(pattern, s.manageTelegram)
	}
}

func (s *hostingHandler) manageTelegram(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var err error
	switch r.Pattern {
	case "GET " + telegramSettingsPath:
		writeJSON(w, http.StatusOK, s.telegram.settings(entry, time.Now()))
		return
	case "PUT " + telegramSettingsPath + "/bot":
		var input struct {
			Token string `json:"token"`
		}
		if !readObject(w, r, &input) {
			writeError(w, http.StatusBadRequest, "请提供 BotFather 发给你的 Bot 令牌。")
			return
		}
		err = s.telegram.configureSiteBot(r.Context(), entry.Slug, input.Token)
	case "DELETE " + telegramSettingsPath + "/bot":
		err = s.telegram.removeSiteBot(r.Context(), entry.Slug)
	case "POST " + telegramSettingsPath + "/pair":
		bot, botErr := s.telegram.botForSite(entry)
		if errors.Is(botErr, errTelegramBotMissing) {
			writeErrorCode(w, http.StatusConflict, "telegram_bot_required", "请先保存本站的 Telegram Bot。")
			return
		}
		if botErr != nil {
			writeError(w, http.StatusServiceUnavailable, "暂时无法读取本站的 Telegram Bot。")
			return
		}
		var input struct {
			PublicChannel string `json:"publicChannel,omitempty"`
		}
		if r.ContentLength != 0 && !readObject(w, r, &input) {
			writeError(w, http.StatusBadRequest, "请提供有效的频道配对参数。")
			return
		}
		var pairing telegramPairing
		if input.PublicChannel != "" {
			if !telegramPublicUsername.MatchString(input.PublicChannel) {
				writeError(w, http.StatusBadRequest, "请填写公开频道的 @用户名。")
				return
			}
			var chat telegramChat
			err = bot.client.call(r.Context(), "getChat", map[string]string{"chat_id": input.PublicChannel}, &chat)
			if err != nil && !telegramPermanent(err) {
				writeError(w, http.StatusBadGateway, "暂时无法查询 Telegram 频道。")
				return
			}
			if err != nil || chat.ID == 0 || chat.Type != "channel" || !chat.isPublic() {
				writeError(w, http.StatusBadRequest, "找不到这个公开频道，请检查 @用户名和 Bot 的频道权限。")
				return
			}
			pairing.PublicChannel, pairing.TargetChatID = input.PublicChannel, chat.ID
		}
		var random [16]byte
		if _, err = rand.Read(random[:]); err == nil {
			pairing.Code = base64.RawURLEncoding.EncodeToString(random[:])
			pairing.ExpiresAt = time.Now().UTC().Add(15 * time.Minute)
			err = s.store.beginTelegramPair(bot.scope, entry.Slug, pairing)
		}
	case "PUT " + telegramSettingsPath + "/reviewers":
		var input struct {
			ReviewerIDs []string `json:"reviewerIds"`
		}
		if !readObject(w, r, &input) {
			writeError(w, http.StatusBadRequest, "请提供审核人的 Telegram 数字用户 ID。")
			return
		}
		reviewers, ok := parseTelegramReviewers(input.ReviewerIDs)
		if !ok {
			writeError(w, http.StatusBadRequest, "请填写 1 至 32 个 Telegram 数字用户 ID。")
			return
		}
		err = s.store.setTelegramReviewers(entry.Slug, reviewers)
	case "POST " + telegramSettingsPath + "/retry":
		err = s.store.retryTelegram(entry.Slug)
	case "DELETE " + telegramSettingsPath:
		err = s.store.clearTelegram(entry.Slug)
	}
	switch {
	case errors.Is(err, errTelegramUnbound):
		writeErrorCode(w, http.StatusConflict, "telegram_not_bound", "请先绑定 Telegram 频道。")
		return
	case errors.Is(err, errTelegramBotChanged):
		writeErrorCode(w, http.StatusConflict, "telegram_bot_changed", "本站的 Bot 设置已更新，请刷新后重试。")
		return
	case errors.Is(err, errTelegramBotUsed):
		writeErrorCode(w, http.StatusConflict, "telegram_bot_in_use", "这个 Bot 已用于另一个审核配置，请使用本站专用的 Bot。")
		return
	case errors.Is(err, errTelegramOtherWebhook):
		writeErrorCode(w, http.StatusConflict, "telegram_webhook_in_use", "这个 Bot 已连接其他 Webhook，请使用本站专用的 Bot。")
		return
	case errors.Is(err, errTelegramBotToken):
		writeError(w, http.StatusBadRequest, "无法验证 Bot 令牌，请检查 BotFather 发给你的令牌。")
		return
	case errors.Is(err, errTelegramBotSetup):
		writeError(w, http.StatusServiceUnavailable, "当前实例暂时无法接入站点 Bot。")
		return
	case errors.Is(err, errTelegramConnection):
		log.Printf("configure site Telegram bot for %s: %v", entry.Slug, err)
		writeError(w, http.StatusBadGateway, "Telegram 暂时无法注册本站的 Webhook，请稍后重试。")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "无法保存 Telegram 审核设置。")
		return
	}
	s.telegram.wakeDelivery()
	entry, _ = s.store.get(entry.Slug)
	writeJSON(w, http.StatusOK, s.telegram.settings(entry, time.Now()))
}

func parseTelegramReviewers(ids []string) ([]int64, bool) {
	if len(ids) == 0 || len(ids) > 32 {
		return nil, false
	}
	reviewers := make([]int64, 0, len(ids))
	for _, value := range ids {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 || id >= 1<<52 || strconv.FormatInt(id, 10) != value {
			return nil, false
		}
		if !slices.Contains(reviewers, id) {
			reviewers = append(reviewers, id)
		}
	}
	return reviewers, true
}
