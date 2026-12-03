package main

import (
	"errors"
	"slices"
	"time"
)

const (
	commentPending  = "pending"
	commentApproved = "approved"
	commentHidden   = "hidden"
	commentPageSize = 50
)

var (
	errCommentMissing  = errors.New("comment not found")
	errCommentConflict = errors.New("submission ID already belongs to another comment")
	errCommentChanged  = errors.New("comment status has changed")
	errCommentsBusy    = errors.New("comment intake is temporarily full")
)

type comment struct {
	ID        string    `json:"id"`
	ArticleID string    `json:"articleId"`
	Name      string    `json:"name"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

type commentPage struct {
	Comments []comment `json:"comments"`
	Before   string    `json:"before,omitempty"`
}

type commentCountsView struct {
	Pending  int `json:"pending"`
	Approved int `json:"approved"`
	Hidden   int `json:"hidden"`
}

func countComments(entry site) commentCountsView {
	var counts commentCountsView
	for _, c := range entry.Comments {
		switch c.Status {
		case commentPending:
			counts.Pending++
		case commentApproved:
			counts.Approved++
		case commentHidden:
			counts.Hidden++
		}
	}
	return counts
}

func (s *siteStore) setCommentsEnabled(slug string, enabled bool) (site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return site{}, errSiteMissing
	}
	if entry.CommentsEnabled == enabled {
		return copySite(entry), nil
	}
	entry.CommentsEnabled = enabled
	return copySite(entry), s.saveLocked(entry)
}

func (s *siteStore) addComment(slug string, incoming comment, notifyShared bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok || !entry.CommentsEnabled {
		return false, errSiteMissing
	}
	pending, recent := 0, 0
	for _, saved := range entry.Comments {
		if saved.ID == incoming.ID {
			if saved.ArticleID == incoming.ArticleID && saved.Name == incoming.Name && saved.Body == incoming.Body {
				return false, nil
			}
			return false, errCommentConflict
		}
		if saved.Status == commentPending {
			pending++
		}
		if incoming.CreatedAt.Sub(saved.CreatedAt) < time.Minute {
			recent++
		}
	}
	if pending >= 250 || recent >= 20 {
		return false, errCommentsBusy
	}
	entry.Comments = append(slices.Clone(entry.Comments), incoming)
	state := entry.telegramState()
	queued := state.Binding != nil && (entry.TelegramBot != nil || notifyShared)
	if queued {
		state.putDelivery(incoming.ID, telegramDelivery{})
		entry.setTelegramState(state)
	}
	return queued, s.saveLocked(entry)
}

func (s *siteStore) setCommentStatus(slug, id, status, expected string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sites[slug]
	if !ok {
		return "", errSiteMissing
	}
	index := slices.IndexFunc(entry.Comments, func(c comment) bool { return c.ID == id })
	if index < 0 {
		return "", errCommentMissing
	}
	return s.changeCommentStatusLocked(entry, index, status, expected)
}

func (s *siteStore) changeCommentStatusLocked(entry site, index int, status, expected string) (string, error) {
	current := entry.Comments[index]
	if current.Status == status {
		return current.Status, nil
	}
	if expected != "" && current.Status != expected {
		return current.Status, errCommentChanged
	}
	state := entry.telegramState()
	if delivery, ok := state.Deliveries[current.ID]; ok {
		delivery.resetRetry()
		state.putDelivery(current.ID, delivery)
		entry.setTelegramState(state)
	}
	entry.Comments = slices.Clone(entry.Comments)
	entry.Comments[index].Status = status
	return status, s.saveLocked(entry)
}

func listComments(entry site, article, status, before string) commentPage {
	page := commentPage{Comments: make([]comment, 0)}
	start := len(entry.Comments)
	if before != "" {
		start = slices.IndexFunc(entry.Comments, func(c comment) bool {
			return c.ID == before && (article == "" || c.ArticleID == article)
		})
	}
	for idx := start - 1; idx >= 0; idx-- {
		c := entry.Comments[idx]
		if c.Status != status || (article != "" && c.ArticleID != article) {
			continue
		}
		if len(page.Comments) == commentPageSize {
			page.Before = page.Comments[len(page.Comments)-1].ID
			break
		}
		page.Comments = append(page.Comments, c)
	}
	return page
}
