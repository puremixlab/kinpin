package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

func TestWalletSignInPreventsReplayAndScopesTheSite(t *testing.T) {
	const origin = "https://pin.ethna.me"
	const adminKey = "an-administrator-testing-token-32"
	baseURL, _ := url.Parse(origin)
	gateway, _ := url.Parse("http://127.0.0.1:8080")
	store, err := openStore(filepath.Join(t.TempDir(), "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{baseURL: baseURL, token: adminKey, gatewayURL: gateway}
	tr := newTracker(store, &testNode{}, time.Minute, time.Second)
	handler := newHandler(cfg, store, tr, nil)
	do := func(method, path, siteOrigin, auth string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, origin+path, bytes.NewReader(raw))
		r.Header.Set("Origin", siteOrigin)
		r.Header.Set("Authorization", auth)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, r)
		if res.Code != want {
			t.Fatalf("%s %s returned %d, wanted %d", method, path, res.Code, want)
		}
		return res
	}
	key := secp256k1.PrivKeyFromBytes([]byte{1})
	addr := "0x7e5f4552091a69125d5dfcb7b8c2659029395bdf"
	const walletPath = "/api/v1/sites/wallet"
	input := map[string]string{"address": addr, "chainId": "1"}
	do(http.MethodPost, walletPath+"/challenge", "https://elsewhere.example", "", input, http.StatusForbidden)
	signInChallenge := func() map[string]string {
		t.Helper()
		res := do(http.MethodPost, walletPath+"/challenge", origin, "", input, http.StatusOK)
		var out map[string]string
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out["message"], origin+" wants you to sign in with your Ethereum account:\n0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf") ||
			!strings.Contains(out["message"], "\nURI: "+origin+"\nVersion: 1\nChain ID: 1\nNonce: ") {
			t.Fatal("unexpected Sign-In with Ethereum message")
		}
		return out
	}
	signed := func(challenge map[string]string, privateKey *secp256k1.PrivateKey) map[string]string {
		compact := ecdsa.SignCompact(privateKey, personalMessageHash(challenge["message"]), false)
		ethSignature := append(append(make([]byte, 0, 65), compact[1:]...), compact[0])
		return map[string]string{"ticket": challenge["ticket"], "signature": "0x" + hex.EncodeToString(ethSignature)}
	}
	challenge := signInChallenge()
	do(http.MethodPost, walletPath+"/verify", origin, "", signed(challenge, secp256k1.PrivKeyFromBytes([]byte{2})), http.StatusUnauthorized)
	proof := signed(challenge, key)
	verified := do(http.MethodPost, walletPath+"/verify", origin, "", proof, http.StatusOK)
	var session map[string]string
	if err := json.Unmarshal(verified.Body.Bytes(), &session); err != nil || session["address"] != addr || session["token"] == "" {
		t.Fatalf("wallet proof did not return a scoped session: %v", err)
	}
	do(http.MethodPost, walletPath+"/verify", origin, "", proof, http.StatusUnauthorized)
	freshProof := signed(signInChallenge(), key)
	handler = newHandler(cfg, store, tr, nil)
	do(http.MethodPost, walletPath+"/verify", origin, "", freshProof, http.StatusUnauthorized)

	wallet := "Bearer " + session["token"]
	admin := "Bearer " + adminKey
	const sitesPath = "/api/v1/sites"
	empty := do(http.MethodGet, sitesPath, origin, wallet, nil, http.StatusOK)
	if strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatal("wallet without associated sites must see an empty list")
	}
	do(http.MethodPost, sitesPath, origin, admin, map[string]string{"slug": "old-site", "source": "old-site.eth"}, http.StatusCreated)
	do(http.MethodGet, sitesPath+"/old-site", origin, wallet, nil, http.StatusNotFound)
	do(http.MethodPut, sitesPath+"/old-site/wallet", origin, admin, map[string]string{"walletSession": session["token"]}, http.StatusOK)
	do(http.MethodGet, sitesPath+"/old-site", origin, wallet, nil, http.StatusOK)
	do(http.MethodPost, sitesPath+"/activation-codes", origin, wallet, nil, http.StatusForbidden)
}
