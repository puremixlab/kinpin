package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestSwarmProxyOnlyUpgradesTheKinpinRoot(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Connection") != "Upgrade" || r.URL.Path != "/" {
			t.Error("Kubo did not receive the root WebSocket upgrade")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("Kinpin credentials were forwarded to the swarm listener")
		}
		w.WriteHeader(http.StatusTeapot)
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	base, _ := url.Parse("https://pin.example")
	s := &hostingHandler{cfg: config{baseURL: base}, admin: http.NewServeMux(), swarmProxy: newSwarmProxy(target, upstream.Client().Transport)}
	s.admin.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	for _, tc := range []struct {
		url     string
		upgrade bool
		want    int
	}{
		{"https://pin.example/", true, http.StatusTeapot},
		{"https://pin.example/", false, http.StatusOK},
		{"https://pin.example/healthz", true, http.StatusNotFound},
		{"https://elsewhere.example/", true, http.StatusNotFound},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.upgrade {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Authorization", "Bearer example")
			r.Header.Set("Cookie", "session=example")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("GET %s (upgrade %t) = %d, want %d", tc.url, tc.upgrade, w.Code, tc.want)
		}
	}
}
