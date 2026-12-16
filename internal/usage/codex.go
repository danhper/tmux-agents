package usage

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/state"
)

type codexTokens struct {
	AccessToken string
	AccountID   string
	Email       string
	Plan        string
}

func (p *Poller) fetchCodex(ctx context.Context, spec AccountSpec) (AccountUsage, error) {
	home := p.homeDir()
	codexHome := spec.ConfigDir
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	isDefault := home != "" && cleanAbs(codexHome) == cleanAbs(filepath.Join(home, ".codex"))

	// Strategy 1: direct auth.json (or token_env) -> ChatGPT WHAM usage API.
	if tok, ok := p.loadCodexTokens(spec, codexHome); ok {
		u, err := p.fetchCodexWithToken(ctx, tok.AccessToken, tok.AccountID, spec)
		if err == nil {
			if u.Email == "" {
				u.Email = tok.Email
			}
			if u.Plan == "" {
				u.Plan = formatCodexPlan(tok.Plan)
			}
			return u, nil
		}
		// If auth.json failed with auth/network error, try daemon fallback on default home.
		if !isDefault {
			return AccountUsage{}, err
		}
		if fallback, ferr := p.fetchCodexViaDaemon(ctx, spec); ferr == nil {
			return fallback, nil
		}
		return AccountUsage{}, err
	}

	// Strategy 2: running local Codex daemon (supports keyring credential store).
	if isDefault {
		if u, err := p.fetchCodexViaDaemon(ctx, spec); err == nil {
			return u, nil
		}
	}

	// Strategy 3: one-shot `codex app-server --stdio` for custom CODEX_HOME with keyring.
	if u, err := p.fetchCodexViaAppServer(ctx, spec, codexHome); err == nil {
		return u, nil
	}

	return AccountUsage{}, errors.New("not signed in")
}

func (p *Poller) fetchCodexWithToken(ctx context.Context, accessToken, accountID string, spec AccountSpec) (AccountUsage, error) {
	if strings.TrimSpace(accessToken) == "" {
		return AccountUsage{}, errors.New("not signed in")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.codexBaseURL()+"/backend-api/wham/usage", nil)
	if err != nil {
		return AccountUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if accountID != "" {
		req.Header.Set("ChatGPT-Account-Id", accountID)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "codex-cli")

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
	return parseCodexUsageResponse(body, spec, p.now())
}

type codexWhamResponse struct {
	Email     string `json:"email"`
	PlanType  string `json:"plan_type"`
	RateLimit *struct {
		Allowed         bool             `json:"allowed"`
		LimitReached    bool             `json:"limit_reached"`
		PrimaryWindow   *codexWhamWindow `json:"primary_window"`
		SecondaryWindow *codexWhamWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	Credits *struct {
		HasCredits bool   `json:"has_credits"`
		Unlimited  bool   `json:"unlimited"`
		Balance    string `json:"balance"`
	} `json:"credits"`
}

type codexWhamWindow struct {
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int64   `json:"limit_window_seconds"`
	ResetAfterSeconds  int64   `json:"reset_after_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

func parseCodexUsageResponse(body []byte, spec AccountSpec, now time.Time) (AccountUsage, error) {
	var raw codexWhamResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return AccountUsage{}, fmt.Errorf("invalid response: %w", err)
	}

	u := AccountUsage{
		AccountID: spec.EffectiveID(),
		Harness:   spec.Harness,
		Label:     spec.Label,
		Email:     strings.TrimSpace(raw.Email),
		Plan:      formatCodexPlan(raw.PlanType),
		FetchedAt: now,
	}
	if u.Harness == state.AgentUnknown {
		u.Harness = state.AgentCodex
	}

	addWin := func(fallbackName string, w *codexWhamWindow) {
		if w == nil {
			return
		}
		name := fallbackName
		if w.LimitWindowSeconds > 0 {
			name = formatWindowDuration(time.Duration(w.LimitWindowSeconds) * time.Second)
		}
		var resets *time.Time
		if w.ResetAt > 0 {
			ts := time.Unix(w.ResetAt, 0).UTC()
			resets = &ts
		} else if w.ResetAfterSeconds > 0 {
			ts := now.Add(time.Duration(w.ResetAfterSeconds) * time.Second).UTC()
			resets = &ts
		}
		u.Windows = append(u.Windows, QuotaWindow{
			Name:        name,
			UsedPercent: clampPercent(w.UsedPercent),
			ResetsAt:    resets,
		})
	}

	if raw.RateLimit != nil {
		addWin("5h", raw.RateLimit.PrimaryWindow)
		addWin("7d", raw.RateLimit.SecondaryWindow)
	}
	if raw.Credits != nil && raw.Credits.HasCredits {
		if raw.Credits.Unlimited {
			u.Extra = "credits unlimited"
		} else if bal := strings.TrimSpace(raw.Credits.Balance); bal != "" && bal != "0" {
			u.Extra = "credits " + bal
		}
	}
	return u, nil
}

func (p *Poller) loadCodexTokens(spec AccountSpec, codexHome string) (codexTokens, bool) {
	if spec.TokenEnv != "" {
		if tok := strings.TrimSpace(p.getenv(spec.TokenEnv)); tok != "" {
			return codexTokens{AccessToken: tok}, true
		}
	}
	authFile := spec.AuthFile
	if authFile == "" {
		authFile = filepath.Join(codexHome, "auth.json")
	}
	raw, err := os.ReadFile(authFile)
	if err != nil {
		return codexTokens{}, false
	}
	var doc struct {
		Tokens *struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
			IDToken     string `json:"id_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Tokens == nil || strings.TrimSpace(doc.Tokens.AccessToken) == "" {
		return codexTokens{}, false
	}
	email, plan, jwtAcctID := extractCodexJWTClaims(doc.Tokens.IDToken)
	if email == "" && plan == "" {
		email, plan, jwtAcctID = extractCodexJWTClaims(doc.Tokens.AccessToken)
	}
	acctID := strings.TrimSpace(doc.Tokens.AccountID)
	if acctID == "" {
		acctID = jwtAcctID
	}
	return codexTokens{
		AccessToken: strings.TrimSpace(doc.Tokens.AccessToken),
		AccountID:   acctID,
		Email:       email,
		Plan:        plan,
	}, true
}

func extractCodexJWTClaims(jwt string) (email, plan, accountID string) {
	parts := strings.Split(strings.TrimSpace(jwt), ".")
	if len(parts) < 2 {
		return "", "", ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", ""
	}
	var claims struct {
		Email string `json:"email"`
		Auth  *struct {
			PlanType  string `json:"chatgpt_plan_type"`
			AccountID string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return "", "", ""
	}
	email = strings.TrimSpace(claims.Email)
	if claims.Auth != nil {
		plan = strings.TrimSpace(claims.Auth.PlanType)
		accountID = strings.TrimSpace(claims.Auth.AccountID)
	}
	return email, plan, accountID
}

func (p *Poller) fetchCodexViaDaemon(ctx context.Context, spec AccountSpec) (AccountUsage, error) {
	sock := codexdaemon.SocketPath(p.getenv)
	if sock == "" {
		return AccountUsage{}, errors.New("no codex daemon")
	}
	if _, err := os.Stat(sock); err != nil {
		return AccountUsage{}, err
	}
	client, err := codexdaemon.Connect(ctx, sock, p.Version)
	if err != nil {
		return AccountUsage{}, err
	}
	defer func() { _ = client.Close() }()

	rl, err := client.ReadRateLimits(ctx)
	if err != nil {
		return AccountUsage{}, err
	}
	info, _ := client.ReadAccount(ctx)
	return buildCodexUsageFromRPC(rl, info, spec, p.now()), nil
}

func (p *Poller) fetchCodexViaAppServer(ctx context.Context, spec AccountSpec, codexHome string) (AccountUsage, error) {
	bin := spec.Command
	if bin == "" {
		bin = "codex"
	}
	if _, err := p.lookPath(bin); err != nil {
		return AccountUsage{}, err
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(rpcCtx, bin, "app-server", "--stdio")
	envOverrides := map[string]string{}
	for k, v := range spec.Env {
		envOverrides[k] = v
	}
	if codexHome != "" {
		envOverrides["CODEX_HOME"] = codexHome
	}
	cmd.Env = mergeEnv(os.Environ(), envOverrides)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return AccountUsage{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return AccountUsage{}, err
	}
	if err := cmd.Start(); err != nil {
		return AccountUsage{}, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	writeMsg := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(b, '\n'))
		return err
	}

	ver := p.Version
	if ver == "" {
		ver = "dev"
	}
	if err := writeMsg(map[string]any{
		"id":     1,
		"method": "initialize",
		"params": map[string]any{
			"clientInfo":   map[string]any{"name": "tmux_agents", "version": ver},
			"capabilities": map[string]any{"experimentalApi": true},
		},
	}); err != nil {
		return AccountUsage{}, err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	readResponse := func(targetID int) (json.RawMessage, error) {
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var env struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal([]byte(line), &env) != nil || env.ID == nil || *env.ID != targetID {
				continue
			}
			if len(env.Error) > 0 && string(env.Error) != "null" {
				return nil, errors.New("not signed in")
			}
			return env.Result, nil
		}
		return nil, errors.New("codex app-server closed")
	}

	if _, err := readResponse(1); err != nil {
		return AccountUsage{}, err
	}
	_ = writeMsg(map[string]any{"method": "initialized"})
	if err := writeMsg(map[string]any{"id": 2, "method": "account/rateLimits/read", "params": map[string]any{}}); err != nil {
		return AccountUsage{}, err
	}
	rawRL, err := readResponse(2)
	if err != nil {
		return AccountUsage{}, err
	}
	rl, err := codexdaemon.ParseRateLimitsResult(rawRL)
	if err != nil {
		return AccountUsage{}, err
	}

	var info *codexdaemon.AccountInfo
	if err := writeMsg(map[string]any{"id": 3, "method": "account/read", "params": map[string]any{}}); err == nil {
		if rawAcc, err := readResponse(3); err == nil {
			info, _ = codexdaemon.ParseAccountResult(rawAcc)
		}
	}
	return buildCodexUsageFromRPC(rl, info, spec, p.now()), nil
}

func buildCodexUsageFromRPC(rl *codexdaemon.RateLimits, info *codexdaemon.AccountInfo, spec AccountSpec, now time.Time) AccountUsage {
	u := AccountUsage{
		AccountID: spec.EffectiveID(),
		Harness:   spec.Harness,
		Label:     spec.Label,
		FetchedAt: now,
	}
	if u.Harness == state.AgentUnknown {
		u.Harness = state.AgentCodex
	}
	if info != nil {
		u.Email = strings.TrimSpace(info.Email)
		u.Plan = formatCodexPlan(info.PlanType)
	}
	addWin := func(fallbackName string, w *codexdaemon.RateLimitWindow) {
		if w == nil {
			return
		}
		name := fallbackName
		if w.WindowDurationMins > 0 {
			name = formatWindowDuration(time.Duration(w.WindowDurationMins) * time.Minute)
		}
		var resets *time.Time
		if w.ResetsAt > 0 {
			ts := time.Unix(w.ResetsAt, 0).UTC()
			resets = &ts
		}
		u.Windows = append(u.Windows, QuotaWindow{
			Name:        name,
			UsedPercent: clampPercent(w.UsedPercent),
			ResetsAt:    resets,
		})
	}
	if rl != nil {
		addWin("5h", rl.Primary)
		addWin("7d", rl.Secondary)
	}
	return u
}

func formatCodexPlan(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "plus":
		return "Plus"
	case "pro":
		return "Pro"
	case "prolite", "pro_lite":
		return "Pro Lite"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "free":
		return "Free"
	default:
		return strings.TrimSpace(raw)
	}
}
