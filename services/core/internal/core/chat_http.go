package core

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

func (a *API) mountChat(r *gin.RouterGroup) {
	g := r.Group("/chat")
	g.Use(func(c *gin.Context) {
		if a.PrivateAccounts == nil || c.GetString(usernameKey) == "" {
			respondError(c, problem(403, "chat_account_required", "A verified account is required"))
			c.Abort()
			return
		}
		c.Next()
	})
	g.GET("/capabilities", a.chatCapabilities)
	g.GET("/conversations", a.chatList)
	g.POST("/conversations", a.chatCreate)
	g.GET("/conversations/:id", a.chatGet)
	g.DELETE("/conversations/:id", a.chatDelete)
	g.POST("/conversations/:id/messages", a.chatSend)
}
func chatOwner(c *gin.Context, t chatConversation) bool {
	return t.Tenant == tenantOf(c) && t.Owner == c.GetString(usernameKey)
}
func (a *API) ownedChat(c *gin.Context, s *State) (chatConversation, error) {
	if e := a.checkStoredActor(c, s); e != nil {
		return chatConversation{}, e
	}
	t, ok := s.Chats[c.Param("id")]
	if !ok || !chatOwner(c, t) {
		return chatConversation{}, missing()
	}
	return t, nil
}
func (a *API) chatCapabilities(c *gin.Context) {
	type descriptor struct {
		ID        string `json:"id"`
		Available bool   `json:"available"`
		Model     string `json:"model,omitempty"`
		Limit     *int   `json:"daily_limit,omitempty"`
		Used      *int   `json:"used_today,omitempty"`
		Remaining *int   `json:"remaining_today,omitempty"`
	}
	providers := []descriptor{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		at := a.Engine.now()
		for _, mode := range []string{"hopsapi", "k1kn"} {
			p := a.Engine.modelProvider(mode)
			_, chat := p.adapter.(ChatModelProvider)
			current := descriptor{ID: mode, Available: chat && p.available() && a.isFileModelAccount(c.GetString(usernameKey)) && a.checkPublicModelAccess(mode, c.GetString(usernameKey), at) == nil}
			if current.Available {
				limit, used := p.dailyLimit, modelQuota(s, mode, at, false)
				remaining := max(0, limit-modelQuota(s, mode, at, true))
				current.Model, current.Limit, current.Used, current.Remaining = p.model, &limit, &used, &remaining
			}
			providers = append(providers, current)
		}
		return nil
	})
	jsonOutput(c, 200, gin.H{"providers": providers, "model_service_available": a.modelInferenceAvailable(), "budget_points": modelBudgetMinimum, "success_points": modelSuccessfulPoints, "unit": pointUnit}, err)
}
func (a *API) chatList(c *gin.Context) {
	items := []chatSummary{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		for _, t := range s.Chats {
			if chatOwner(c, t) {
				items = append(items, t.summary(s))
			}
		}
		return nil
	})
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	jsonOutput(c, 200, gin.H{"items": items}, err)
}
func (a *API) chatCreate(c *gin.Context) {
	var in struct {
		Title string `json:"title"`
	}
	if !readJSON(c, &in, 1024) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if !validText(in.Title, 320) || utf8.RuneCountInString(in.Title) > 80 {
		respondError(c, problem(400, "invalid_chat_title", "Title may contain at most 80 characters"))
		return
	}
	key := ""
	if len(c.Request.Header.Values("Idempotency-Key")) > 0 {
		var e error
		key, e = trialKey(c)
		if e != nil {
			respondError(c, e)
			return
		}
	}
	title := in.Title
	if title == "" {
		title = "新对话"
	}
	id, e := newID("chat_")
	if e != nil {
		respondError(c, e)
		return
	}
	code := 201
	var out chatDetail
	e = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		n := 0
		for _, t := range s.Chats {
			if chatOwner(c, t) {
				n++
				if key != "" && t.CreateKey == key {
					if t.CreateFingerprint != digest(title) {
						return problem(409, "idempotency_conflict", "Idempotency key already used")
					}
					code = 200
					out = t.detail(s)
					return nil
				}
			}
		}
		if n >= chatMaxConversations {
			return problem(409, "chat_conversation_limit", "Delete an unused conversation before creating another")
		}
		at := a.Engine.now()
		t := chatConversation{ID: id, Tenant: tenantOf(c), Owner: c.GetString(usernameKey), Title: title, CreatedAt: at, UpdatedAt: at, CreateKey: key}
		if key != "" {
			t.CreateFingerprint = digest(title)
		}
		s.Chats[id] = t
		out = t.detail(s)
		return nil
	})
	jsonOutput(c, code, out, e)
}
func (a *API) chatGet(c *gin.Context) {
	var out chatDetail
	e := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		t, e := a.ownedChat(c, s)
		if e == nil {
			out = t.detail(s)
		}
		return e
	})
	jsonOutput(c, 200, out, e)
}
func (a *API) chatDelete(c *gin.Context) {
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		t, e := a.ownedChat(c, s)
		if e != nil {
			return e
		}
		at := a.Engine.now()
		for _, turn := range t.Turns {
			r, ok := s.Runs[turn.RunID]
			if !ok || r.ChatID != t.ID || r.ProviderActor != t.Owner || r.Tenant != t.Tenant {
				continue
			}
			r.Result = nil
			if !r.terminal() && r.ProviderDispatchedAt.IsZero() && r.held() == 0 {
				r.StopTarget = stopped
				r.StopAt = at
				finish(s, &r, at)
				delete(s.Jobs, "start:"+r.ID)
				delete(s.Jobs, "stop:"+r.ID)
			}
			s.Runs[r.ID] = r
		}
		delete(s.Chats, t.ID)
		prefix := "chat:" + t.ID + ":"
		for k := range s.Idempotency {
			if strings.HasPrefix(k, prefix) {
				delete(s.Idempotency, k)
			}
		}
		return nil
	})
	if e != nil {
		respondError(c, e)
		return
	}
	c.Status(204)
}
func (a *API) chatSend(c *gin.Context) {
	var in struct {
		Text     string `json:"text"`
		Provider string `json:"provider"`
	}
	if !readJSON(c, &in, 32*1024) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || !validText(in.Text, chatMaxMessageBytes) || !isExternalModelMode(in.Provider) {
		respondError(c, problem(400, "invalid_chat_message", "Enter a message of up to 4000 bytes and choose a supported provider"))
		return
	}
	key, e := trialKey(c)
	if e != nil {
		respondError(c, e)
		return
	}
	id, e := newID("run_")
	if e != nil {
		respondError(c, e)
		return
	}
	code := 201
	var out runView
	e = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		t, e := a.ownedChat(c, s)
		if e != nil {
			return e
		}
		index := "chat:" + t.ID + ":" + key
		fp := digest(in.Provider + "\x00" + in.Text)
		if old, ok := s.Idempotency[index]; ok {
			if old.Fingerprint != fp {
				return problem(409, "idempotency_conflict", "Idempotency key already used")
			}
			r, ok := s.Runs[old.RunID]
			if !ok || r.ChatID != t.ID || r.Tenant != t.Tenant || r.ProviderActor != t.Owner {
				return missing()
			}
			code = 200
			out = r.public()
			return nil
		}
		at := a.Engine.now()
		p := a.Engine.modelProvider(in.Provider)
		_, chat := p.adapter.(ChatModelProvider)
		if !chat || !p.available() {
			return problem(503, "chat_provider_unavailable", "The chat provider is not configured")
		}
		if !a.isFileModelAccount(t.Owner) {
			return problem(403, "model_operator_required", "External model permission is not granted to this account")
		}
		if e := a.checkPublicModelAccess(in.Provider, t.Owner, at); e != nil {
			return e
		}
		if len(t.Turns) >= chatMaxTurns {
			return problem(409, "chat_turn_limit", "This conversation reached its turn limit; start a new conversation")
		}
		if n := len(t.Turns); n > 0 {
			if r, ok := s.Runs[t.Turns[n-1].RunID]; !ok || !r.terminal() {
				return problem(409, "chat_busy", "The previous turn is pending or awaiting reconciliation")
			}
		}
		if modelQuota(s, in.Provider, at, true) >= p.dailyLimit {
			return problem(429, "model_daily_limit", "The shared UTC daily provider limit is reached or reserved")
		}
		_, available := s.balance(t.Tenant)
		if available < modelBudgetMinimum {
			return problem(409, "insufficient_balance", "At least eight preview points are required")
		}
		r := Run{ID: id, Tenant: t.Tenant, InstanceID: t.ID, AppID: chatApp, Version: "1", Mode: in.Provider, Status: pending, Budget: modelBudgetMinimum, Permissions: []string{"model"}, CreatedAt: at, UpdatedAt: at, ProviderModel: p.model, ProviderActor: t.Owner, PublicProviderRun: a.publicAccounts(), ChatID: t.ID}
		if len(t.Turns) == 0 && t.Title == "新对话" {
			title := []rune(strings.Join(strings.Fields(in.Text), " "))
			if len(title) > 36 {
				title = title[:36]
			}
			t.Title = string(title)
		}
		t.Turns = append(t.Turns, chatTurn{id, in.Text})
		t.UpdatedAt = at
		s.Chats[t.ID] = t
		if _, e := chatHistory(s, r); e != nil {
			return problem(400, "invalid_chat_history", "The current message or saved conversation exceeds the provider bounds")
		}
		s.Runs[id] = r
		s.Idempotency[index] = Idempotency{id, fp}
		s.ledger(r, "freeze", r.Budget, at)
		s.Jobs["start:"+id] = Job{RunID: id, Due: at, Kind: "start"}
		s.log(id, "Chat turn queued with reserved preview points.", at)
		out = r.public()
		return nil
	})
	jsonOutput(c, code, gin.H{"conversation_id": c.Param("id"), "run": out}, e)
}

func canReadRun(s *State, r Run, tenant, user string) bool {
	if r.Tenant != tenant {
		return false
	}
	if r.ChatID == "" {
		return true
	}
	t, ok := s.Chats[r.ChatID]
	return ok && user != "" && r.ProviderActor == user && t.Owner == user && t.Tenant == tenant
}
