package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

type openCodeAuthEntry struct {
	Type      string `json:"type"`
	Access    string `json:"access"`
	Refresh   string `json:"refresh"`
	Key       string `json:"key"`
	AccountID string `json:"accountId"`
	Expires   int64  `json:"expires"`
}

func (p *Poller) fetchOpenCode(ctx context.Context, spec AccountSpec) ([]AccountUsage, error) {
	authPath := spec.AuthFile
	if authPath == "" && spec.ConfigDir != "" {
		authPath = filepath.Join(spec.ConfigDir, "auth.json")
	}
	if authPath == "" {
		files := discoverOpenCodeAuthFiles(p.homeDir(), p.goos(), p.getenv)
		if len(files) > 0 {
			authPath = files[0]
		}
	}
	if authPath == "" {
		return nil, errors.New("not signed in")
	}

	raw, err := os.ReadFile(authPath)
	if err != nil {
		return nil, errors.New("not signed in")
	}

	var entries map[string]openCodeAuthEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("invalid auth.json: %w", err)
	}

	providerOrder := []string{"anthropic", "openai", "github-copilot"}
	var keys []string
	for _, k := range providerOrder {
		if _, ok := entries[k]; ok {
			keys = append(keys, k)
		}
	}
	var extraKeys []string
	for k := range entries {
		if !slices.Contains(providerOrder, k) {
			extraKeys = append(extraKeys, k)
		}
	}
	slices.Sort(extraKeys)
	keys = append(keys, extraKeys...)

	var results []AccountUsage
	filterProv := strings.ToLower(strings.TrimSpace(spec.Provider))

	for _, prov := range keys {
		entry := entries[prov]
		lowProv := strings.ToLower(strings.TrimSpace(prov))
		if filterProv != "" && lowProv != filterProv && !openCodeProviderMatchesAlias(lowProv, filterProv) {
			continue
		}
		if entry.Type != "" && !strings.EqualFold(entry.Type, "oauth") {
			continue
		}

		subSpec := spec
		subSpec.Harness = state.AgentOpenCode
		subLabel := openCodeShortProvider(lowProv)
		if spec.Label != "" && spec.Label != "default" {
			subSpec.Label = spec.Label + "/" + subLabel
		} else {
			subSpec.Label = subLabel
		}
		subSpec.ID = "opencode:" + subSpec.Label

		switch lowProv {
		case "anthropic", "claude":
			if strings.TrimSpace(entry.Access) == "" {
				continue
			}
			u, err := p.fetchClaudeWithToken(ctx, entry.Access, subSpec)
			if err != nil {
				u = AccountUsage{
					AccountID: subSpec.ID,
					Harness:   state.AgentOpenCode,
					Label:     subSpec.Label,
					Error:     shortError(err),
					FetchedAt: p.now(),
				}
			}
			u.Harness = state.AgentOpenCode
			results = append(results, u)

		case "openai", "codex", "chatgpt":
			if strings.TrimSpace(entry.Access) == "" {
				continue
			}
			u, err := p.fetchCodexWithToken(ctx, entry.Access, entry.AccountID, subSpec)
			if err != nil {
				u = AccountUsage{
					AccountID: subSpec.ID,
					Harness:   state.AgentOpenCode,
					Label:     subSpec.Label,
					Error:     shortError(err),
					FetchedAt: p.now(),
				}
			}
			u.Harness = state.AgentOpenCode
			results = append(results, u)

		case "github-copilot", "copilot":
			tok := firstNonEmptyStr(entry.Access, entry.Refresh)
			if tok == "" {
				continue
			}
			u, err := p.fetchGitHubCopilotUsage(ctx, tok, subSpec)
			if err != nil {
				u = AccountUsage{
					AccountID: subSpec.ID,
					Harness:   state.AgentOpenCode,
					Label:     subSpec.Label,
					Error:     shortError(err),
					FetchedAt: p.now(),
				}
			}
			u.Harness = state.AgentOpenCode
			results = append(results, u)
		}
	}

	if len(results) == 0 {
		return nil, errors.New("no oauth plans")
	}
	return results, nil
}

func openCodeProviderMatchesAlias(prov, alias string) bool {
	switch alias {
	case "claude", "anthropic":
		return prov == "anthropic" || prov == "claude"
	case "codex", "openai", "chatgpt":
		return prov == "openai" || prov == "codex" || prov == "chatgpt"
	case "copilot", "github-copilot":
		return prov == "github-copilot" || prov == "copilot"
	default:
		return false
	}
}

func openCodeShortProvider(prov string) string {
	switch prov {
	case "anthropic", "claude":
		return "anthropic"
	case "openai", "codex", "chatgpt":
		return "openai"
	case "github-copilot", "copilot":
		return "copilot"
	default:
		return prov
	}
}

type copilotUserResponse struct {
	Login             string `json:"login"`
	CopilotPlan       string `json:"copilot_plan"`
	QuotaResetDateUTC string `json:"quota_reset_date_utc"`
	QuotaSnapshots    *struct {
		PremiumInteractions *copilotQuotaSnapshot `json:"premium_interactions"`
		Chat                *copilotQuotaSnapshot `json:"chat"`
		Completions         *copilotQuotaSnapshot `json:"completions"`
	} `json:"quota_snapshots"`
}

type copilotQuotaSnapshot struct {
	Entitlement      int     `json:"entitlement"`
	Remaining        int     `json:"remaining"`
	PercentRemaining float64 `json:"percent_remaining"`
	Unlimited        bool    `json:"unlimited"`
}

func (p *Poller) fetchGitHubCopilotUsage(ctx context.Context, token string, spec AccountSpec) (AccountUsage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.githubBaseURL()+"/copilot_internal/user", nil)
	if err != nil {
		return AccountUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Editor-Version", "vscode/1.96.0")
	req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.24.0")
	req.Header.Set("Copilot-Integration-Id", "vscode-chat")
	req.Header.Set("User-Agent", "GitHubCopilotChat/0.24.0")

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
	return parseCopilotUsageResponse(body, spec, p.now())
}

func parseCopilotUsageResponse(body []byte, spec AccountSpec, now time.Time) (AccountUsage, error) {
	var raw copilotUserResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return AccountUsage{}, fmt.Errorf("invalid response: %w", err)
	}

	u := AccountUsage{
		AccountID: spec.EffectiveID(),
		Harness:   state.AgentOpenCode,
		Label:     spec.Label,
		Email:     strings.TrimSpace(raw.Login),
		Plan:      formatCopilotPlan(raw.CopilotPlan),
		FetchedAt: now,
	}

	var resets *time.Time
	if ts, ok := parseISO8601(raw.QuotaResetDateUTC); ok {
		resets = &ts
	}

	addSnap := func(name string, snap *copilotQuotaSnapshot, includeIfUnlimited bool) {
		if snap == nil {
			return
		}
		if snap.Unlimited {
			if includeIfUnlimited {
				u.Windows = append(u.Windows, QuotaWindow{
					Name:        name,
					UsedPercent: 0,
					ResetsAt:    resets,
					Detail:      "unlimited",
				})
			}
			return
		}
		usedPct := clampPercent(100.0 - snap.PercentRemaining)
		if snap.Entitlement > 0 && snap.PercentRemaining == 0 && snap.Remaining > 0 {
			usedPct = clampPercent(float64(snap.Entitlement-snap.Remaining) / float64(snap.Entitlement) * 100.0)
		}
		detail := ""
		if snap.Entitlement > 0 {
			used := snap.Entitlement - snap.Remaining
			detail = fmt.Sprintf("%d/%d", used, snap.Entitlement)
		}
		u.Windows = append(u.Windows, QuotaWindow{
			Name:        name,
			UsedPercent: usedPct,
			ResetsAt:    resets,
			Detail:      detail,
		})
	}

	if qs := raw.QuotaSnapshots; qs != nil {
		addSnap("Prem", qs.PremiumInteractions, true)
		addSnap("Chat", qs.Chat, false)
		addSnap("Comp", qs.Completions, false)
	}
	return u, nil
}

func formatCopilotPlan(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "individual", "pro":
		return "Pro"
	case "individual_pro", "pro_plus":
		return "Pro+"
	case "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	case "free":
		return "Free"
	default:
		return strings.TrimSpace(raw)
	}
}
