package core

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const cookieName = "aether_session" // SSH loopback only
const httpsCookieName = "__Host-aetherhub_session"
const tenantKey = "verifiedTenant"
const usernameKey = "verifiedUsername"
const sessionTTL = 24 * time.Hour
const publicBearerTTL = 15 * time.Minute
const authModeCookie = "cookie"
const authModePublicBearer = "public-bearer"

type API struct {
	Engine              *Engine
	ModelServices       *modelServicesConfig
	modelProbeGuard     loginThrottle
	Assistant           *FixedClient
	Studio              *FixedClient
	Origin              string
	PrivateAccounts     *accountSet
	PublicBearer        bool
	EmailAuth           *emailAuthConfig
	GPU                 *gpuConfig
	Trial               *trialConfig
	Wallet              *walletConfig
	RegistrationEnabled bool
	PublicRegistration  *publicRegistrationConfig
	publicSignupAuth    publicSignupThrottle
	NodesEnabled        bool
	NodeGPUWindowsOnly  bool
	NodeGPUSuspended    bool
	NodeOperator        string
	NodeDownloads       map[string]nodeArtifact
	appBrokerOnce       sync.Once
	appBroker           *appSessionBroker
	nodeExecGate        sync.Mutex
	chatRelay           chatHistoryRelay
	nodeStartThrottle   loginThrottle
	nodeApproveThrottle loginThrottle
	privateAuth         loginThrottle
	emailVerifyThrottle loginThrottle
	emailInviteThrottle loginThrottle
	emailStartThrottle  loginThrottle
	registrationAuth    loginThrottle
}

func tenantOf(c *gin.Context) string { return c.GetString(tenantKey) }

func (a *API) legacyGPUAvailable() bool {
	return !a.emailMode() && !a.NodesEnabled && a.PublicRegistration == nil
}

func (a *API) Handler() http.Handler {
	r := gin.New()
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		log.Print("core: request panic recovered")
		respondError(c, problem(500, "internal", "Internal operation failed"))
	}))
	_ = r.SetTrustedProxies(nil)
	r.NoRoute(func(c *gin.Context) { respondError(c, missing()) })
	r.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	if a.legacyGPUAvailable() {
		a.mountGPUWorker(r)
		a.mountTrialWorker(r)
	}
	routes := r.Group("/api")
	routes.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		isWrite := c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && c.Request.Method != http.MethodOptions
		if isWrite || a.publicAccounts() {
			origins := c.Request.Header.Values("Origin")
			site := c.Request.Header.Get("Sec-Fetch-Site")
			if len(origins) > 1 || (len(origins) == 1 && origins[0] != a.Origin) || (a.publicAccounts() && isWrite && len(origins) != 1) || site == "cross-site" || (a.publicAccounts() && site == "same-site") {
				respondError(c, problem(403, "origin_forbidden", "Origin is not allowed"))
				return
			}
		}
		c.Next()
	})
	routes.POST("/session", a.login)
	if a.emailMode() {
		routes.POST("/auth/email/start", a.emailStart)
		routes.POST("/auth/email/verify", a.emailVerify)
	}
	routes.POST("/register", a.register)
	routes.DELETE("/session", a.logout)
	routes.GET("/capabilities", func(c *gin.Context) {
		capabilities := gin.H{"demo_accounts_enabled": a.PrivateAccounts == nil && !a.publicAccounts(), "auth_mode": a.authMode(), "registration_available": a.registrationOpen(), "public_registration_available": a.publicRegistrationOpen(), "owned_gpu_available": a.ownedGPUAvailable()}
		if a.emailMode() {
			capabilities["invite_required"] = true
		}
		c.JSON(200, capabilities)
	})
	routes.GET("/apps", func(c *gin.Context) { c.JSON(200, gin.H{"items": publicCatalog()}) })
	routes.GET("/apps/:id", a.getApp)
	routes.GET("/apps/:id/versions", a.getVersions)
	secured := routes.Group("")
	secured.Use(a.auth)
	a.mountNodes(r, secured)
	if a.legacyGPUAvailable() {
		a.mountTrialBrowser(secured)
	}
	if !a.emailMode() {
		a.mountChat(secured)
	}
	a.mountModelServices(secured)
	secured.GET("/wallet", a.wallet)
	secured.POST("/wallet/redeem", a.redeemWalletCode)
	secured.POST("/owner/invites", a.issueInviteCode)
	secured.POST("/owner/point-codes", a.issuePointCode)
	secured.POST("/owner/accounts/:username/revoke", a.revokeRegistered)
	secured.GET("/session", a.getSession)
	if a.emailMode() {
		secured.POST("/session/refresh", a.refreshEmailSession)
		secured.GET("/owner/email-admins", a.listEmailAdmins)
		secured.POST("/owner/email-admins", a.changeEmailAdmin)
	}
	secured.GET("/instances", a.listInstances)
	secured.POST("/instances", a.createInstance)
	secured.GET("/instances/:id", a.getInstance)
	secured.PATCH("/instances/:id", a.patchInstance)
	secured.DELETE("/instances/:id", a.deleteInstance)
	secured.GET("/runtime", func(c *gin.Context) {
		hops, k1kn := a.Engine.modelProvider("hopsapi"), a.Engine.modelProvider("k1kn")
		actor, at := c.GetString(usernameKey), a.Engine.now()
		hopsAvailable := a.PrivateAccounts != nil && a.isFileModelAccount(actor) && hops.available() && a.checkPublicModelAccess("hopsapi", actor, at) == nil
		k1knAvailable := a.PrivateAccounts != nil && a.isFileModelAccount(actor) && k1kn.available() && a.checkPublicModelAccess("k1kn", actor, at) == nil
		if !hopsAvailable {
			hops.model = ""
		}
		if !k1knAvailable {
			k1kn.model = ""
		}
		c.JSON(200, gin.H{
			"live_available":                     !a.publicAccounts() && a.Engine.Runtime != nil && a.Engine.Runtime.Available(c.Request.Context()),
			"gpu_trial_available":                false,
			"copywriter_model_service_available": a.modelInferenceAvailable(),
			"first_party_live_trial_available":   a.legacyGPUAvailable() && a.trialOperator(c),
			"gpu_job_available":                  a.legacyGPUAvailable() && a.gpuOperator(c),
			"k1kn_available":                     k1knAvailable,
			"k1kn_model":                         k1kn.model,
			"hopsapi_available":                  hopsAvailable,
			"hopsapi_model":                      hops.model,
		})
	})
	secured.GET("/payment/providers", paymentProviders)
	if a.legacyGPUAvailable() {
		gpu := secured.Group("/gpu/jobs")
		gpu.Use(a.requireGPUOperator)
		gpu.GET("", a.gpuList)
		gpu.POST("", a.gpuReserve)
		gpu.GET("/:id", a.gpuGet)
		gpu.POST("/:id/stop", a.gpuStop)
	}
	secured.GET("/runs", a.listRuns)
	secured.POST("/runs", a.createRun)
	if a.emailMode() {
		secured.GET("/runs/by-idempotency-key", a.findSubmittedRun)
		secured.GET("/recent", a.listRecent)
	}
	secured.GET("/runs/:id", a.getRun)
	secured.POST("/runs/:id/stop", a.stopRun)
	secured.GET("/runs/:id/events", a.events)
	secured.GET("/runs/:id/logs", a.logs)
	secured.POST("/runs/:id/media/:action", a.media)
	secured.GET("/runs/:id/media/ice", a.liveTrialICE)
	secured.GET("/ledger", a.ledger)
	secured.POST("/assist/recommend", a.recommend)
	secured.POST("/assist/analyze", a.analyze)
	secured.POST("/assist/script", a.script)
	return r
}

func respondError(c *gin.Context, err error) {
	var p *apiError
	if !errors.As(err, &p) {
		log.Printf("core: request state operation failed: %v", err)
		p = &apiError{500, "internal", "Internal operation failed"}
	}
	c.AbortWithStatusJSON(p.status, gin.H{"error": gin.H{"code": p.code, "message": p.message}})
}
func jsonOutput(c *gin.Context, status int, v any, err error) {
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(status, v)
}
func readJSON(c *gin.Context, v any, n int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, n))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		respondError(c, problem(400, "invalid_json", "Invalid JSON request"))
		return false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		respondError(c, problem(400, "invalid_json", "Invalid JSON request"))
		return false
	}
	return true
}
func validText(s string, max int) bool {
	return utf8.ValidString(s) && len(s) <= max && !strings.ContainsRune(s, 0)
}
func validConfig(v Config) bool { return validText(v.Product, 4000) && validText(v.Script, 24000) }

func (a *API) sessionCookieName() string {
	if strings.HasPrefix(a.Origin, "https://") {
		return httpsCookieName
	}
	return cookieName
}

func (a *API) sessionCookie(r *http.Request) string {
	cookies := r.CookiesNamed(a.sessionCookieName())
	if len(cookies) != 1 || len(cookies[0].Value) != 48 {
		return ""
	}
	return cookies[0].Value
}

func (a *API) authMode() string {
	if a.emailMode() {
		return authModeEmailCookie
	}
	if a.PublicBearer {
		return authModePublicBearer
	}
	return authModeCookie
}

func (a *API) sessionToken(r *http.Request) string {
	if a.emailMode() {
		raw := a.sessionCookie(r)
		if len(r.Header.Values("Authorization")) != 0 || !nodeTaskLowerHex(raw, 48) {
			return ""
		}
		return raw
	}
	if !a.PublicBearer {
		return a.sessionCookie(r)
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, "ab_") || len(token) != 51 {
		return ""
	}
	for _, v := range token[3:] {
		if (v < '0' || v > '9') && (v < 'a' || v > 'f') {
			return ""
		}
	}
	return token
}

func (a *API) cookie(c *gin.Context, value string, age int) {
	name := a.sessionCookieName()
	http.SetCookie(c.Writer, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: name == httpsCookieName, SameSite: http.SameSiteLaxMode, MaxAge: age})
}
func (a *API) auth(c *gin.Context) {
	raw := a.sessionToken(c.Request)
	var tenant, username string
	if raw != "" {
		check := func(s *State) error {
			sess, ok := s.Sessions[digest(raw)]
			if !ok || !a.validStoredSession(s, sess, a.Engine.now()) {
				return nil
			}
			tenant, username = sess.Tenant, sess.Username
			if admin := s.Registered[username]; a.emailAdmin(admin) && admin.Tenant == tenant {
				c.Set(emailAdminKey, true)
			}
			return nil
		}
		ctx := c.Request.Context()
		var err error
		if p, ok := a.Engine.Store.(*PGStore); ok {
			err = p.readState(ctx, false, check)
		} else {
			err = a.Engine.Store.Read(ctx, check)
		}
		if err != nil {
			respondError(c, err)
			return
		}
	}
	if tenant == "" {
		respondError(c, problem(401, "unauthenticated", "Sign in required"))
		return
	}
	c.Set(tenantKey, tenant)
	c.Set(usernameKey, username)
	c.Next()
}
func (a *API) sessionView(s *State, tenant string) gin.H {
	precision := walletBalance(s, tenant)
	total, available := wholePoints(precision.Balance), wholePoints(precision.Available)
	name, _ := a.tenantName(tenant)
	if name == "" {
		for _, entry := range s.Registered {
			if entry.Tenant == tenant {
				name = entry.Name
				break
			}
		}
	}
	out := gin.H{"tenant_id": tenant, "display_name": name, "balance_points": total, "available_points": available, "unit": "points", "demo": a.PrivateAccounts == nil}
	out["precision"] = precision
	if a.PrivateAccounts == nil {
		// Legacy local demo fixture fields; private sessions never expose money aliases.
		out["balance_cents"], out["available_cents"] = total, available
	}
	return out
}
func (a *API) login(c *gin.Context) {
	if a.emailMode() {
		respondError(c, missing())
		return
	}
	if a.PublicBearer && a.PrivateAccounts == nil {
		respondError(c, problem(503, "auth_unavailable", "Authentication is not available"))
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(c, &in, 4096) {
		return
	}
	if a.PrivateAccounts != nil {
		if !a.privateAuth.admit(in.Username, a.Engine.now()) {
			a.auditLogin("limited")
			c.Header("Retry-After", "60")
			respondError(c, problem(429, "login_limited", "Too many sign-in attempts; wait and try again"))
			return
		}
		defer a.privateAuth.release()
	}
	entry, ok, authErr := a.authenticateStored(c.Request.Context(), in.Username, in.Password)
	if authErr != nil {
		respondError(c, authErr)
		return
	}
	tenant := entry.Tenant
	if !ok {
		a.auditLogin("denied")
		respondError(c, problem(401, "invalid_credentials", "Invalid credentials"))
		return
	}
	prefix, ttl := "", sessionTTL
	if a.PublicBearer {
		prefix, ttl = "ab_", publicBearerTTL
	}
	raw, err := newID(prefix)
	if err != nil {
		respondError(c, err)
		return
	}
	at := a.Engine.now()
	expiresAt := at.Add(ttl)
	old := a.sessionToken(c.Request)
	var output gin.H
	var replaced Session
	if a.NodesEnabled && old != "" {
		a.nodeExecGate.Lock()
	}
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		for k, v := range s.Sessions {
			if !v.Expires.After(at) {
				delete(s.Sessions, k)
			}
		}
		if old != "" {
			replaced = s.Sessions[digest(old)]
			delete(s.Sessions, digest(old))
		}
		if a.PrivateAccounts != nil {
			current, ok := a.activeAccount(s, in.Username)
			if !ok || current.Tenant != tenant || credentialTag(current) != credentialTag(entry) {
				return problem(401, "invalid_credentials", "Invalid credentials")
			}
		}
		session := a.newSession(tenant, in.Username, expiresAt)
		if a.PrivateAccounts != nil {
			session.CredentialTag = credentialTag(entry)
		}
		s.Sessions[digest(raw)] = session
		output = a.sessionView(s, tenant)
		return nil
	})
	if a.NodesEnabled && old != "" {
		if err == nil {
			a.revokeAppSession(replaced, digest(old))
		}
		a.nodeExecGate.Unlock()
	}
	if err == nil {
		if a.PublicBearer {
			output["session_token"], output["expires_at"] = raw, expiresAt
		} else {
			a.cookie(c, raw, int(ttl/time.Second))
		}
		a.auditLogin("accepted")
	} else {
		a.auditLogin("unavailable")
	}
	jsonOutput(c, 200, output, err)
}
func (a *API) logout(c *gin.Context) {
	raw := a.sessionToken(c.Request)
	if raw != "" {
		var removed Session
		tag := digest(raw)
		if a.NodesEnabled {
			a.nodeExecGate.Lock()
		}
		err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error { removed = s.Sessions[tag]; delete(s.Sessions, tag); return nil })
		if a.NodesEnabled {
			if err == nil {
				a.revokeAppSession(removed, tag)
			}
			a.nodeExecGate.Unlock()
		}
		if err != nil {
			respondError(c, err)
			return
		}
	}
	if !a.PublicBearer {
		a.cookie(c, "", -1)
	}
	c.Status(204)
}
func (a *API) getSession(c *gin.Context) {
	var out gin.H
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if a.emailMode() {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
			out = a.emailSessionView(s, s.Sessions[digest(a.sessionToken(c.Request))])
			return nil
		}
		out = a.sessionView(s, tenantOf(c))
		return nil
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) getApp(c *gin.Context) {
	app, ok := storeAppByID(c.Param("id"))
	if !ok {
		respondError(c, missing())
		return
	}
	c.JSON(200, app.public())
}
func (a *API) getVersions(c *gin.Context) {
	app, ok := storeAppByID(c.Param("id"))
	if !ok {
		respondError(c, missing())
		return
	}
	c.JSON(200, gin.H{"items": []appView{app.public()}})
}

func (a *API) listInstances(c *gin.Context) {
	out := []Instance{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		for _, i := range s.Instances {
			if i.Tenant == tenantOf(c) {
				out = append(out, i.public())
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}
func (a *API) createInstance(c *gin.Context) {
	var in struct {
		App    string `json:"app_id"`
		Name   string `json:"name"`
		Config Config `json:"config"`
	}
	if !readJSON(c, &in, 36000) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	app, ok := appByID(in.App)
	if !ok {
		respondError(c, problem(400, "invalid_app", "Unknown application"))
		return
	}
	if in.Name == "" || !validText(in.Name, 200) || !validConfig(in.Config) {
		respondError(c, problem(400, "invalid_instance", "Invalid instance name or configuration"))
		return
	}
	id, err := newID("inst_")
	if err != nil {
		respondError(c, err)
		return
	}
	at := a.Engine.now()
	i := Instance{id, tenantOf(c), app.ID, app.Version, in.Name, in.Config, at, at}
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error { s.Instances[id] = i; return nil })
	jsonOutput(c, 201, i.public(), err)
}
func (a *API) getInstance(c *gin.Context) {
	var out Instance
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		i, ok := s.Instances[c.Param("id")]
		if !ok || i.Tenant != tenantOf(c) {
			return missing()
		}
		out = i.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) patchInstance(c *gin.Context) {
	var in struct {
		Name   *string `json:"name"`
		Config *struct {
			Product *string `json:"product"`
			Script  *string `json:"script"`
		} `json:"config"`
	}
	if !readJSON(c, &in, 36000) {
		return
	}
	if in.Name == nil && in.Config == nil {
		respondError(c, problem(400, "invalid_instance", "Name or configuration is required"))
		return
	}
	var out Instance
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		i, ok := s.Instances[c.Param("id")]
		if !ok || i.Tenant != tenantOf(c) {
			return missing()
		}
		if in.Name != nil {
			i.Name = strings.TrimSpace(*in.Name)
		}
		if in.Config != nil {
			if in.Config.Product != nil {
				i.Config.Product = *in.Config.Product
			}
			if in.Config.Script != nil {
				i.Config.Script = *in.Config.Script
			}
		}
		if i.Name == "" || !validText(i.Name, 200) || !validConfig(i.Config) {
			return problem(400, "invalid_instance", "Invalid instance name or configuration")
		}
		i.UpdatedAt = a.Engine.now()
		s.Instances[i.ID] = i
		out = i.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) deleteInstance(c *gin.Context) {
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		i, ok := s.Instances[c.Param("id")]
		if !ok || i.Tenant != tenantOf(c) {
			return missing()
		}
		for _, r := range s.Runs {
			if r.InstanceID == i.ID && !r.terminal() {
				return problem(409, "instance_in_use", "Stop active runs first")
			}
		}
		delete(s.Instances, i.ID)
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.Status(204)
}
