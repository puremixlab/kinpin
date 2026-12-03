package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	adminSessionLifetime = 8 * time.Hour
	adminSessionLimit    = 256
	adminCookieKind      = "admin-session"
	adminMaxFailures     = 5
	adminLockDuration    = 30 * time.Second
)

type adminSession struct {
	username  string
	ref       string
	expiresAt time.Time
}

type adminSessionView struct {
	Username string `json:"username"`
	Ref      string `json:"ref"`
}

type adminAuth struct {
	username     string
	usernameHash [32]byte
	passwordHash [32]byte
	configured   bool
	mu           sync.Mutex
	sessions     map[string]adminSession
	failures     int
	blockedUntil time.Time
}

func newAdminAuth(cfg config) *adminAuth {
	username := strings.TrimSpace(cfg.adminUsername)
	if username == "" {
		username = "admin"
	}
	return &adminAuth{
		username:     username,
		usernameHash: sha256.Sum256([]byte(username)),
		passwordHash: sha256.Sum256([]byte(cfg.adminPassword)),
		configured:   cfg.adminPassword != "",
		sessions:     make(map[string]adminSession),
	}
}

func (s *hostingHandler) registerAdminAuth() {
	s.admin.HandleFunc("POST /api/v1/admin/login", s.adminLogin)
}

func (s *hostingHandler) currentAdminSession(r *http.Request) adminSession {
	key := s.readSocialCookie(r, adminCookieKind)
	if key == "" || s.adminAuth == nil {
		return adminSession{}
	}
	a := s.adminAuth
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[key]
	if !ok || !session.expiresAt.After(time.Now()) {
		delete(a.sessions, key)
		return adminSession{}
	}
	return session
}

func (s *hostingHandler) clearAdminSession(w http.ResponseWriter, r *http.Request) bool {
	if s.adminAuth == nil {
		return true
	}
	a := s.adminAuth
	a.mu.Lock()
	key := s.readSocialCookie(r, adminCookieKind)
	if current, ok := a.sessions[key]; ok && current.expiresAt.After(time.Now()) && r.Header.Get("X-Kinpin-Session") != current.ref {
		a.mu.Unlock()
		return false
	}
	delete(a.sessions, key)
	a.mu.Unlock()
	s.setSocialCookie(w, adminCookieKind, "", 0)
	return true
}

func (s *hostingHandler) adminLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.cfg.baseURL.String() {
		writeError(w, http.StatusForbidden, "sign in from the Kinpin origin")
		return
	}
	a := s.adminAuth
	if a == nil || !a.configured {
		writeErrorCode(w, http.StatusServiceUnavailable, "admin_unconfigured", "未配置管理员密码（KINPIN_ADMIN_PASSWORD）")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readObject(w, r, &body) {
		writeError(w, http.StatusBadRequest, "请输入管理员账号与密码")
		return
	}

	now := time.Now()
	a.mu.Lock()
	if !a.blockedUntil.IsZero() && now.Before(a.blockedUntil) {
		a.mu.Unlock()
		writeErrorCode(w, http.StatusTooManyRequests, "rate_limited", "登录尝试过于频繁，请稍后再试")
		return
	}
	if !a.blockedUntil.IsZero() && !now.Before(a.blockedUntil) {
		a.blockedUntil = time.Time{}
		a.failures = 0
	}

	uHash := sha256.Sum256([]byte(strings.TrimSpace(body.Username)))
	pHash := sha256.Sum256([]byte(body.Password))
	uMatch := subtle.ConstantTimeCompare(uHash[:], a.usernameHash[:]) == 1
	pMatch := subtle.ConstantTimeCompare(pHash[:], a.passwordHash[:]) == 1
	if !uMatch || !pMatch {
		a.failures++
		if a.failures >= adminMaxFailures {
			a.blockedUntil = now.Add(adminLockDuration)
			a.failures = 0
		}
		a.mu.Unlock()
		writeErrorCode(w, http.StatusUnauthorized, "invalid_credentials", "管理员账号或密码错误")
		return
	}

	a.failures = 0
	a.blockedUntil = time.Time{}
	delete(a.sessions, s.readSocialCookie(r, adminCookieKind))
	for k, existing := range a.sessions {
		if !existing.expiresAt.After(now) {
			delete(a.sessions, k)
		}
	}
	if len(a.sessions) >= adminSessionLimit {
		a.mu.Unlock()
		writeErrorCode(w, http.StatusTooManyRequests, "session_limit", "管理员会话数已达上限，请稍后再试")
		return
	}
	key := rand.Text()
	ref := rand.Text()
	a.sessions[key] = adminSession{
		username:  a.username,
		ref:       ref,
		expiresAt: now.Add(adminSessionLifetime),
	}
	a.mu.Unlock()

	s.setSocialCookie(w, adminCookieKind, key, adminSessionLifetime)
	writeJSON(w, http.StatusOK, struct {
		Session adminSessionView `json:"session"`
	}{
		Session: adminSessionView{Username: a.username, Ref: ref},
	})
}
