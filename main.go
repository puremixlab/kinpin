package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type config struct {
	listen           string
	baseURL          *url.URL
	publicHostSuffix string
	ensGatewayDomain string
	token            string
	adminUsername    string
	adminPassword    string
	stateFile        string
	sqliteFile       string
	socialFile       string
	rpcURL           *url.URL
	storage          storageSyncConfig
	gatewayURL       *url.URL
	gatewayHost      string
	swarmWebSocket   bool
	interval         time.Duration
	syncTimeout      time.Duration
	socialProviders  map[string]oauthCredentials
	brand            *brandState
	siteTokenVault   *secretVault
	telegram         *telegramConfig
	telegramWebhook  *url.URL
	telegramVault    *telegramVault
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "export-sites" {
		if len(os.Args) != 4 {
			log.Fatal("usage: kinpage-hosting export-sites DATABASE OUTPUT.json")
		}
		if err := exportSites(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	cfg, err := readConfig()
	if err == nil {
		err = run(cfg)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func run(cfg config) error {
	if err := os.MkdirAll(filepath.Dir(cfg.stateFile), 0o700); err != nil {
		return err
	}
	store, err := openStore(cfg.sqliteFile, cfg.stateFile)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := cfg.storage.prepareScratch(); err != nil {
		return fmt.Errorf("prepare quota storage: %w", err)
	}
	cfg.siteTokenVault, err = openSecretVault(cfg.sqliteFile+".site-token.key", store.hasSavedSiteTokens())
	if err != nil {
		log.Printf("Site token viewing unavailable: %v", err)
	}
	if cfg.telegramWebhook != nil {
		cfg.telegramVault, err = openTelegramVault(cfg.sqliteFile+".telegram.key", store.hasSiteTelegramBots())
		if err != nil {
			log.Printf("Site Telegram bot setup unavailable: %v", err)
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 30 * time.Second
	defer transport.CloseIdleConnections()

	rpcTransport := transport.Clone()
	rpcTransport.ResponseHeaderTimeout = cfg.syncTimeout
	defer rpcTransport.CloseIdleConnections()

	node := &kuboNode{
		rpcURL: cfg.rpcURL, gatewayURL: cfg.gatewayURL, gatewayHost: cfg.gatewayHost, storage: cfg.storage,
		client: &http.Client{Transport: rpcTransport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	tracker := newTracker(store, node, cfg.interval, cfg.syncTimeout)
	handler := newHandler(cfg, store, tracker, transport)
	if cfg.swarmWebSocket {
		peerCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		peerID, err := node.swarmPeerID(peerCtx)
		cancel()
		if err != nil {
			log.Printf("Kubo swarm WebSocket unavailable: %v", err)
		} else {
			handler.swarmPeerID = peerID
			handler.swarmProxy = newSwarmProxy(&url.URL{Scheme: "http", Host: "127.0.0.1:4002"}, transport)
		}
	}
	server := &http.Server{
		Addr: cfg.listen, Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 * 1024,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	trackerDone := make(chan struct{})
	go func() {
		defer close(trackerDone)
		tracker.run(ctx)
	}()
	telegramDone := make(chan struct{})
	go func() {
		defer close(telegramDone)
		if handler.telegram != nil {
			handler.telegram.run(ctx)
		}
	}()
	serverDone := make(chan error, 1)
	go func() {
		log.Printf("Kinpage Hosting listening on %s for %s", cfg.listen, cfg.baseURL.Host)
		serverDone <- server.ListenAndServe()
	}()

	select {
	case err := <-serverDone:
		cancel()
		<-trackerDone
		<-telegramDone
		return err
	case <-ctx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		err := server.Shutdown(shutdownCtx)
		if err != nil {
			_ = server.Close()
		}
		<-trackerDone
		<-telegramDone
		return err
	}
}

func readConfig() (config, error) {
	cfg := config{
		listen:        getenv("KINPAGE_HOSTING_LISTEN", "127.0.0.1:8790"),
		stateFile:     getenv("KINPAGE_HOSTING_STATE_FILE", "data/sites.json"),
		token:         os.Getenv("KINPAGE_HOSTING_TOKEN"),
		adminUsername: strings.TrimSpace(getenv("KINPIN_ADMIN_USERNAME", "admin")),
		adminPassword: os.Getenv("KINPIN_ADMIN_PASSWORD"),
		gatewayHost:   getenv("KINPAGE_HOSTING_KUBO_GATEWAY_HOST", "kinpage-sites.internal"),
	}
	if cfg.adminUsername == "" || len(cfg.adminUsername) > 64 {
		return config{}, errors.New("KINPIN_ADMIN_USERNAME must be 1 to 64 characters")
	}
	cfg.socialFile = filepath.Join(filepath.Dir(cfg.stateFile), "social.json")
	brandingFile := filepath.Join(filepath.Dir(cfg.stateFile), "branding.json")
	cfg.sqliteFile = getenv("KINPIN_SQLITE_FILE", strings.TrimSuffix(cfg.stateFile, ".json")+".sqlite")
	if err := checkSiteDBPath(cfg.sqliteFile, cfg.socialFile, brandingFile); err != nil {
		return config{}, err
	}
	if len(cfg.token) < 32 || strings.IndexAny(cfg.token, " \t\r\n") >= 0 {
		return config{}, errors.New("KINPAGE_HOSTING_TOKEN must have at least 32 characters and no whitespace")
	}
	var err error
	cfg.baseURL, err = originEnv("KINPAGE_HOSTING_BASE_URL", "http://localhost:8790")
	if err != nil {
		return config{}, err
	}
	if net.ParseIP(cfg.baseURL.Hostname()) != nil {
		return config{}, errors.New("KINPAGE_HOSTING_BASE_URL must use a DNS host")
	}
	if len(cfg.baseURL.Hostname()) > 253 {
		return config{}, errors.New("KINPAGE_HOSTING_BASE_URL host exceeds 253 characters")
	}
	for _, label := range strings.Split(cfg.baseURL.Hostname(), ".") {
		if label != strings.ToLower(label) || !labelPattern.MatchString(label) {
			return config{}, errors.New("KINPAGE_HOSTING_BASE_URL must use a lowercase DNS host")
		}
	}
	cfg.telegramWebhook, err = readTelegramWebhookURL(cfg.baseURL)
	if err != nil {
		return config{}, err
	}
	cfg.telegram, err = readTelegramConfig(cfg.telegramWebhook)
	if err != nil {
		return config{}, err
	}
	cfg.socialProviders, err = readSocialConfig(cfg.baseURL)
	if err != nil {
		return config{}, err
	}
	cfg.publicHostSuffix = os.Getenv("KINPAGE_HOSTING_PUBLIC_HOST_SUFFIX")
	cfg.ensGatewayDomain = os.Getenv("KINPAGE_HOSTING_ENS_GATEWAY_DOMAIN")
	if cfg.ensGatewayDomain != "" {
		if !strings.Contains(cfg.ensGatewayDomain, ".") || len(cfg.ensGatewayDomain) > 189 ||
			net.ParseIP(cfg.ensGatewayDomain) != nil || cfg.ensGatewayDomain == cfg.baseURL.Hostname() {
			return config{}, errors.New("KINPAGE_HOSTING_ENS_GATEWAY_DOMAIN must be a separate DNS domain")
		}
		for _, label := range strings.Split(cfg.ensGatewayDomain, ".") {
			if !labelPattern.MatchString(label) {
				return config{}, errors.New("KINPAGE_HOSTING_ENS_GATEWAY_DOMAIN must use lowercase DNS labels")
			}
		}
	}
	suffix := cfg.hostedSuffix()
	if !strings.HasPrefix(suffix, ".") && !strings.HasPrefix(suffix, "--") {
		return config{}, errors.New("KINPAGE_HOSTING_PUBLIC_HOST_SUFFIX must begin with . or --")
	}
	longestHost := strings.Repeat("a", maxSlugLength+2+snapshotIDLength) + suffix
	if len(longestHost) > 253 {
		return config{}, errors.New("hosted snapshot name exceeds 253 characters")
	}
	for _, label := range strings.Split(longestHost, ".") {
		if !labelPattern.MatchString(label) {
			return config{}, errors.New("KINPAGE_HOSTING_PUBLIC_HOST_SUFFIX must produce valid lowercase DNS names")
		}
	}
	cfg.rpcURL, err = originEnv("KINPAGE_HOSTING_KUBO_RPC", "http://127.0.0.1:5001")
	if err != nil {
		return config{}, err
	}
	cfg.storage, err = readStorageSyncConfig(cfg.rpcURL, filepath.Dir(cfg.sqliteFile))
	if err != nil {
		return config{}, err
	}
	cfg.gatewayURL, err = originEnv("KINPAGE_HOSTING_KUBO_GATEWAY", "http://127.0.0.1:8080")
	if err != nil {
		return config{}, err
	}
	cfg.swarmWebSocket = getenv("KINPIN_SWARM_WEBSOCKET", "false") == "true"
	cfg.interval, err = durationEnv("KINPAGE_HOSTING_CHECK_INTERVAL", "1m")
	if err != nil {
		return config{}, err
	}
	cfg.syncTimeout, err = durationEnv("KINPAGE_HOSTING_SYNC_TIMEOUT", "3m")
	if err != nil {
		return config{}, err
	}
	brandDefaults, err := readBranding()
	if err != nil {
		return config{}, err
	}
	cfg.brand, err = openBrandState(brandingFile, cfg.ensGatewayDomain, brandDefaults)
	if err != nil {
		return config{}, fmt.Errorf("read branding: %w", err)
	}
	return cfg, nil
}

func (cfg config) hostedSuffix() string {
	if cfg.publicHostSuffix != "" {
		return cfg.publicHostSuffix
	}
	return "." + cfg.baseURL.Hostname()
}

func originEnv(name, fallback string) (*url.URL, error) {
	u, err := url.Parse(getenv(name, fallback))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("%s must be an HTTP or HTTPS origin", name)
	}
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

func durationEnv(name, fallback string) (time.Duration, error) {
	duration, err := time.ParseDuration(getenv(name, fallback))
	if err != nil || duration < time.Second {
		return 0, fmt.Errorf("%s must be a duration of at least 1s", name)
	}
	return duration, nil
}

func getenv(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
