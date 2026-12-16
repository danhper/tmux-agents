package usage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/danhper/tmux-agents/internal/state"
)

type cursorAuth struct {
	AccessToken string
	Email       string
	Plan        string
}

func (p *Poller) fetchCursor(ctx context.Context, spec AccountSpec) (AccountUsage, error) {
	candidates := p.loadCursorAuthCandidates(ctx, spec)
	if len(candidates) == 0 {
		return AccountUsage{}, errors.New("not signed in")
	}

	var lastErr error
	for _, auth := range candidates {
		u, err := p.fetchCursorWithAuth(ctx, auth, spec)
		if err != nil {
			lastErr = err
			if err.Error() == "auth expired" {
				continue
			}
			return AccountUsage{}, err
		}
		return u, nil
	}
	if lastErr == nil {
		lastErr = errors.New("not signed in")
	}
	return AccountUsage{}, lastErr
}

func (p *Poller) fetchCursorWithAuth(ctx context.Context, auth cursorAuth, spec AccountSpec) (AccountUsage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cursorBaseURL()+"/aiserver.v1.DashboardService/GetCurrentPeriodUsage", bytes.NewReader([]byte("{}")))
	if err != nil {
		return AccountUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient().Do(req)
	if err != nil {
		return AccountUsage{}, errors.New("offline")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests {
		return AccountUsage{}, &rateLimitError{
			until: parseRetryAfter(resp.Header.Get("Retry-After"), p.now()),
			msg:   "rate limited",
		}
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return AccountUsage{}, errors.New("auth expired")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AccountUsage{}, fmt.Errorf("http %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return AccountUsage{}, err
	}

	u, err := parseCursorUsageResponse(body, spec, p.now())
	if err != nil {
		return AccountUsage{}, err
	}
	if u.Email == "" {
		u.Email = auth.Email
	}
	if u.Plan == "" {
		u.Plan = formatCursorPlan(auth.Plan)
	}
	return u, nil
}

type cursorPeriodUsageResponse struct {
	BillingCycleStart string `json:"billingCycleStart"`
	BillingCycleEnd   string `json:"billingCycleEnd"`
	PlanUsage         *struct {
		TotalSpend       float64  `json:"totalSpend"`
		IncludedSpend    float64  `json:"includedSpend"`
		Remaining        float64  `json:"remaining"`
		Limit            float64  `json:"limit"`
		AutoPercentUsed  *float64 `json:"autoPercentUsed"`
		APIPercentUsed   *float64 `json:"apiPercentUsed"`
		TotalPercentUsed *float64 `json:"totalPercentUsed"`
	} `json:"planUsage"`
}

func parseCursorUsageResponse(body []byte, spec AccountSpec, now time.Time) (AccountUsage, error) {
	var raw cursorPeriodUsageResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return AccountUsage{}, fmt.Errorf("invalid response: %w", err)
	}

	u := AccountUsage{
		AccountID: spec.EffectiveID(),
		Harness:   spec.Harness,
		Label:     spec.Label,
		FetchedAt: now,
	}
	if u.Harness == state.AgentUnknown {
		u.Harness = state.AgentCursor
	}

	var resets *time.Time
	if ts, ok := parseISO8601(raw.BillingCycleEnd); ok {
		resets = &ts
	}

	if pu := raw.PlanUsage; pu != nil {
		totalPct := 0.0
		hasTotal := false
		if pu.TotalPercentUsed != nil {
			totalPct = clampPercent(*pu.TotalPercentUsed)
			hasTotal = true
		} else if pu.Limit > 0 {
			totalPct = clampPercent((pu.IncludedSpend / pu.Limit) * 100.0)
			hasTotal = true
		}
		if hasTotal {
			detail := ""
			if pu.Limit > 0 {
				detail = fmt.Sprintf("$%.0f/$%.0f", pu.IncludedSpend/100.0, pu.Limit/100.0)
			}
			u.Windows = append(u.Windows, QuotaWindow{
				Name:        "Plan",
				UsedPercent: totalPct,
				ResetsAt:    resets,
				Detail:      detail,
			})
		}
		if pu.AutoPercentUsed != nil && *pu.AutoPercentUsed > 0 {
			u.Windows = append(u.Windows, QuotaWindow{
				Name:        "Auto",
				UsedPercent: clampPercent(*pu.AutoPercentUsed),
				ResetsAt:    resets,
			})
		}
		if pu.APIPercentUsed != nil && *pu.APIPercentUsed > 0 {
			u.Windows = append(u.Windows, QuotaWindow{
				Name:        "API",
				UsedPercent: clampPercent(*pu.APIPercentUsed),
				ResetsAt:    resets,
			})
		}
		if pu.TotalSpend > pu.IncludedSpend && pu.Limit > 0 {
			overage := (pu.TotalSpend - pu.IncludedSpend) / 100.0
			if overage >= 0.01 {
				u.Extra = fmt.Sprintf("on-demand $%.2f", overage)
			}
		}
	}

	return u, nil
}

func (p *Poller) loadCursorAuthCandidates(ctx context.Context, spec AccountSpec) []cursorAuth {
	home := p.homeDir()
	cfgDir := spec.ConfigDir
	if cfgDir == "" {
		cfgDir = filepath.Join(home, ".cursor")
	}
	isDefault := home != "" && cleanAbs(cfgDir) == cleanAbs(filepath.Join(home, ".cursor"))

	var meta cursorAuth
	stateDB := spec.StateDB
	if stateDB == "" && isDefault {
		stateDB = defaultCursorStateDB(home, p.goos(), p.getenv)
	}
	if stateDB != "" && fileExists(stateDB) {
		if dbAuth, err := readCursorStateDB(ctx, stateDB); err == nil {
			meta = dbAuth
		}
	}

	var all []cursorAuth
	seen := map[string]bool{}
	add := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" || seen[tok] {
			return
		}
		seen[tok] = true
		all = append(all, cursorAuth{
			AccessToken: tok,
			Email:       meta.Email,
			Plan:        meta.Plan,
		})
	}

	// 1. Explicit token_env (or CURSOR_AUTH_TOKEN for default account).
	if spec.TokenEnv != "" {
		add(p.getenv(spec.TokenEnv))
	} else if isDefault {
		add(p.getenv("CURSOR_AUTH_TOKEN"))
	}

	// 2. Explicit auth_file or <cfgDir>/auth.json.
	authFile := spec.AuthFile
	if authFile == "" {
		authFile = filepath.Join(cfgDir, "auth.json")
	}
	if raw, err := os.ReadFile(authFile); err == nil {
		add(parseCursorAuthFile(raw))
	}

	// 3. macOS Keychain (Cursor CLI default: cursor-access-token / cursor-user).
	if p.goos() == "darwin" && (isDefault || spec.KeychainService != "") {
		svc := spec.KeychainService
		if svc == "" {
			svc = "cursor-access-token"
		}
		acct := spec.KeychainAccount
		if acct == "" && spec.KeychainService == "" {
			acct = "cursor-user"
		}
		if tok, err := p.readKeychain(ctx, svc, acct); err == nil {
			add(tok)
		}
	}

	// 4. Cursor IDE state.vscdb token.
	add(meta.AccessToken)

	// Prefer unexpired JWT tokens before expired ones.
	nowSec := p.now().Unix()
	var fresh, expired []cursorAuth
	for _, c := range all {
		if exp, ok := jwtExpiryUnix(c.AccessToken); ok && exp < nowSec {
			expired = append(expired, c)
		} else {
			fresh = append(fresh, c)
		}
	}
	return append(fresh, expired...)
}

func jwtExpiryUnix(tok string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) < 2 {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return 0, false
	}
	return claims.Exp, true
}

func parseCursorAuthFile(raw []byte) string {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	for _, key := range []string{"accessToken", "access_token", "token"} {
		if v, ok := doc[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func readCursorStateDB(ctx context.Context, dbPath string) (cursorAuth, error) {
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	u.RawQuery = q.Encode()

	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return cursorAuth{}, err
	}
	defer db.Close()

	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	rows, err := db.QueryContext(qCtx,
		`SELECT key, value FROM ItemTable WHERE key IN ('cursorAuth/accessToken', 'cursorAuth/cachedEmail', 'cursorAuth/stripeMembershipType')`,
	)
	if err != nil {
		return cursorAuth{}, err
	}
	defer rows.Close()

	var auth cursorAuth
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "cursorAuth/accessToken":
			auth.AccessToken = v
		case "cursorAuth/cachedEmail":
			auth.Email = v
		case "cursorAuth/stripeMembershipType":
			auth.Plan = v
		}
	}
	return auth, nil
}

func formatCursorPlan(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "pro":
		return "Pro"
	case "pro_plus", "pro+":
		return "Pro+"
	case "ultra":
		return "Ultra"
	case "business", "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "free", "free_trial":
		return "Free"
	default:
		return strings.TrimSpace(raw)
	}
}
