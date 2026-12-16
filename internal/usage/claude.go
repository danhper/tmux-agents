package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

type claudeCredentials struct {
	AccessToken      string
	SubscriptionType string
	RateLimitTier    string
	ExpiresAt        int64 // Unix milliseconds, 0 if unknown
}

type claudeAccountMeta struct {
	Email string
	Plan  string
	Org   string
}

func (p *Poller) fetchClaude(ctx context.Context, spec AccountSpec) (AccountUsage, error) {
	home := p.homeDir()
	cfgDir := spec.ConfigDir
	if cfgDir == "" {
		cfgDir = filepath.Join(home, ".claude")
	}
	isDefaultDir := home != "" && cleanAbs(cfgDir) == cleanAbs(filepath.Join(home, ".claude"))

	meta := readClaudeMeta(cfgDir, home, isDefaultDir)
	candidates := p.loadClaudeCredentialCandidates(ctx, spec, cfgDir, isDefaultDir)
	if len(candidates) == 0 {
		return AccountUsage{}, errors.New("not signed in")
	}

	var lastErr error
	for _, creds := range candidates {
		u, err := p.fetchClaudeWithToken(ctx, creds.AccessToken, spec)
		if err != nil {
			lastErr = err
			if err.Error() == "auth expired" {
				continue
			}
			return AccountUsage{}, err
		}
		if u.Email == "" {
			u.Email = meta.Email
		}
		if u.Plan == "" {
			u.Plan = formatClaudePlan(meta.Plan, creds.SubscriptionType, creds.RateLimitTier)
		}
		return u, nil
	}
	if lastErr == nil {
		lastErr = errors.New("not signed in")
	}
	return AccountUsage{}, lastErr
}

func (p *Poller) fetchClaudeWithToken(ctx context.Context, accessToken string, spec AccountSpec) (AccountUsage, error) {
	if strings.TrimSpace(accessToken) == "" {
		return AccountUsage{}, errors.New("not signed in")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.claudeBaseURL()+"/api/oauth/usage", nil)
	if err != nil {
		return AccountUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1.0")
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
	return parseClaudeUsageResponse(body, spec, p.now())
}

type claudeUsageResponse struct {
	FiveHour       *claudeWindow `json:"five_hour"`
	SevenDay       *claudeWindow `json:"seven_day"`
	SevenDayOpus   *claudeWindow `json:"seven_day_opus"`
	SevenDaySonnet *claudeWindow `json:"seven_day_sonnet"`
	ExtraUsage     *struct {
		IsEnabled    bool     `json:"is_enabled"`
		MonthlyLimit *float64 `json:"monthly_limit"`
		UsedCredits  *float64 `json:"used_credits"`
		Utilization  *float64 `json:"utilization"`
	} `json:"extra_usage"`
}

type claudeWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

func parseClaudeUsageResponse(body []byte, spec AccountSpec, now time.Time) (AccountUsage, error) {
	var raw claudeUsageResponse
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
		u.Harness = state.AgentClaude
	}

	addWin := func(name string, w *claudeWindow, always bool) {
		if w == nil {
			return
		}
		if !always && w.Utilization <= 0 && w.ResetsAt == "" {
			return
		}
		var resets *time.Time
		if ts, ok := parseISO8601(w.ResetsAt); ok {
			resets = &ts
		}
		u.Windows = append(u.Windows, QuotaWindow{
			Name:        name,
			UsedPercent: clampPercent(w.Utilization),
			ResetsAt:    resets,
		})
	}

	addWin("5h", raw.FiveHour, true)
	addWin("7d", raw.SevenDay, true)
	addWin("7d opus", raw.SevenDayOpus, false)
	addWin("7d sonnet", raw.SevenDaySonnet, false)

	if raw.ExtraUsage != nil && raw.ExtraUsage.IsEnabled {
		if raw.ExtraUsage.UsedCredits != nil && raw.ExtraUsage.MonthlyLimit != nil && *raw.ExtraUsage.MonthlyLimit > 0 {
			u.Extra = fmt.Sprintf("extra $%.2f/$%.2f", *raw.ExtraUsage.UsedCredits/100.0, *raw.ExtraUsage.MonthlyLimit/100.0)
		} else if raw.ExtraUsage.Utilization != nil {
			u.Extra = fmt.Sprintf("extra %.0f%%", clampPercent(*raw.ExtraUsage.Utilization))
		}
	}

	return u, nil
}

func (p *Poller) loadClaudeCredentialCandidates(ctx context.Context, spec AccountSpec, cfgDir string, isDefaultDir bool) []claudeCredentials {
	var all []claudeCredentials
	seen := map[string]bool{}
	add := func(c claudeCredentials) {
		if c.AccessToken == "" || seen[c.AccessToken] {
			return
		}
		seen[c.AccessToken] = true
		all = append(all, c)
	}

	if spec.TokenEnv != "" {
		if tok := strings.TrimSpace(p.getenv(spec.TokenEnv)); tok != "" {
			add(claudeCredentials{AccessToken: tok})
		}
	}

	// Explicit auth_file takes priority when configured by the user.
	if spec.AuthFile != "" {
		if raw, err := os.ReadFile(spec.AuthFile); err == nil {
			if creds, ok := parseClaudeCredentialsJSON(raw); ok {
				add(creds)
			}
		}
	}

	// On macOS, Claude Code writes fresh tokens to Keychain even when an older .credentials.json exists.
	if p.goos() == "darwin" {
		var services []string
		if spec.KeychainService != "" {
			services = append(services, spec.KeychainService)
		} else {
			hashSuffix := claudeKeychainHash(cfgDir)
			if isDefaultDir {
				services = append(services, "Claude Code-credentials", "Claude Code-credentials-"+hashSuffix)
			} else {
				services = append(services, "Claude Code-credentials-"+hashSuffix)
			}
		}
		for _, svc := range services {
			raw, err := p.readKeychain(ctx, svc, spec.KeychainAccount)
			if err != nil || raw == "" {
				continue
			}
			if creds, ok := parseClaudeCredentialsJSON(decodeMaybeHex(raw)); ok {
				add(creds)
			}
		}
	}

	// File fallback: <cfgDir>/.credentials.json
	if spec.AuthFile == "" {
		credFile := filepath.Join(cfgDir, ".credentials.json")
		if raw, err := os.ReadFile(credFile); err == nil {
			if creds, ok := parseClaudeCredentialsJSON(raw); ok {
				add(creds)
			}
		}
	}

	// Partition so unexpired tokens (or tokens without ExpiresAt) are tried before expired ones.
	nowMs := p.now().UnixMilli()
	var fresh, expired []claudeCredentials
	for _, c := range all {
		if c.ExpiresAt > 0 && c.ExpiresAt < nowMs {
			expired = append(expired, c)
		} else {
			fresh = append(fresh, c)
		}
	}
	return append(fresh, expired...)
}

func claudeKeychainHash(cfgDir string) string {
	sum := sha256.Sum256([]byte(cleanAbs(cfgDir)))
	return hex.EncodeToString(sum[:])[:8]
}

func parseClaudeCredentialsJSON(raw []byte) (claudeCredentials, bool) {
	var doc struct {
		ClaudeAiOauth *struct {
			AccessToken      string `json:"accessToken"`
			SubscriptionType string `json:"subscriptionType"`
			RateLimitTier    string `json:"rateLimitTier"`
			ExpiresAt        int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
		AccessToken string `json:"accessToken"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return claudeCredentials{}, false
	}
	if doc.ClaudeAiOauth != nil && strings.TrimSpace(doc.ClaudeAiOauth.AccessToken) != "" {
		return claudeCredentials{
			AccessToken:      strings.TrimSpace(doc.ClaudeAiOauth.AccessToken),
			SubscriptionType: strings.TrimSpace(doc.ClaudeAiOauth.SubscriptionType),
			RateLimitTier:    strings.TrimSpace(doc.ClaudeAiOauth.RateLimitTier),
			ExpiresAt:        doc.ClaudeAiOauth.ExpiresAt,
		}, true
	}
	if strings.TrimSpace(doc.AccessToken) != "" {
		return claudeCredentials{AccessToken: strings.TrimSpace(doc.AccessToken)}, true
	}
	return claudeCredentials{}, false
}

func readClaudeMeta(cfgDir, home string, isDefaultDir bool) claudeAccountMeta {
	var paths []string
	if isDefaultDir && home != "" {
		paths = append(paths, filepath.Join(home, ".claude.json"))
	}
	paths = append(paths, filepath.Join(cfgDir, ".claude.json"))

	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var doc struct {
			OAuthAccount *struct {
				EmailAddress              string `json:"emailAddress"`
				PlanDisplayName           string `json:"planDisplayName"`
				OrganizationName          string `json:"organizationName"`
				OrganizationType          string `json:"organizationType"`
				OrganizationRateLimitTier string `json:"organizationRateLimitTier"`
				UserRateLimitTier         string `json:"userRateLimitTier"`
				SeatTier                  string `json:"seatTier"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(raw, &doc) != nil || doc.OAuthAccount == nil {
			continue
		}
		oa := doc.OAuthAccount
		plan := oa.PlanDisplayName
		if plan == "" {
			plan = firstNonEmptyStr(oa.UserRateLimitTier, oa.OrganizationRateLimitTier, oa.SeatTier, oa.OrganizationType)
		}
		return claudeAccountMeta{
			Email: strings.TrimSpace(oa.EmailAddress),
			Plan:  strings.TrimSpace(plan),
			Org:   strings.TrimSpace(oa.OrganizationName),
		}
	}
	return claudeAccountMeta{}
}

func formatClaudePlan(metaPlan, subType, tier string) string {
	raw := firstNonEmptyStr(metaPlan, subType, tier)
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case low == "":
		return ""
	case strings.Contains(low, "max_20x") || strings.Contains(low, "20x"):
		return "Max 20x"
	case strings.Contains(low, "max_5x") || strings.Contains(low, "5x"):
		return "Max 5x"
	case strings.Contains(low, "max"):
		return "Max"
	case strings.Contains(low, "pro"):
		return "Pro"
	case strings.Contains(low, "enterprise"):
		return "Enterprise"
	case strings.Contains(low, "team"):
		return "Team"
	default:
		if len(raw) > 16 {
			return ""
		}
		return raw
	}
}

func decodeMaybeHex(s string) []byte {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed)
	}
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) > 0 && decoded[0] == '{' {
		return decoded
	}
	return []byte(trimmed)
}

func parseISO8601(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
