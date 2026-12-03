package main

import (
	"errors"
	"maps"
	"slices"
	"time"
)

var (
	errTelegramUnbound  = errors.New("site is not bound to a Telegram channel")
	errTelegramMessage  = errors.New("Telegram message is no longer active")
	errTelegramReviewer = errors.New("Telegram user is not a site reviewer")
)

// Telegram state is immutable after publication in siteStore.sites.
type telegramSite struct {
	Binding    *telegramBinding            `json:"binding,omitempty"`
	Pairing    *telegramPairing            `json:"pairing,omitempty"`
	Deliveries map[string]telegramDelivery `json:"deliveries,omitempty"`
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

func (s *siteStore) beginTelegramPair(slug string, pairing telegramPairing) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	entry.Telegram.Pairing = &pairing
	return s.saveLocked(entry)
}

func (s *siteStore) findTelegramPair(code string, now time.Time) (string, telegramPairing) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for slug, entry := range s.sites {
		if p := entry.Telegram.Pairing; p != nil && p.Code == code && now.Before(p.ExpiresAt) {
			return slug, *p
		}
	}
	return "", telegramPairing{}
}

func (s *siteStore) updateTelegramPair(slug, code string, chatID, messageID int64, message string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sites[slug]
	p := entry.Telegram.Pairing
	if p == nil || p.Code != code || !now.Before(p.ExpiresAt) || p.MessageID != 0 {
		return nil
	}
	updated := *p
	updated.ChatID, updated.MessageID, updated.Error = chatID, messageID, message
	entry.Telegram.Pairing = &updated
	return s.saveLocked(entry)
}

func (s *siteStore) findTelegramConfirmation(chatID, messageID int64, now time.Time) (string, telegramPairing) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for slug, entry := range s.sites {
		if p := entry.Telegram.Pairing; p != nil && p.ChatID == chatID && p.MessageID == messageID && now.Before(p.ExpiresAt) {
			return slug, *p
		}
	}
	return "", telegramPairing{}
}

func (s *siteStore) confirmTelegramPair(slug, code, title string, chatID, messageID, userID int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sites[slug]
	p := entry.Telegram.Pairing
	if p == nil || p.Code != code || p.ChatID != chatID || p.MessageID != messageID || !now.Before(p.ExpiresAt) {
		return errTelegramMessage
	}
	entry.Telegram = telegramSite{Binding: &telegramBinding{
		ID: code, ChatID: chatID, Title: title, ReviewerIDs: []int64{userID}, AllowPublic: p.TargetChatID != 0,
	}}
	return s.saveLocked(entry)
}

func (s *siteStore) setTelegramReviewers(slug string, reviewers []int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	if entry.Telegram.Binding == nil {
		return errTelegramUnbound
	}
	binding := *entry.Telegram.Binding
	binding.ReviewerIDs = slices.Clone(reviewers)
	entry.Telegram.Binding = &binding
	return s.saveLocked(entry)
}

func (s *siteStore) clearTelegram(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	entry.Telegram = telegramSite{}
	return s.saveLocked(entry)
}

func (s *siteStore) reviewTelegramComment(chatID, messageID, userID int64, status string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.sites {
		binding := entry.Telegram.Binding
		if binding == nil || binding.ChatID != chatID {
			continue
		}
		for i, comment := range entry.Comments {
			if entry.Telegram.Deliveries[comment.ID].MessageID != messageID {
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
	chatID          int64
	allowPublic     bool
	comment         comment
	delivery        telegramDelivery
	discard         bool
}

func (s *siteStore) nextTelegramJob(now time.Time) (telegramJob, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var next time.Time
	for slug, entry := range s.sites {
		binding := entry.Telegram.Binding
		if binding == nil || len(entry.Telegram.Deliveries) == 0 {
			continue
		}
		for _, comment := range entry.Comments {
			delivery, ok := entry.Telegram.Deliveries[comment.ID]
			if !ok {
				continue
			}
			job := telegramJob{slug: slug, bindingID: binding.ID, chatID: binding.ChatID, allowPublic: binding.AllowPublic,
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
	binding := entry.Telegram.Binding
	current, ok := entry.Telegram.Deliveries[job.comment.ID]
	if binding == nil || binding.ID != job.bindingID || !ok || current.MessageID != job.delivery.MessageID {
		return nil
	}
	if job.discard {
		entry.Telegram.Deliveries = maps.Clone(entry.Telegram.Deliveries)
		delete(entry.Telegram.Deliveries, job.comment.ID)
	} else {
		entry.Telegram.putDelivery(job.comment.ID, delivery)
	}
	return s.saveLocked(entry)
}

func (s *siteStore) telegramSendCurrent(job telegramJob) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry := s.sites[job.slug]
	binding := entry.Telegram.Binding
	delivery, ok := entry.Telegram.Deliveries[job.comment.ID]
	return entry.CommentsEnabled && binding != nil && binding.ID == job.bindingID && ok && delivery.MessageID == 0 &&
		slices.ContainsFunc(entry.Comments, func(c comment) bool { return c.ID == job.comment.ID && c.Status == commentPending })
}

func (s *siteStore) retryTelegram(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return errSiteMissing
	}
	var updated map[string]telegramDelivery
	for id, delivery := range entry.Telegram.Deliveries {
		if delivery.Failed {
			if updated == nil {
				updated = maps.Clone(entry.Telegram.Deliveries)
			}
			delivery.resetRetry()
			updated[id] = delivery
		}
	}
	if updated == nil {
		return nil
	}
	entry.Telegram.Deliveries = updated
	return s.saveLocked(entry)
}
