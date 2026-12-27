package core

import (
	"sort"
	"time"

	"github.com/gin-gonic/gin"
)

type recentItem struct {
	Kind       string     `json:"kind"`
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	AppID      string     `json:"app_id"`
	Status     string     `json:"status"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	StoppedAt  *time.Time `json:"stopped_at,omitempty"`
	ReleasedAt *time.Time `json:"released_at,omitempty"`
	Release    string     `json:"release,omitempty"`
}

func (r recentItem) cursor() runCursor { return runCursor{r.CreatedAt, r.ID} }

func recentDeviceItem(s deviceSessionSummary, knownToBroker bool) recentItem {
	if !knownToBroker {
		switch s.Status {
		case "PENDING", "STARTING", "READY":
			// A historical row cannot prove that the old process still owns
			// the session, or that nothing ran after its last durable update.
			s.Status, s.Release = "INTERRUPTED", "unconfirmed"
		case "STOPPED", "FAILED":
			if s.Release == "pending" {
				s.Release = "unconfirmed"
			}
		}
	}
	return recentItem{
		Kind: "device_session", ID: s.ID, AppID: ownedLiveTalkingApp, Title: ownedLiveTalkingCatalog.Name,
		Status: s.Status, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		StartedAt: s.StartedAt, StoppedAt: s.StoppedAt, ReleasedAt: s.ReleasedAt, Release: s.Release,
	}
}

func (a *API) listRecent(c *gin.Context) {
	const scope = "recent-activity-v1"
	limit, cursor, err := a.parseHistoryPage(c, scope)
	if err != nil {
		respondError(c, err)
		return
	}
	pg, ok := a.Engine.Store.(*PGStore)
	unavailable := problem(503, "recent_unavailable", "Task history is temporarily unavailable")
	if !ok || pg.namespace != authModeEmailCookie {
		respondError(c, unavailable)
		return
	}
	ctx := c.Request.Context()
	owner := brokerAccountKey{tenantOf(c), c.GetString(usernameKey)}
	items := make([]recentItem, 0)
	afterCursor := func(item recentItem) bool {
		return cursor.ID == "" || runHistoryBefore(cursor, item.cursor())
	}
	err = pg.Read(ctx, func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		for _, r := range s.Runs {
			if !a.canReadBrowserRun(c, s, r) {
				continue
			}
			title := "任务"
			if app, ok := storeAppByID(r.AppID); ok {
				title = app.Name
			}
			item := recentItem{Kind: "run", ID: r.ID, AppID: r.AppID, Title: title,
				Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
			if afterCursor(item) {
				items = append(items, item)
			}
		}
		return nil
	})
	if err != nil {
		if _, ok := err.(*apiError); !ok {
			err = unavailable
		}
		respondError(c, err)
		return
	}
	persisted, err := pg.readDeviceSessionHistory(ctx, owner, cursor, limit+1)
	if err != nil {
		respondError(c, unavailable)
		return
	}

	current := a.appSessions().recentHistory(owner)
	for _, item := range persisted {
		if _, exists := current[item.ID]; !exists {
			items = append(items, recentDeviceItem(item, false))
		}
	}
	for _, item := range current {
		view := recentDeviceItem(item, true)
		if afterCursor(view) {
			items = append(items, view)
		}
	}
	sort.Slice(items, func(i, j int) bool { return runHistoryBefore(items[i].cursor(), items[j].cursor()) })
	var next *string
	if len(items) > limit {
		items = items[:limit]
		next, err = a.historyNextCursor(c, scope, items[limit-1].cursor())
	}
	jsonOutput(c, 200, gin.H{"items": items, "next_cursor": next}, err)
}
