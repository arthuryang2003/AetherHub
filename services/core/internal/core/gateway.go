package core

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// IssueRuntimeKey is the internal seam for a future isolated runtime adapter.
// There is intentionally no HTTP mint route, and the MVP does not hand keys to
// LiveTalking or expose them to the merchant interface.
func (e *Engine) IssueRuntimeKey(ctx context.Context, tenant, id string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > 5*time.Minute {
		return "", problem(400, "invalid_ttl", "Invalid runtime key duration")
	}
	raw, err := newID("rk_")
	if err != nil {
		return "", err
	}
	err = e.Store.Update(ctx, func(s *State) error {
		r, ok := s.Runs[id]
		if !ok || r.Tenant != tenant {
			return missing()
		}
		at := e.now()
		if !r.active() || !at.Before(r.KeyExpires) || r.Spent+r.held() >= r.softLimit() {
			return problem(409, "run_inactive", "Run is not authorized")
		}
		r.KeyHash = digest(raw)
		r.GatewayExpires = at.Add(ttl)
		s.Runs[id] = r
		return nil
	})
	if err != nil {
		return "", err
	}
	return raw, nil
}

// The gateway exposes only an authorization seam. No paid provider proxy or
// unbounded budget path is installed in this demo.
func gateway(e *Engine) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","paid_forwarding":false}`))
	})
	m.HandleFunc("GET /v1/runs/{id}/authorize/{permission}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer rk_")
		if !ok || len(raw) != 48 {
			http.Error(w, "unauthorized", 401)
			return
		}
		id, permission := r.PathValue("id"), r.PathValue("permission")
		authorized := false
		err := e.Store.Update(r.Context(), func(s *State) error {
			run, ok := s.Runs[id]
			if !ok || run.KeyHash != digest("rk_"+raw) {
				return nil
			}
			at := e.now()
			meter(s, &run, at)
			s.Runs[id] = run
			authorized = run.active() && at.Before(run.GatewayExpires) && contains(run.Permissions, permission) && run.Spent+run.held() < run.softLimit()
			return nil
		})
		if err != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		if !authorized {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.WriteHeader(204)
	})
	return m
}
