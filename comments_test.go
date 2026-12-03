package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommentsAcrossGatewayOrigins(t *testing.T) {
	const (
		ipns        = "k51qzi5uqu5dibskauhaqkm0kc5esm5p4v5nu7xvy9zfjnybyqydc73qi5g16w"
		id          = "12345678-1234-4234-8234-123456789abc"
		article     = "4C4C23E3-B5E9-467A-A124-0AE43F34C7A7"
		managerPath = "/api/v1/sites/example/comments"
		firstOrigin = "https://first-gateway.example"
		otherOrigin = "https://other-gateway.example"
	)
	for _, source := range []string{"example.eth", "ipns://" + ipns} {
		t.Run(source, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "sites.sqlite")
			store := openTestSiteStore(t, file)
			canonical, err := normalizeSource(source)
			if err != nil {
				t.Fatal(err)
			}
			stale, _, err := store.add("example", canonical)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.add("another-site", canonical); err != nil {
				t.Fatal(err)
			}
			ownerToken := "kp_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
			hash, _ := customerTokenHash(ownerToken)
			if err := store.setToken("example", storedSiteToken{hash: hash}); err != nil {
				t.Fatal(err)
			}
			base, err := url.Parse("https://hosting.example")
			if err != nil {
				t.Fatal(err)
			}
			h := newHandler(config{baseURL: base, token: strings.Repeat("m", 32)}, store, newTracker(store, &testNode{}, time.Minute, time.Minute), http.DefaultTransport)
			request := func(method, path, origin, token, payload string, want int) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, base.String()+path, strings.NewReader(payload))
				r.Header.Set("Origin", origin)
				if payload != "" {
					r.Header.Set("Content-Type", "application/json")
				}
				if token != "" {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				if method == http.MethodOptions {
					r.Header.Set("Access-Control-Request-Method", "POST")
					r.Header.Set("Access-Control-Request-Headers", "content-type")
				}
				out := httptest.NewRecorder()
				h.ServeHTTP(out, r)
				if out.Code != want {
					t.Fatalf("%s %s got %d, want %d: %s", method, path, out.Code, want, out.Body.String())
				}
				return out
			}
			thread := "/api/v1/comments/example/" + url.PathEscape(source) + "/" + article
			request(http.MethodGet, thread, firstOrigin, "", "", http.StatusNotFound)
			request(http.MethodPut, managerPath+"/settings", "", ownerToken, `{"enabled":true}`, http.StatusOK)
			preflight := request(http.MethodOptions, thread, firstOrigin, "", "", http.StatusNoContent)
			if preflight.Header().Get("Access-Control-Allow-Origin") != "*" ||
				!strings.Contains(preflight.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
				t.Fatalf("preflight does not allow anonymous JSON comments: %v", preflight.Header())
			}
			payload := `{"id":"` + id + `","name":"读者","body":"来自另一个网关的留言"}`
			request(http.MethodPost, thread, firstOrigin, "", payload, http.StatusAccepted)
			request(http.MethodPost, thread, otherOrigin, "", payload, http.StatusAccepted)
			manager := request(http.MethodGet, managerPath, otherOrigin, "", "", http.StatusUnauthorized)
			if manager.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("the moderation endpoint allowed a cross-origin request")
			}
			request(http.MethodGet, "/api/v1/sites/another-site/comments", "", ownerToken, "", http.StatusNotFound)

			read := func(path, origin, token string) []comment {
				t.Helper()
				out := request(http.MethodGet, path, origin, token, "", http.StatusOK)
				if origin != "" && out.Header().Get("Access-Control-Allow-Origin") != "*" {
					t.Fatalf("missing CORS permission for %s", origin)
				}
				var page commentPage
				if err := json.Unmarshal(out.Body.Bytes(), &page); err != nil {
					t.Fatal(err)
				}
				return page.Comments
			}
			if comments := read(thread, otherOrigin, ""); len(comments) != 0 {
				t.Fatal("unreviewed comments are public")
			}
			if pending := read(managerPath, "", ownerToken); len(pending) != 1 || pending[0].ID != id {
				t.Fatalf("retries must create one pending comment: %+v", pending)
			}
			request(http.MethodPut, managerPath+"/"+id, "", ownerToken, `{"status":"approved"}`, http.StatusOK)
			if err := store.saveSync(stale); err != nil {
				t.Fatal(err)
			}
			for _, origin := range []string{firstOrigin, otherOrigin} {
				public := read("/api/v1/comments/example/"+canonical+"/"+article, origin, "")
				if len(public) != 1 || public[0].Body != "来自另一个网关的留言" {
					t.Fatalf("wrong thread for %s: %+v", origin, public)
				}
			}
			request(http.MethodGet, strings.Replace(thread, "/example/", "/another-site/", 1), otherOrigin, "", "", http.StatusNotFound)
			reopened := openTestSiteStore(t, file)
			saved, _ := reopened.get("example")
			if !saved.CommentsEnabled || len(saved.Comments) != 1 || saved.Comments[0].Status != commentApproved {
				t.Fatalf("comment changes were not saved: %+v", saved.Comments)
			}
			request(http.MethodPut, managerPath+"/"+id, "", ownerToken, `{"status":"hidden"}`, http.StatusOK)
			if comments := read(thread, firstOrigin, ""); len(comments) != 0 {
				t.Fatal("hidden comment is still public")
			}
		})
	}
}

func TestCrossSiteCommentsModerationAPI(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sites.sqlite")
	store := openTestSiteStore(t, file)
	if _, _, err := store.add("alpha", "alpha.eth"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.add("beta", "beta.eth"); err != nil {
		t.Fatal(err)
	}
	ownerToken := "kp_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	hash, _ := customerTokenHash(ownerToken)
	if err := store.setToken("alpha", storedSiteToken{hash: hash}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.setCommentsEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.setCommentsEnabled("beta", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.addComment("alpha", comment{
		ID: "11111111-1111-4111-8111-111111111111", ArticleID: "post-1", Name: "Alice", Body: "Alpha pending comment", Status: commentPending, CreatedAt: now.Add(-2 * time.Minute),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.addComment("beta", comment{
		ID: "22222222-2222-4222-8222-222222222222", ArticleID: "post-2", Name: "Bob", Body: "Beta pending comment", Status: commentPending, CreatedAt: now.Add(-1 * time.Minute),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.addComment("alpha", comment{
		ID: "33333333-3333-4333-8333-333333333333", ArticleID: "post-3", Name: "Cara", Body: "Alpha approved", Status: commentApproved, CreatedAt: now,
	}, false); err != nil {
		t.Fatal(err)
	}

	base, _ := url.Parse("https://hosting.example")
	adminToken := strings.Repeat("m", 32)
	h := newHandler(config{baseURL: base, token: adminToken}, store, newTracker(store, &testNode{}, time.Minute, time.Minute), http.DefaultTransport)

	getMod := func(tok, query string, want int) siteCommentModerationPage {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, base.String()+"/api/v1/sites/comments"+query, nil)
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if out.Code != want {
			t.Fatalf("GET /api/v1/sites/comments%s got %d, want %d: %s", query, out.Code, want, out.Body.String())
		}
		var page siteCommentModerationPage
		if want == http.StatusOK {
			if err := json.Unmarshal(out.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
		}
		return page
	}

	getMod("", "", http.StatusUnauthorized)

	// Admin sees newest pending comments across both sites.
	allPending := getMod(adminToken, "?status=pending", http.StatusOK)
	if len(allPending.Comments) != 2 || allPending.Comments[0].SiteSlug != "beta" || allPending.Comments[1].SiteSlug != "alpha" ||
		allPending.Counts.Pending != 2 || allPending.Counts.Approved != 1 {
		t.Fatalf("unexpected admin cross-site moderation payload: %+v", allPending)
	}

	// Query filter matches across body/name/article/site.
	filtered := getMod(adminToken, "?status=all&q=Alice", http.StatusOK)
	if len(filtered.Comments) != 1 || filtered.Comments[0].SiteSlug != "alpha" {
		t.Fatalf("expected Alice comment only, got %+v", filtered.Comments)
	}

	// Site token owner only sees their own site's comments.
	ownerPending := getMod(ownerToken, "?status=pending", http.StatusOK)
	if len(ownerPending.Comments) != 1 || ownerPending.Comments[0].SiteSlug != "alpha" || ownerPending.Counts.Pending != 1 {
		t.Fatalf("owner must only see alpha comments, got %+v", ownerPending)
	}
}
