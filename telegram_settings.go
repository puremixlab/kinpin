package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const telegramSettingsPath = "/api/v1/sites/{slug}/comments/telegram"

var telegramPublicUsername = regexp.MustCompile(`^@[A-Za-z0-9_]{1,32}$`)

type telegramSettingsView struct {
	Channel *telegramChannelView `json:"channel,omitempty"`
	Pairing *telegramPairingView `json:"pairing,omitempty"`
	Failed  int                  `json:"failedDeliveries"`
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

func telegramSettings(entry site, now time.Time) telegramSettingsView {
	var view telegramSettingsView
	if binding := entry.Telegram.Binding; binding != nil {
		channel := telegramChannelView{Title: binding.Title, ReviewerIDs: make([]string, len(binding.ReviewerIDs))}
		for i, id := range binding.ReviewerIDs {
			channel.ReviewerIDs[i] = strconv.FormatInt(id, 10)
		}
		view.Channel = &channel
	}
	if pairing := entry.Telegram.Pairing; pairing != nil && now.Before(pairing.ExpiresAt) {
		view.Pairing = &telegramPairingView{Command: telegramBindCommand + " " + pairing.Code, ExpiresAt: pairing.ExpiresAt,
			Confirm: pairing.MessageID != 0, PublicChannel: pairing.PublicChannel, Error: pairing.Error}
	}
	for _, delivery := range entry.Telegram.Deliveries {
		if delivery.Failed {
			view.Failed++
		}
	}
	return view
}

func (s *hostingHandler) registerTelegramSettings() {
	for _, pattern := range []string{
		"GET " + telegramSettingsPath,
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
		writeJSON(w, http.StatusOK, telegramSettings(entry, time.Now()))
		return
	case "POST " + telegramSettingsPath + "/pair":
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
			err = s.telegram.client.call(r.Context(), "getChat", map[string]string{"chat_id": input.PublicChannel}, &chat)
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
			err = s.store.beginTelegramPair(entry.Slug, pairing)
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
	if errors.Is(err, errTelegramUnbound) {
		writeErrorCode(w, http.StatusConflict, "telegram_not_bound", "请先绑定 Telegram 频道。")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存 Telegram 审核设置。")
		return
	}
	s.telegram.wakeDelivery()
	entry, _ = s.store.get(entry.Slug)
	writeJSON(w, http.StatusOK, telegramSettings(entry, time.Now()))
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
