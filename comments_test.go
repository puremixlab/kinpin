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
		managerPath = "/api/v1/sites/puremix/comments"
		firstOrigin = "https://first-gateway.example"
		otherOrigin = "https://other-gateway.example"
	)
	for _, source := range []string{"puremix.eth", "ipns://" + ipns} {
		t.Run(source, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "sites.json")
			store, err := openStore(file)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := normalizeSource(source)
			if err != nil {
				t.Fatal(err)
			}
			stale, _, err := store.add("puremix", canonical)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.add("another-site", canonical); err != nil {
				t.Fatal(err)
			}
			ownerToken := "kp_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
			hash, _ := customerTokenHash(ownerToken)
			if err := store.setToken("puremix", hash); err != nil {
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
			thread := "/api/v1/comments/puremix/" + url.PathEscape(source) + "/" + article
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
				public := read("/api/v1/comments/puremix/"+canonical+"/"+article, origin, "")
				if len(public) != 1 || public[0].Body != "来自另一个网关的留言" {
					t.Fatalf("wrong thread for %s: %+v", origin, public)
				}
			}
			request(http.MethodGet, strings.Replace(thread, "/puremix/", "/another-site/", 1), otherOrigin, "", "", http.StatusNotFound)
			reopened, err := openStore(file)
			if err != nil {
				t.Fatal(err)
			}
			saved, _ := reopened.get("puremix")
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
