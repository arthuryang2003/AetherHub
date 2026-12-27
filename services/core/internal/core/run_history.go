package core

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type runDetail struct {
	runView
	Config Config `json:"config"`
}

type runSummary struct {
	ID           string    `json:"id"`
	AppID        string    `json:"app_id"`
	Status       string    `json:"status"`
	BudgetPoints int64     `json:"budget_points"`
	SpentPoints  int64     `json:"spent_points"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type runPage struct {
	Items      []runSummary `json:"items"`
	NextCursor *string      `json:"next_cursor"`
}

type runCursor struct {
	UpdatedAt time.Time
	ID        string
}

// This is the same ordering for sorting and for seeking after a cursor.
// Use the timestamp in the cursor even if the previous page's last run has since changed.
func runHistoryBefore(left, right runCursor) bool {
	if left.UpdatedAt.Equal(right.UpdatedAt) {
		return left.ID < right.ID
	}
	return left.UpdatedAt.After(right.UpdatedAt)
}

func (a *API) historyCursorTag(c *gin.Context, scope, payload string) string {
	return a.EmailAuth.tag(scope, tenantOf(c)+"\x00"+c.GetString(usernameKey)+"\x00"+payload)
}

func (a *API) parseHistoryPage(c *gin.Context, scope string) (int, runCursor, error) {
	invalid := problem(400, "invalid_pagination", "Invalid pagination parameters")
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return 0, runCursor{}, invalid
	}
	limit := 20
	if values, exists := query["limit"]; exists {
		limit, err = strconv.Atoi(values[0])
		if len(values) != 1 || err != nil || limit < 1 || limit > 100 {
			return 0, runCursor{}, invalid
		}
	}
	var cursor runCursor
	if values, exists := query["cursor"]; exists {
		if len(values) != 1 || len(values[0]) > 2048 {
			return 0, runCursor{}, invalid
		}
		payload, tag, ok := strings.Cut(values[0], ".")
		if !ok || subtle.ConstantTimeCompare([]byte(a.historyCursorTag(c, scope, payload)), []byte(tag)) != 1 {
			return 0, runCursor{}, invalid
		}
		decoded, err := base64.RawURLEncoding.DecodeString(payload)
		if err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.ID == "" {
			return 0, runCursor{}, invalid
		}
	}
	return limit, cursor, nil
}

func (a *API) historyNextCursor(c *gin.Context, scope string, cursor runCursor) (*string, error) {
	raw, err := json.Marshal(cursor)
	if err != nil {
		return nil, err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	next := payload + "." + a.historyCursorTag(c, scope, payload)
	return &next, nil
}

func (a *API) listRunHistory(c *gin.Context) {
	const scope = "run-history"
	limit, cursor, err := a.parseHistoryPage(c, scope)
	if err != nil {
		respondError(c, err)
		return
	}
	out := runPage{Items: []runSummary{}}
	tenant := tenantOf(c)
	err = a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		for _, r := range s.Runs {
			if r.Tenant != tenant || r.ChatID != "" {
				continue
			}
			if cursor.ID != "" && !runHistoryBefore(cursor, runCursor{r.UpdatedAt, r.ID}) {
				continue
			}
			out.Items = append(out.Items, runSummary{r.ID, r.AppID, r.Status, r.Budget, r.Spent, r.UpdatedAt})
		}
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	sort.Slice(out.Items, func(i, j int) bool {
		x, y := out.Items[i], out.Items[j]
		return runHistoryBefore(runCursor{x.UpdatedAt, x.ID}, runCursor{y.UpdatedAt, y.ID})
	})
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		last := out.Items[limit-1]
		out.NextCursor, err = a.historyNextCursor(c, scope, runCursor{last.UpdatedAt, last.ID})
		if err != nil {
			respondError(c, err)
			return
		}
	}
	c.JSON(200, out)
}

func validRunKey(key string) bool {
	return len(key) >= 1 && len(key) <= 128 && strings.TrimSpace(key) == key && !strings.ContainsAny(key, "\t\r\n")
}

func runKeyIndex(tenant, key string) string { return tenant + ":" + digest(key) }

func (a *API) findSubmittedRun(c *gin.Context) {
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !validRunKey(keys[0]) {
		respondError(c, problem(400, "idempotency_key_required", "A valid Idempotency-Key is required"))
		return
	}
	tenant := tenantOf(c)
	var run Run
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		prior, ok := s.Idempotency[runKeyIndex(tenant, keys[0])]
		if !ok {
			return missing()
		}
		r, ok := s.Runs[prior.RunID]
		if !ok || !a.canReadBrowserRun(c, s, r) {
			return missing()
		}
		run = r
		return nil
	})
	jsonOutput(c, 200, runDetail{run.public(), run.Config}, err)
}
