package core

import (
	"errors"
	"os"
	"strings"
	"time"
)

// An early-started public process intentionally stays fenced after midnight.
// Operations must re-verify the independent databases, disable the old egress
// owner and explicitly start approved API and worker roles after the boundary.
type modelAccess struct {
	owner     string
	notBefore time.Time
	armed     bool
}

func loadPublicModelAccess(prefix string, accounts *accountSet, startedAt time.Time) (modelAccess, error) {
	owner := os.Getenv(prefix + "_OPERATOR_USERNAME")
	if !accountID.MatchString(owner) {
		return modelAccess{}, errors.New(prefix + "_OPERATOR_USERNAME is required for the public provider")
	}
	if accounts != nil {
		if _, ok := accounts.users[owner]; !ok {
			return modelAccess{}, errors.New(prefix + "_OPERATOR_USERNAME must be a provisioned private account")
		}
	}
	raw := os.Getenv(prefix + "_NOT_BEFORE_UTC")
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil || !strings.HasSuffix(raw, "Z") || raw != at.UTC().Format(time.RFC3339) || !at.Equal(at.Truncate(24*time.Hour)) || at.IsZero() {
		return modelAccess{}, errors.New(prefix + "_NOT_BEFORE_UTC is required and must be an exact UTC midnight (YYYY-MM-DDT00:00:00Z)")
	}
	return modelAccess{owner: owner, notBefore: at, armed: !startedAt.Before(at)}, nil
}

func (a modelAccess) live(at time.Time) bool {
	return a.armed && !a.notBefore.IsZero() && !at.Before(a.notBefore)
}
func (e *Engine) providerAccess(mode string) modelAccess {
	if mode == "hopsapi" {
		return e.hopsAccess
	}
	if mode == "k1kn" {
		return e.k1knAccess
	}
	return modelAccess{}
}

func (a *API) isFileModelAccount(username string) bool {
	if a.PrivateAccounts == nil {
		return true
	} // local legacy fixtures; real models require private configuration
	_, ok := a.PrivateAccounts.users[username]
	return ok
}

func (a *API) checkPublicModelAccess(mode, username string, at time.Time) error {
	if !a.publicAccounts() {
		return nil
	}
	fence := a.Engine.providerAccess(mode)
	if !fence.live(at) {
		return problem(503, mode+"_unavailable", "The public model provider is not activated")
	}
	if username == "" || username != fence.owner {
		return problem(403, "model_operator_required", "This provider is limited to the designated verified operator")
	}
	return nil
}
