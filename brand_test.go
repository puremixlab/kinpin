package main

import (
	"encoding/json"
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBrandSettingsRequireAdminAndPersist(t *testing.T) {
	const (
		origin   = "https://pin.example"
		admin    = "administrator-token-for-test-only"
		siteKey  = "kp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		brandAPI = "/api/v1/admin/brand"
	)
	base, _ := url.Parse(origin)
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	dir := t.TempDir()
	sites, err := openStore(filepath.Join(dir, "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sites.add("sample", "example.eth"); err != nil {
		t.Fatal(err)
	}
	hash, _ := customerTokenHash(siteKey)
	if err := sites.setToken("sample", hash); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "branding.json")
	defaults := branding{name: "Hosted Sites"}
	brand, err := openBrandState(file, "gateway.example", defaults)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{baseURL: base, gatewayURL: gateway, token: admin, brand: brand}
	handler := newHandler(cfg, sites, nil, nil)
	request := func(method, path, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d, expected %d: %s", method, path, res.Code, status, res.Body)
		}
		return res
	}
	request(http.MethodGet, brandAPI, "", "", http.StatusUnauthorized)
	request(http.MethodGet, brandAPI, siteKey, "", http.StatusForbidden)
	request(http.MethodPut, brandAPI, siteKey, `{"name":"Invalid change"}`, http.StatusForbidden)

	name := "海风 & <Studio>"
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8"/></svg>`
	body, _ := json.Marshal(brandUpdate{
		Name: name, Color: "#225FB5", Logo: &brandUpload{Filename: "mark.svg", Data: []byte(svg)},
	})
	saved := request(http.MethodPut, brandAPI, admin, string(body), http.StatusOK)
	var details brandDetails
	if err := json.Unmarshal(saved.Body.Bytes(), &details); err != nil || !details.UploadedLogo ||
		details.Color != "#225fb5" || details.LogoURL != "/brand/logo" || details.IconURL != "/brand/favicon" {
		t.Fatalf("unexpected branding response: %s", saved.Body)
	}
	for _, path := range []string{"/", "/sites/", "/activate", "/console", "/admin"} {
		res := request(http.MethodGet, path, "", "", http.StatusOK)
		markup := res.Body.String()
		for _, expected := range []string{html.EscapeString(name), `href="/brand.css"`, `src="/brand/logo"`, `href="/brand/favicon"`} {
			if !strings.Contains(markup, expected) || strings.Contains(markup, name) {
				t.Errorf("%s did not safely render the saved brand", path)
			}
		}
		if path == "/admin" && res.Header().Get("X-Robots-Tag") != "noindex" {
			t.Error("super administrator sign-in was indexable")
		}
	}
	for _, path := range []string{"/brand/logo", "/brand/favicon"} {
		res := request(http.MethodGet, path, "", "", http.StatusOK)
		if res.Body.String() != svg || res.Header().Get("Content-Type") != "image/svg+xml" ||
			!strings.Contains(res.Header().Get("Content-Security-Policy"), "sandbox; default-src 'none'") {
			t.Fatal("uploaded SVG is not served as an isolated image")
		}
	}
	css := request(http.MethodGet, "/brand.css", "", "", http.StatusOK)
	if !strings.Contains(css.Body.String(), "--brand-fill: #225fb5;") {
		t.Fatal("saved color did not reach the brand stylesheet")
	}
	request(http.MethodPut, brandAPI, admin, `{"name":"New","color":"red;"}`, http.StatusBadRequest)
	request(http.MethodPut, brandAPI, admin, "null", http.StatusBadRequest)
	badImage, _ := json.Marshal(brandUpdate{
		Logo: &brandUpload{Filename: "invalid.svg", Data: []byte("<html>not an image</html>")},
	})
	request(http.MethodPut, brandAPI, admin, string(badImage), http.StatusBadRequest)

	restored, err := openBrandState(file, "gateway.example", defaults)
	if err != nil || restored.details() != details || string(restored.theme().logo.Data) != svg {
		t.Fatalf("brand settings did not survive reopening: %v", err)
	}
	cfg.brand = restored
	handler = newHandler(cfg, sites, nil, nil)
	request(http.MethodPut, brandAPI, admin, `{"resetLogo":true}`, http.StatusOK)
	reset := request(http.MethodGet, "/console", "", "", http.StatusOK)
	if !strings.Contains(reset.Body.String(), "Hosted Sites") || strings.Contains(reset.Body.String(), "/brand.css") {
		t.Fatal("reset did not restore the deployment defaults")
	}
	request(http.MethodGet, "/brand/logo", "", "", http.StatusNotFound)
}

func TestBrandPaletteKeepsButtonAndLinkTextReadable(t *testing.T) {
	paper, _ := parseBrandColor("#f7f6f1")
	contrast := func(a, b brandRGB) float64 {
		first, second := a.luminance(), b.luminance()
		return (math.Max(first, second) + .05) / (math.Min(first, second) + .05)
	}
	for _, color := range []string{"#001844", "#727272", "#777777", "#ffa500", "#ffffff"} {
		fill, _ := parseBrandColor(color)
		css := buildBrandPalette(fill).css
		get := func(name string) brandRGB {
			t.Helper()
			value := regexp.MustCompile("--brand-" + name + ": (#[0-9a-f]{6});").FindSubmatch(css)
			if len(value) != 2 {
				t.Fatalf("palette omitted %s", name)
			}
			result, _ := parseBrandColor(string(value[1]))
			return result
		}
		if contrast(fill, get("foreground")) < 4.5 || contrast(get("fill-hover"), get("foreground")) < 4.5 ||
			contrast(paper, get("link")) < 4.5 {
			t.Errorf("palette %s has unreadable text", color)
		}
	}
}
