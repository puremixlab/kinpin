package main

import (
	"errors"
	"maps"
	"slices"
	"time"
)

var (
	errTelegramUnbound    = errors.New("site is not bound to a Telegram channel")
	errTelegramMessage    = errors.New("Telegram message is no longer active")
	errTelegramReviewer   = errors.New("Telegram user is not a site reviewer")
	errTelegramBotUsed    = errors.New("Telegram bot is already in use")
	errTelegramBotChanged = errors.New("Telegram bot changed during this operation")
)

// Telegram state is immutable after publication in siteStore.sites.
type telegramSite struct {
	Binding    *telegramBinding            `json:"binding,omitempty"`
	Pairing    *telegramPairing            `json:"pairing,omitempty"`
	Deliveries map[string]telegramDelivery `json:"deliveries,omitempty"`
}

// Keep site-owned review state with its bot credentials. Old versions only
// read the legacy shared-bot state when opening an exported JSON file.
type telegramSiteBot struct {
	ID          int64        `json:"id"`
	Username    string       `json:"username"`
	Credentials string       `json:"credentials"`
	Review      telegramSite `json:"review,omitzero"`
}

type telegramScope struct {
	slug  string
	botID int64
}

func (scope telegramScope) allows(entry site) bool {
	if scope.botID == 0 {
		return entry.TelegramBot == nil
	}
	return entry.Slug == scope.slug && entry.telegramBotID() == scope.botID
}

func (entry site) telegramBotID() int64 {
	if entry.TelegramBot == nil {
		return 0
	}
	return entry.TelegramBot.ID
}

func (entry site) telegramState() telegramSite {
	if entry.TelegramBot == nil {
		return entry.Telegram
	}
	return entry.TelegramBot.Review
}

func (entry *site) setTelegramState(state telegramSite) {
	if entry.TelegramBot == nil {
		entry.Telegram = state
		return
	}
	bot := *entry.TelegramBot
	bot.Review = state
	entry.TelegramBot = &bot
}

func (s *siteStore) hasSiteTelegramBots() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.sites {
		if entry.TelegramBot != nil {
			return true
		}
	}
	return false
}

func (s *siteStore) telegramBotUsed(slug string, id int64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.telegramBotUsedLocked(slug, id)
}

func (s *siteStore) telegramBotUsedLocked(slug string, id int64) bool {
	for other, entry := range s.sites {
		if other != slug && entry.telegramBotID() == id {
			return true
		}
	}
	return false
}

func (s *siteStore) setSiteTelegramBot(slug string, bot *telegramSiteBot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if bot == nil {
		if entry.TelegramBot == nil {
			return nil
		}
		entry.TelegramBot = nil
		return s.saveLocked(entry)
	}
	if s.telegramBotUsedLocked(slug, bot.ID) {
		return errTelegramBotUsed
	}
	updated := *bot
	if entry.TelegramBot != nil && entry.TelegramBot.ID == bot.ID {
		updated.Review = entry.TelegramBot.Review
	}
	entry.Telegram = telegramSite{}
	entry.TelegramBot = &updated
	return s.saveLocked(entry)
}

type telegramBinding struct {
	ID          string  `json:"id"`
	ChatID      int64   `json:"chatId"`
	Title       string  `json:"title"`
	ReviewerIDs []int64 `json:"reviewerIds"`
	AllowPublic bool    `json:"allowPublic,omitempty"`
}

type telegramPairing struct {
	Code          string    `json:"code"`
	ExpiresAt     time.Time `json:"expiresAt"`
	ChatID        int64     `json:"chatId,omitempty"`
	MessageID     int64     `json:"messageId,omitempty"`
	PublicChannel string    `json:"publicChannel,omitempty"`
	TargetChatID  int64     `json:"targetChatId,omitempty"`
	Error         string    `json:"error,omitempty"`
}

type telegramDelivery struct {
	MessageID int64     `json:"messageId,omitempty"`
	Rendered  string    `json:"rendered,omitempty"`
	RetryAt   time.Time `json:"retryAt,omitzero"`
	Attempts  int       `json:"attempts,omitempty"`
	Failed    bool      `json:"failed,omitempty"`
}

func (d *telegramDelivery) resetRetry() {
	d.RetryAt = time.Time{}
	d.Attempts = 0
	d.Failed = false
}

func (state *telegramSite) putDelivery(id string, delivery telegramDelivery) {
	state.Deliveries = maps.Clone(state.Deliveries)
	if state.Deliveries == nil {
		state.Deliveries = make(map[string]telegramDelivery)
	}
	state.Deliveries[id] = delivery
}

func (s *siteStore) beginTelegramPair(scope telegramScope, slug string, pairing telegramPairing) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if !scope.allows(entry) {
		return errTelegramBotChanged
	}
	state := entry.telegramState()
	state.Pairing = &pairing
	entry.setTelegramState(state)
	return s.saveLocked(entry)
}

func (s *siteStore) findTelegramPair(scope telegramScope, code string, now time.Time) (string, telegramPairing) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for slug, entry := range s.sites {
		if p := entry.telegramState().Pairing; scope.allows(entry) && p != nil && p.Code == code && now.Before(p.ExpiresAt) {
			return slug, *p
		}
	}
	return "", telegramPairing{}
}

func (s *siteStore) updateTelegramPair(scope telegramScope, slug, code string, chatID, messageID int64, message string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sites[slug]
	state := entry.telegramState()
	p := state.Pairing
	if !scope.allows(entry) || p == nil || p.Code != code || !now.Before(p.ExpiresAt) || p.MessageID != 0 {
		return nil
	}
	updated := *p
	updated.ChatID, updated.MessageID, updated.Error = chatID, messageID, message
	state.Pairing = &updated
	entry.setTelegramState(state)
	return s.saveLocked(entry)
}

func (s *siteStore) findTelegramConfirmation(scope telegramScope, chatID, messageID int64, now time.Time) (string, telegramPairing) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for slug, entry := range s.sites {
		if p := entry.telegramState().Pairing; scope.allows(entry) && p != nil && p.ChatID == chatID && p.MessageID == messageID && now.Before(p.ExpiresAt) {
			return slug, *p
		}
	}
	return "", telegramPairing{}
}

func (s *siteStore) confirmTelegramPair(scope telegramScope, slug, code, title string, chatID, messageID, userID int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sites[slug]
	p := entry.telegramState().Pairing
	if !scope.allows(entry) || p == nil || p.Code != code || p.ChatID != chatID || p.MessageID != messageID || !now.Before(p.ExpiresAt) {
		return errTelegramMessage
	}
	entry.setTelegramState(telegramSite{Binding: &telegramBinding{
		ID: code, ChatID: chatID, Title: title, ReviewerIDs: []int64{userID}, AllowPublic: p.TargetChatID != 0,
	}})
	return s.saveLocked(entry)
}

func (s *siteStore) setTelegramReviewers(slug string, reviewers []int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	state := entry.telegramState()
	if state.Binding == nil {
		return errTelegramUnbound
	}
	binding := *state.Binding
	binding.ReviewerIDs = slices.Clone(reviewers)
	state.Binding = &binding
	entry.setTelegramState(state)
	return s.saveLocked(entry)
}

func (s *siteStore) clearTelegram(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	entry.setTelegramState(telegramSite{})
	return s.saveLocked(entry)
}

func (s *siteStore) reviewTelegramComment(scope telegramScope, chatID, messageID, userID int64, status string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.sites {
		state := entry.telegramState()
		binding := state.Binding
		if !scope.allows(entry) || binding == nil || binding.ChatID != chatID {
			continue
		}
		for i, comment := range entry.Comments {
			if state.Deliveries[comment.ID].MessageID != messageID {
				continue
			}
			if !slices.Contains(binding.ReviewerIDs, userID) {
				return "", errTelegramReviewer
			}
			if comment.Status != commentPending {
				return comment.Status, errCommentChanged
			}
			return s.changeCommentStatusLocked(entry, i, status, commentPending)
		}
	}
	return "", errTelegramMessage
}

type telegramJob struct {
	slug, bindingID string
	botID           int64
	chatID          int64
	allowPublic     bool
	comment         comment
	delivery        telegramDelivery
	discard         bool
}

func (s *siteStore) nextTelegramJob(now time.Time, available func(int64) bool) (telegramJob, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var next time.Time
	for slug, entry := range s.sites {
		state := entry.telegramState()
		binding := state.Binding
		botID := entry.telegramBotID()
		if binding == nil || len(state.Deliveries) == 0 || (available != nil && !available(botID)) {
			continue
		}
		for _, comment := range entry.Comments {
			delivery, ok := state.Deliveries[comment.ID]
			if !ok {
				continue
			}
			job := telegramJob{slug: slug, bindingID: binding.ID, botID: botID, chatID: binding.ChatID, allowPublic: binding.AllowPublic,
				comment: comment, delivery: delivery}
			if delivery.MessageID == 0 && (comment.Status != commentPending || !entry.CommentsEnabled) {
				job.discard = true
				return job, time.Time{}
			}
			if delivery.Rendered == comment.Status || delivery.Failed {
				continue
			}
			if !delivery.RetryAt.After(now) {
				return job, time.Time{}
			}
			if next.IsZero() || delivery.RetryAt.Before(next) {
				next = delivery.RetryAt
			}
		}
	}
	return telegramJob{}, next
}

func (s *siteStore) finishTelegramJob(job telegramJob, delivery telegramDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sites[job.slug]
	state := entry.telegramState()
	binding := state.Binding
	current, ok := state.Deliveries[job.comment.ID]
	if entry.telegramBotID() != job.botID || binding == nil || binding.ID != job.bindingID || !ok || current.MessageID != job.delivery.MessageID {
		return nil
	}
	if job.discard {
		state.Deliveries = maps.Clone(state.Deliveries)
		delete(state.Deliveries, job.comment.ID)
	} else {
		state.putDelivery(job.comment.ID, delivery)
	}
	entry.setTelegramState(state)
	return s.saveLocked(entry)
}

func (s *siteStore) telegramSendCurrent(job telegramJob) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry := s.sites[job.slug]
	state := entry.telegramState()
	binding := state.Binding
	delivery, ok := state.Deliveries[job.comment.ID]
	if entry.telegramBotID() != job.botID || binding == nil || binding.ID != job.bindingID || !ok || delivery.MessageID != job.delivery.MessageID {
		return false
	}
	if delivery.MessageID != 0 {
		return true
	}
	return entry.CommentsEnabled && slices.ContainsFunc(entry.Comments, func(c comment) bool { return c.ID == job.comment.ID && c.Status == commentPending })
}

func (s *siteStore) retryTelegram(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	var updated map[string]telegramDelivery
	state := entry.telegramState()
	for id, delivery := range state.Deliveries {
		if delivery.Failed {
			if updated == nil {
				updated = maps.Clone(state.Deliveries)
			}
			delivery.resetRetry()
			updated[id] = delivery
		}
	}
	if updated == nil {
		return nil
	}
	state.Deliveries = updated
	entry.setTelegramState(state)
	return s.saveLocked(entry)
}
