package core

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func Main(role string) {
	if err := launch(role); err != nil {
		log.Fatal(err)
	}
}
func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	return net.ParseIP(host).IsLoopback()
}

type coreConfig struct {
	mode, dsn, addr, origin string
	accounts                *accountSet
	modelServices           *modelServicesConfig
	studio, assistant       *FixedClient
	hops                    HopsProvider
	hopsModel               string
	hopsDailyLimit          int
	k1kn                    HopsProvider
	k1knModel               string
	k1knDailyLimit          int
	publicBearer            bool
	emailCookie             bool
	emailAuth               *emailAuthConfig
	hopsAccess, k1knAccess  modelAccess
	gpu                     *gpuConfig
	trial                   *trialConfig
	wallet                  *walletConfig
	registration            bool
	publicRegistration      *publicRegistrationConfig
	nodesEnabled            bool
	nodeGPUWindowsOnly      bool
	nodeGPUSuspended        bool
	nodeOperator            string
	nodeDownloads           map[string]nodeArtifact
}

func loadCoreConfig(role string) (coreConfig, error) {
	c := coreConfig{mode: env("CORE_MODE", modeDemo), dsn: os.Getenv("DATABASE_URL")}
	if c.mode != modeDemo && c.mode != modePrivate {
		return c, errors.New("CORE_MODE must be demo or private")
	}
	authMode := env("CORE_AUTH_MODE", authModeCookie)
	if authMode != authModeCookie && authMode != authModePublicBearer && authMode != authModeEmailCookie {
		return c, errors.New("CORE_AUTH_MODE must be cookie, public-bearer or email-cookie")
	}
	c.publicBearer = authMode == authModePublicBearer
	c.emailCookie = authMode == authModeEmailCookie
	publicAccounts := c.publicBearer || c.emailCookie
	if publicAccounts && c.mode != modePrivate {
		return c, errors.New("Public account modes require CORE_MODE=private")
	}
	if c.mode == modePrivate && strings.TrimSpace(c.dsn) == "" {
		return c, errors.New("DATABASE_URL is required in private mode")
	}
	if c.mode == modeDemo && os.Getenv("CORE_ACCOUNTS_FILE") != "" {
		return c, errors.New("CORE_ACCOUNTS_FILE requires CORE_MODE=private")
	}
	switch role {
	case "api":
		c.addr = env("CORE_ADDR", "127.0.0.1:8080")
		c.origin = strings.TrimRight(env("PLATFORM_ORIGIN", "http://localhost:3000"), "/")
		p, err := url.Parse(c.origin)
		if err != nil || p.Hostname() == "" || (p.Scheme != "http" && p.Scheme != "https") || p.User != nil || p.Path != "" || p.RawQuery != "" || p.ForceQuery || p.Fragment != "" {
			return c, errors.New("invalid PLATFORM_ORIGIN")
		}
		if publicAccounts && p.Scheme != "https" {
			return c, errors.New("Public account modes require HTTPS PLATFORM_ORIGIN")
		}
		delivery := os.Getenv("CORE_EMAIL_DELIVERY")
		ipTest := c.origin == ipTestOrigin && (delivery == "tencent-ses-ip-test" || delivery == "tencent-ses-ip-invite")
		if c.emailCookie && !ipTest && !isLoopback(p.Hostname()) && c.origin != "https://deepaichain.net" {
			return c, errors.New("email-cookie requires the approved independent origin or HTTPS loopback")
		}
		if (c.mode == modeDemo || p.Scheme != "https") && !isLoopback(p.Hostname()) {
			return c, errors.New("PLATFORM_ORIGIN requires HTTPS outside localhost; demo mode requires a loopback origin")
		}
		if c.mode == modePrivate {
			c.accounts, err = readAccounts(os.Getenv("CORE_ACCOUNTS_FILE"))
			if err != nil {
				return c, err
			}
		}
		if c.emailCookie {
			c.emailAuth, err = loadEmailAuthConfig(p, c.accounts)
			if err != nil {
				return c, err
			}
		}
		c.modelServices, err = loadModelServicesConfig(c.accounts, publicAccounts)
		if err != nil {
			return c, err
		}
		c.nodesEnabled, c.nodeOperator, err = loadNodeAccess(c.accounts, publicAccounts)
		if err != nil {
			return c, err
		}
		switch os.Getenv("CORE_NODE_GPU_ENABLED") {
		case "":
			c.nodeGPUSuspended = c.modelServices != nil // registry-only rollout is fail closed
		case "0":
			c.nodeGPUSuspended = true
		case "1":
			if !c.nodesEnabled {
				return c, errors.New("node GPU requires nodes enabled")
			}
		default:
			return c, errors.New("CORE_NODE_GPU_ENABLED must be 0 or 1")
		}
		c.nodeDownloads, err = loadApprovedWindowsRelease(os.Getenv("CORE_NODE_DOWNLOAD_DIR"), os.Getenv("CORE_WINDOWS_RELEASE_APPROVAL_SHA256"))
		if err != nil {
			return c, err
		}
		switch os.Getenv("CORE_NODE_GPU_WINDOWS_ONLY") {
		case "", "0":
		case "1":
			c.nodeGPUWindowsOnly = true
			if _, linux := c.nodeDownloads["linux"]; linux {
				return c, errors.New("Windows-only node rollout cannot serve Linux artifacts")
			}
		default:
			return c, errors.New("CORE_NODE_GPU_WINDOWS_ONLY must be 0 or 1")
		}
		if os.Getenv("CORE_WINDOWS_TEST_ACCOUNT") != "" {
			return c, errors.New("obsolete single-account Windows test approval cannot be used")
		}
		testDir, testPin, policy := os.Getenv("CORE_WINDOWS_TEST_DOWNLOAD_DIR"), os.Getenv("CORE_WINDOWS_TEST_APPROVAL_SHA256"), os.Getenv("CORE_WINDOWS_TEST_DISTRIBUTION_POLICY")
		if testDir != "" || testPin != "" || policy != "" {
			if len(c.nodeDownloads) != 0 || !publicAccounts || c.mode != modePrivate || strings.TrimSpace(c.dsn) == "" ||
				!c.nodesEnabled || !c.nodeGPUWindowsOnly || os.Getenv("CORE_NODE_GPU_ENABLED") != "1" ||
				policy != windowsTestPolicy {
				return c, errors.New("Windows test download requires exclusive public PostgreSQL and the approved multiuser opt-in policy")
			}
			c.nodeDownloads, err = loadApprovedWindowsTester(testDir, testPin, policy)
			if err != nil {
				return c, err
			}
		}
		if len(c.nodeDownloads) != 0 && !publicAccounts {
			return c, errors.New("approved Windows downloads require a public account mode")
		}
		if artifact, ok := c.nodeDownloads["windows"]; c.emailCookie && ok && !artifact.approvedForInternalWindows() {
			return c, errors.New("email-cookie Windows downloads require the approved signed installer or the dedicated CUDA unsigned-test package")
		}
		if c.nodeGPUSuspended && c.nodeDownloads["windows"].View.Profile == "cuda" {
			return c, errors.New("GPU-sealed rollout cannot serve CUDA installers")
		}
		c.wallet, c.registration, err = loadWalletAccess(c.accounts, c.publicBearer)
		if err != nil {
			return c, err
		}
		if !c.emailCookie {
			c.publicRegistration, err = loadPublicRegistration(c.accounts, c.wallet, c.publicBearer)
			if err != nil {
				return c, err
			}
		}
		c.gpu, err = loadGPUConfig(c.accounts)
		if err != nil {
			return c, err
		}
		c.trial, err = loadTrialConfig(c.accounts, c.publicBearer)
		if err != nil {
			return c, err
		}
		if (c.nodesEnabled || c.publicRegistration != nil || c.emailCookie) && (c.trial != nil || c.gpu != nil) {
			return c, errors.New("current public registration or node execution requires historical GPU and trial providers to be disabled")
		}
		if !c.nodesEnabled && c.nodeDownloads["windows"].View.Profile == "cuda" {
			return c, errors.New("CUDA download requires enabled node execution")
		}
		if c.trial != nil && c.gpu != nil && c.trial.gpuCredentialTag == c.gpu.credentialTag {
			return c, errors.New("worker credentials must be distinct")
		}
	case "gateway":
		c.addr = env("GATEWAY_ADDR", "127.0.0.1:8081")
	case "worker":
	default:
		return c, errors.New("unknown core role")
	}
	if role != "worker" {
		host, port, err := net.SplitHostPort(c.addr)
		if err != nil || port == "" {
			return c, errors.New("invalid core listen address")
		}
		// The development Compose project explicitly opts into a nonpublished,
		// container-local binding. Never use this override for a public listener.
		containerDemo := role == "api" && os.Getenv("AETHER_DEMO") == "1" && net.ParseIP(host).IsUnspecified()
		if c.mode == modeDemo && !isLoopback(host) && !containerDemo {
			return c, errors.New("demo mode requires a loopback listen address")
		}
	}
	secret := os.Getenv("RUNTIME_SECRET")
	var err error
	c.studio, err = NewFixedClient(env("STUDIO_URL", "http://localhost:3001"), secret)
	if err != nil {
		return c, errors.New("invalid STUDIO_URL")
	}
	if role != "gateway" {
		c.assistant, err = NewFixedClient(env("ASSIST_URL", "http://127.0.0.1:8100"), secret)
		if err != nil {
			return c, errors.New("invalid ASSIST_URL")
		}
	}
	if c.mode == modePrivate && role != "gateway" {
		hopsKey := os.Getenv("HOPSAPI_API_KEY_FILE")
		k1knKey := os.Getenv("K1KN_API_KEY_FILE")
		if hopsKey != "" && k1knKey != "" {
			a, aErr := os.Stat(hopsKey)
			b, bErr := os.Stat(k1knKey)
			if (hopsKey == k1knKey) || (aErr == nil && bErr == nil && os.SameFile(a, b)) {
				return c, errors.New("model providers require separate credential files")
			}
		}
		c.hops, c.hopsModel, c.hopsDailyLimit, err = loadModelConfig("HOPSAPI", "10", NewHopsProvider)
		if err != nil {
			return c, err
		}
		c.k1kn, c.k1knModel, c.k1knDailyLimit, err = loadModelConfig("K1KN", "1", NewK1KNProvider)
		if err != nil {
			return c, err
		}
		if publicAccounts {
			started := time.Now().UTC()
			if c.hops != nil {
				c.hopsAccess, err = loadPublicModelAccess("HOPSAPI", c.accounts, started)
				if err != nil {
					return c, err
				}
				if c.hopsDailyLimit != 1 {
					return c, errors.New("public HOPSAPI_DAILY_MAX_REQUESTS must be 1")
				}
			}
			if c.k1kn != nil {
				c.k1knAccess, err = loadPublicModelAccess("K1KN", c.accounts, started)
				if err != nil {
					return c, err
				}
			}
		}
	}
	return c, nil
}

func loadModelConfig(prefix, defaultLimit string, factory func(string, string) (HopsProvider, error)) (HopsProvider, string, int, error) {
	keyFile, model := os.Getenv(prefix+"_API_KEY_FILE"), os.Getenv(prefix+"_MODEL")
	if keyFile == "" || model == "" {
		return nil, "", 0, nil
	}
	limit, err := strconv.Atoi(env(prefix+"_DAILY_MAX_REQUESTS", defaultLimit))
	if err != nil || limit < 1 || limit > 50 {
		return nil, "", 0, errors.New(prefix + "_DAILY_MAX_REQUESTS must be an integer from 1 to 50")
	}
	provider, err := factory(keyFile, model)
	if err != nil {
		return nil, "", 0, errors.New("invalid " + prefix + " key file or model configuration")
	}
	return provider, model, limit, nil
}

func launch(role string) error {
	cfg, err := loadCoreConfig(role)
	if err != nil {
		return err
	}
	return serveCore(role, cfg, nil)
}

func serveCore(role string, cfg coreConfig, wrap func(http.Handler) http.Handler) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var store Store
	var err error
	if cfg.dsn != "" {
		namespace := cfg.mode
		if cfg.emailCookie {
			namespace = authModeEmailCookie
		}
		store, err = OpenPGStoreMode(startup, cfg.dsn, namespace)
	} else {
		store, err = OpenFileStore(env("STATE_PATH", "./data/core.json"))
	}
	if err != nil {
		return errors.New("failed to initialize core state store (check configured path or PostgreSQL and migrations)")
	}
	defer store.Close()
	engine := &Engine{
		Store: store, Runtime: cfg.studio, Assistant: cfg.assistant,
		Hops: cfg.hops, HopsModel: cfg.hopsModel, HopsDailyLimit: cfg.hopsDailyLimit,
		K1KN: cfg.k1kn, K1KNModel: cfg.k1knModel, K1KNDailyLimit: cfg.k1knDailyLimit,
		publicModelMode: cfg.publicBearer || cfg.emailCookie, emailCookie: cfg.emailCookie, hopsAccess: cfg.hopsAccess, k1knAccess: cfg.k1knAccess,
	}
	if role == "worker" {
		engine.RunWorker(ctx)
		return nil
	}
	if role == "gateway" {
		return serve(ctx, cfg.addr, gateway(engine))
	}
	if cfg.modelServices != nil {
		if err := validateStoredModelCredentials(startup, store, cfg.modelServices.cipher); err != nil {
			return errors.New("model-service credential storage authentication failed")
		}
	}
	if cfg.emailAuth != nil && cfg.emailAuth.operatorEmail != "" {
		pg := store.(*PGStore)
		entry := cfg.accounts.users[cfg.emailAuth.operatorUsername]
		if err := pg.provisionEmailOperator(startup, cfg.emailAuth.operatorEmail, entry, engine.now()); err != nil {
			return errors.New("failed to provision the configured email operator")
		}
	}
	if err := cfg.accounts.grantInitialPoints(startup, store, engine.now()); err != nil {
		return errors.New("failed to initialize private tenant point grants")
	}
	cancel()
	if !strings.EqualFold(os.Getenv("CORE_INLINE_WORKER"), "false") {
		workerCtx, workerCancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); engine.RunWorker(workerCtx) }()
		defer func() { workerCancel(); <-done }()
	}
	log.Printf("core API started in %s mode; payment integrations are disabled", cfg.mode)
	api := &API{Engine: engine, ModelServices: cfg.modelServices, Assistant: cfg.assistant, Studio: cfg.studio, Origin: cfg.origin, PrivateAccounts: cfg.accounts, PublicBearer: cfg.publicBearer, EmailAuth: cfg.emailAuth, GPU: cfg.gpu, Trial: cfg.trial, Wallet: cfg.wallet, RegistrationEnabled: cfg.registration, PublicRegistration: cfg.publicRegistration, NodesEnabled: cfg.nodesEnabled, NodeGPUWindowsOnly: cfg.nodeGPUWindowsOnly, NodeGPUSuspended: cfg.nodeGPUSuspended, NodeOperator: cfg.nodeOperator, NodeDownloads: cfg.nodeDownloads}
	if pg, ok := store.(*PGStore); api.publicAccounts() && ok {
		reviewCtx, stopReview := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			pg.runModelBillingReview(reviewCtx)
		}()
		defer func() { stopReview(); <-done }()
	}
	if pg, ok := store.(*PGStore); api.emailMode() && ok {
		historyCtx, stopHistory := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			api.runDeviceSessionHistory(historyCtx, pg)
		}()
		defer func() { stopHistory(); <-done }()
	}
	handler := api.Handler()
	if wrap != nil {
		handler = wrap(handler)
	}
	return serve(ctx, cfg.addr, handler)
}
func serve(ctx context.Context, addr string, h http.Handler) error {
	// SSE streams use the request context, not a short global write timeout.
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 * 1024, BaseContext: func(_ net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { log.Printf("core serving on %s", addr); done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return srv.Shutdown(shut)
	}
}
