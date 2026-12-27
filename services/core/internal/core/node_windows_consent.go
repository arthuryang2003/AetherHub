package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type windowsConsentInput struct {
	Accepted       bool   `json:"accepted"`
	Version        string `json:"version"`
	SHA256         string `json:"sha256"`
	TermsVersion   string `json:"terms_version"`
	TermsSHA256    string `json:"terms_sha256"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func (v nodeDownloadView) matchesConsent(in windowsConsentInput) bool {
	return in.Accepted && in.Version == v.Version && in.SHA256 == v.SHA256 &&
		in.TermsVersion == v.TermsVersion && in.TermsSHA256 == v.TermsSHA256 && in.ManifestSHA256 == v.ManifestSHA256
}

func windowsConsentFromRequest(r *http.Request) (windowsConsentInput, error) {
	return windowsConsentForRelease(r, false)
}

func windowsConsentForRelease(r *http.Request, tester bool) (windowsConsentInput, error) {
	var in windowsConsentInput
	var unsignedRiskAccepted bool
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return in, errors.New("invalid consent type")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 513))
	if err != nil || len(raw) > 512 {
		return in, errors.New("invalid consent body")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return in, errors.New("invalid consent object")
	}
	fields := map[string]any{"accepted": &in.Accepted, "version": &in.Version, "sha256": &in.SHA256,
		"terms_version": &in.TermsVersion, "terms_sha256": &in.TermsSHA256, "manifest_sha256": &in.ManifestSHA256}
	if tester {
		fields["unsigned_risk_accepted"] = &unsignedRiskAccepted
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		target, known := fields[name]
		if err != nil || !ok || !known || d.Decode(target) != nil {
			return in, errors.New("invalid or repeated consent field")
		}
		delete(fields, name)
	}
	closeObj, err := d.Token()
	if err != nil || closeObj != json.Delim('}') || len(fields) != 0 || !errors.Is(d.Decode(new(any)), io.EOF) ||
		!in.Accepted || (tester && !unsignedRiskAccepted) || !windowsReleaseVersion.MatchString(in.Version) || !windowsReleaseDigest.MatchString(in.SHA256) ||
		!windowsTermsVersion.MatchString(in.TermsVersion) || !windowsReleaseDigest.MatchString(in.TermsSHA256) || !windowsReleaseDigest.MatchString(in.ManifestSHA256) {
		return in, errors.New("invalid explicit consent")
	}
	return in, nil
}

func (a *API) downloadableWindows(c *gin.Context) (nodeArtifact, *PGStore, error) {
	v, pg, ok := a.activeWindowsDownload()
	if !ok || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		return nodeArtifact{}, nil, missing()
	}
	return v, pg, nil
}

func (a *API) internalWindowsEligible(c *gin.Context, s *State) bool {
	user := c.GetString(usernameKey)
	if member, ok := s.Registered[user]; ok && member.Tenant == tenantOf(c) &&
		member.RevokedAt.IsZero() && member.CredentialVersion > 0 && (member.EmailInviteAccepted || member.SelfRegistered) {
		// SelfRegistered identifies grandfathered email accounts that already
		// had download access in the isolated 2.0 namespace.
		return true
	}
	if a.PrivateAccounts == nil {
		return false
	}
	_, fileAccount := a.PrivateAccounts.users[user]
	return fileAccount && a.nodeOperator(c, s)
}

func (a *API) checkWindowsDownloadActor(c *gin.Context, s *State, release nodeDownloadView) error {
	if err := a.checkStoredActor(c, s); err != nil {
		return err
	}
	if a.emailMode() {
		if !a.internalWindowsEligible(c, s) {
			return missing()
		}
	} else if release.Profile == windowsTestProfile && !a.nodeOperator(c, s) {
		return missing()
	}
	return nil
}

// The namespace lock shared with session changes makes acceptance/admission
// check the live session and exact tuple atomically. Never write on a GET.
func (a *API) windowsDownloadAdmission(c *gin.Context, pg *PGStore, artifact nodeArtifact, accept bool) error {
	view := artifact.View
	ctx := c.Request.Context()
	return pgx.BeginFunc(ctx, pg.pool, func(tx pgx.Tx) error {
		var ns string
		if err := tx.QueryRow(ctx, `SELECT namespace FROM core_namespaces WHERE namespace=$1 FOR UPDATE`, pg.namespace).Scan(&ns); err != nil {
			return err
		}
		state, err := pg.load(ctx, tx)
		if err != nil {
			return err
		}
		if err := a.checkWindowsDownloadActor(c, state, view); err != nil {
			return err
		}
		args := []any{ns, c.GetString(usernameKey), tenantOf(c), view.Version, view.SHA256, view.TermsVersion, view.TermsSHA256, view.ManifestSHA256}
		if accept {
			_, err := tx.Exec(ctx, `INSERT INTO core_windows_download_consents
				(namespace, owner_id, tenant_id, package_version, package_sha256, terms_version, terms_sha256, manifest_sha256, accepted_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`, append(args, a.Engine.now())...)
			return err
		}
		var accepted bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core_windows_download_consents WHERE
			namespace=$1 AND owner_id=$2 AND tenant_id=$3 AND package_version=$4 AND package_sha256=$5 AND terms_version=$6 AND terms_sha256=$7 AND manifest_sha256=$8)`, args...).Scan(&accepted); err != nil {
			return err
		}
		if !accepted {
			return problem(403, "windows_terms_required", "Accept the terms for this exact Windows release before downloading")
		}
		return nil
	})
}

func (a *API) windowsTerms(c *gin.Context) {
	v, _, err := a.downloadableWindows(c)
	if err == nil {
		err = a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
			return a.checkWindowsDownloadActor(c, s, v.View)
		})
	}
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(200, gin.H{"release": v.View, "terms": string(v.terms)})
}

func (a *API) windowsConsent(c *gin.Context) {
	v, pg, err := a.downloadableWindows(c)
	if err == nil && a.emailMode() {
		err = pg.Read(c.Request.Context(), func(s *State) error {
			return a.checkWindowsDownloadActor(c, s, v.View)
		})
	}
	if err != nil {
		respondError(c, err)
		return
	}
	in, err := windowsConsentForRelease(c.Request, v.View.Profile == windowsTestProfile)
	if err != nil {
		respondError(c, problem(400, "windows_consent_invalid", "Explicit acceptance and exact release identifiers required"))
		return
	}
	if !v.View.matchesConsent(in) {
		respondError(c, problem(409, "windows_release_changed", "Review the current Windows release terms"))
		return
	}
	if err := a.windowsDownloadAdmission(c, pg, v, true); err != nil {
		respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *API) serveApprovedWindows(c *gin.Context) {
	v, pg, err := a.downloadableWindows(c)
	if err == nil {
		err = a.windowsDownloadAdmission(c, pg, v, false)
	}
	if err != nil {
		respondError(c, err)
		return
	}
	for _, name := range []string{"Range", "If-Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		if len(c.Request.Header.Values(name)) != 0 {
			respondError(c, problem(400, "windows_full_download_required", "Request the full installer without conditional headers"))
			return
		}
	}
	filename := windowsDownloadFilename
	if v.View.Profile == windowsTestProfile {
		filename = windowsTestDownloadFilename
	}
	c.Header("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.Header("Cache-Control", "private, no-store, no-transform")
	c.Header("Content-Length", strconv.Itoa(len(v.content)))
	c.Data(200, "application/octet-stream", v.content)
}
