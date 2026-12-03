package main

import (
	"embed"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed comments/widget.js comments/widget.css
var commentAssets embed.FS

var (
	articleIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,255}$`)
	commentIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

func publicCommentPath(path string) bool {
	return path == "/comments.js" || path == "/comments.css" || strings.HasPrefix(path, "/api/v1/comments/")
}

func (s *hostingHandler) registerComments() {
	s.commentsPublic = http.NewServeMux()
	s.commentsPublic.HandleFunc("/api/v1/comments/{slug}/{source}/{article}", s.publicComments)
	s.commentsPublic.HandleFunc("GET /comments.js", commentAsset("widget.js", "text/javascript"))
	s.commentsPublic.HandleFunc("GET /comments.css", commentAsset("widget.css", "text/css"))
	s.admin.HandleFunc("GET /api/v1/sites/comments", s.listAllCommentsForReview)
	s.admin.HandleFunc("PUT /api/v1/sites/{slug}/comments/settings", s.updateCommentSettings)
	s.admin.HandleFunc("GET /api/v1/sites/{slug}/comments", s.listCommentsForReview)
	s.admin.HandleFunc("PUT /api/v1/sites/{slug}/comments/{id}", s.reviewComment)
}

func commentAsset(name, mediaType string) http.HandlerFunc {
	data, err := commentAssets.ReadFile("comments/" + name)
	return func(w http.ResponseWriter, r *http.Request) {
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mediaType+"; charset=utf-8")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	}
}

func (s *hostingHandler) publicComments(w http.ResponseWriter, r *http.Request) {
	// Only published comments and anonymous submissions use cross-origin access.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, HEAD, POST, OPTIONS")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	source, err := normalizeSource(r.PathValue("source"))
	article := r.PathValue("article")
	if err != nil || !articleIDPattern.MatchString(article) {
		writeError(w, http.StatusBadRequest, "expected a site source and article ID")
		return
	}
	entry, ok := s.store.get(r.PathValue("slug"))
	if !ok || entry.Source != source || !entry.CommentsEnabled {
		writeError(w, http.StatusNotFound, "comments are disabled for this source")
		return
	}
	if r.Method == http.MethodPost {
		s.submitComment(w, r, entry.Slug, article)
		return
	}
	writeCommentPage(w, r, entry, article, commentApproved)
}

func (s *hostingHandler) submitComment(w http.ResponseWriter, r *http.Request, slug, article string) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "use application/json")
		return
	}
	var input struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Body string `json:"body"`
	}
	if !readObject(w, r, &input) {
		writeError(w, http.StatusBadRequest, "expected a JSON comment")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Body = strings.TrimSpace(input.Body)
	if !commentIDPattern.MatchString(input.ID) || utf8.RuneCountInString(input.Name) > 40 || input.Body == "" || utf8.RuneCountInString(input.Body) > 800 {
		writeError(w, http.StatusBadRequest, "provide a comment ID, an optional name of up to 40 characters, and a comment of 1 to 800 characters")
		return
	}
	incoming := comment{
		ID: input.ID, ArticleID: article, Name: input.Name, Body: input.Body,
		Status: commentPending, CreatedAt: time.Now().UTC(),
	}
	queued, err := s.store.addComment(slug, incoming, s.telegram != nil && s.telegram.cfg != nil)
	switch {
	case errors.Is(err, errSiteMissing):
		writeError(w, http.StatusNotFound, "comments are disabled for this source")
	case errors.Is(err, errCommentConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errCommentsBusy):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save comment")
	default:
		if queued {
			s.telegram.wakeDelivery()
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"id": input.ID})
	}
}

func (s *hostingHandler) updateCommentSettings(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !readObject(w, r, &input) || input.Enabled == nil {
		writeError(w, http.StatusBadRequest, "expected a boolean enabled value")
		return
	}
	entry, err := s.store.setCommentsEnabled(entry.Slug, *input.Enabled)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save comment settings")
		return
	}
	s.telegram.wakeDelivery()
	writeJSON(w, http.StatusOK, s.view(entry))
}

type siteCommentItem struct {
	comment
	SiteSlug   string `json:"siteSlug"`
	SiteName   string `json:"siteName,omitempty"`
	SiteSource string `json:"siteSource"`
}

type siteCommentModerationPage struct {
	Comments []siteCommentItem `json:"comments"`
	Counts   commentCountsView `json:"counts"`
	Total    int               `json:"total"`
}

func (s *hostingHandler) listAllCommentsForReview(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	switch status {
	case "":
		status = commentPending
	case commentPending, commentApproved, commentHidden, "all":
	default:
		writeError(w, http.StatusBadRequest, "invalid comment status")
		return
	}
	siteFilter := strings.TrimSpace(r.URL.Query().Get("site"))
	if siteFilter != "" && !validSlug(siteFilter) {
		writeError(w, http.StatusBadRequest, "invalid site filter")
		return
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	entries := s.visibleEntries(accessForRequest(r))
	var counts commentCountsView
	matched := make([]siteCommentItem, 0)
	for _, entry := range entries {
		if siteFilter != "" && entry.Slug != siteFilter {
			continue
		}
		for _, c := range entry.Comments {
			switch c.Status {
			case commentPending:
				counts.Pending++
			case commentApproved:
				counts.Approved++
			case commentHidden:
				counts.Hidden++
			}
			if status != "all" && c.Status != status {
				continue
			}
			if query != "" &&
				!strings.Contains(strings.ToLower(c.Body), query) &&
				!strings.Contains(strings.ToLower(c.Name), query) &&
				!strings.Contains(strings.ToLower(c.ArticleID), query) &&
				!strings.Contains(strings.ToLower(entry.Slug), query) &&
				!strings.Contains(strings.ToLower(entry.DisplayName), query) {
				continue
			}
			matched = append(matched, siteCommentItem{
				comment:    c,
				SiteSlug:   entry.Slug,
				SiteName:   entry.DisplayName,
				SiteSource: entry.Source,
			})
		}
	}

	// Sort newest comments first across all matching sites.
	for i := 1; i < len(matched); i++ {
		for j := i; j > 0 && matched[j].CreatedAt.After(matched[j-1].CreatedAt); j-- {
			matched[j], matched[j-1] = matched[j-1], matched[j]
		}
	}
	total := len(matched)
	if len(matched) > commentPageSize {
		matched = matched[:commentPageSize]
	}
	writeJSON(w, http.StatusOK, siteCommentModerationPage{
		Comments: matched,
		Counts:   counts,
		Total:    total,
	})
}

func (s *hostingHandler) listCommentsForReview(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "":
		status = commentPending
	case commentPending, commentApproved, commentHidden:
	default:
		writeError(w, http.StatusBadRequest, "invalid comment status")
		return
	}
	writeCommentPage(w, r, entry, "", status)
}

func writeCommentPage(w http.ResponseWriter, r *http.Request, entry site, article, status string) {
	before := r.URL.Query().Get("before")
	if before != "" && !commentIDPattern.MatchString(before) {
		writeError(w, http.StatusBadRequest, "invalid comment cursor")
		return
	}
	writeJSON(w, http.StatusOK, listComments(entry, article, status, before))
}

func (s *hostingHandler) reviewComment(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.visibleSite(r)
	if !ok {
		writeError(w, http.StatusNotFound, errSiteMissing.Error())
		return
	}
	var input struct {
		Status         string `json:"status"`
		ExpectedStatus string `json:"expectedStatus,omitempty"`
	}
	if !commentIDPattern.MatchString(r.PathValue("id")) || !readObject(w, r, &input) ||
		(input.Status != commentApproved && input.Status != commentHidden) ||
		(input.ExpectedStatus != "" && input.ExpectedStatus != commentPending && input.ExpectedStatus != commentApproved && input.ExpectedStatus != commentHidden) {
		writeError(w, http.StatusBadRequest, "expected an approved or hidden status for a comment ID")
		return
	}
	current, err := s.store.setCommentStatus(entry.Slug, r.PathValue("id"), input.Status, input.ExpectedStatus)
	switch {
	case errors.Is(err, errCommentMissing), errors.Is(err, errSiteMissing):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errCommentChanged):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "comment_status_changed", "error": "留言状态已更新。", "status": current})
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not review comment")
	default:
		s.telegram.wakeDelivery()
		writeJSON(w, http.StatusOK, map[string]string{"status": current})
	}
}
