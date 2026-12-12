package usage

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeFakeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return hdr + "." + base64.RawURLEncoding.EncodeToString(body) + ".sig"
}

func TestDiscoverAndConfigureMultiAccounts(t *testing.T) {
	home := t.TempDir()

	// Claude default + personal + non-dir .claude.json (should not be treated as a separate dir).
	mustWriteFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{}`)
	mustWriteFile(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"emailAddress":"work@example.com"}}`)
	mustWriteFile(t, filepath.Join(home, ".claude.personal", ".credentials.json"), `{}`)
	mustWriteFile(t, filepath.Join(home, ".claude.personal", ".claude.json"), `{"oauthAccount":{"emailAddress":"me@example.com"}}`)

	// Codex default + work.
	mustWriteFile(t, filepath.Join(home, ".codex", "auth.json"), `{}`)
	mustWriteFile(t, filepath.Join(home, ".codex-work", "auth.json"), `{}`)

	// Cursor default.
	mustWriteFile(t, filepath.Join(home, ".cursor", "auth.json"), `{}`)

	// OpenCode auth.json.
	mustWriteFile(t, filepath.Join(home, ".local", "share", "opencode", "auth.json"), `{}`)

	lookPath := func(name string) (string, error) {
		if name == "agy" {
			return "/usr/local/bin/agy", nil
		}
		return "", errors.New("not found")
	}

	// Default auto-discovery finds all 7 accounts across all 5 harnesses.
	cfg := LoadConfig(LoadOptions{
		HomeDir:  home,
		GOOS:     "linux",
		Getenv:   func(string) string { return "" },
		LookPath: lookPath,
	})
	var ids []string
	for _, a := range cfg.Accounts {
		ids = append(ids, a.EffectiveID())
	}
	wantAll := []string{
		"claude:default",
		"claude:personal",
		"codex:default",
		"codex:work",
		"agy:default",
		"cursor:default",
		"opencode:default",
	}
	if strings.Join(ids, ",") != strings.Join(wantAll, ",") {
		t.Fatalf("discovered IDs = %v, want %v", ids, wantAll)
	}

	// Tmux option @sidebar_usage_accounts filters, orders, excludes, and adds inline path accounts.
	teamDir := filepath.Join(home, "custom-claude-team")
	mustWriteFile(t, filepath.Join(teamDir, ".credentials.json"), `{}`)
	cfgFiltered := LoadConfig(LoadOptions{
		HomeDir:  home,
		GOOS:     "linux",
		Getenv:   func(string) string { return "" },
		LookPath: lookPath,
		TmuxOptions: map[string]string{
			tmux.OptSidebarUsageAccounts: "agy,claude:personal,claude:team=" + teamDir + ",codex,!codex:work",
			tmux.OptSidebarUsageInterval: "45",
		},
	})
	if cfgFiltered.RefreshInterval != 45*time.Second {
		t.Fatalf("expected 45s interval, got %v", cfgFiltered.RefreshInterval)
	}
	var filteredIDs []string
	for _, a := range cfgFiltered.Accounts {
		filteredIDs = append(filteredIDs, a.EffectiveID())
	}
	wantFiltered := []string{"agy:default", "claude:personal", "claude:team", "codex:default"}
	if strings.Join(filteredIDs, ",") != strings.Join(wantFiltered, ",") {
		t.Fatalf("filtered IDs = %v, want %v", filteredIDs, wantFiltered)
	}

	// TOML config overrides label, disables one account, and disables auto_discover when set.
	tomlPath := filepath.Join(home, ".config", "tmux-agents", "usage.toml")
	mustWriteFile(t, tomlPath, `
auto_discover = false
refresh_seconds = 90

[[accounts]]
harness = "claude"
label = "work"
config_dir = "~/.claude"

[[accounts]]
harness = "claude"
label = "hidden"
config_dir = "~/.claude.personal"
enabled = false

[[accounts]]
harness = "agy"
label = "alt"
env = { HOME = "/tmp/agy-alt" }
`)
	cfgToml := LoadConfig(LoadOptions{
		HomeDir:  home,
		GOOS:     "linux",
		Getenv:   func(string) string { return "" },
		LookPath: lookPath,
	})
	if cfgToml.RefreshInterval != 90*time.Second {
		t.Fatalf("expected 90s interval, got %v", cfgToml.RefreshInterval)
	}
	var tomlIDs []string
	for _, a := range cfgToml.Accounts {
		tomlIDs = append(tomlIDs, a.EffectiveID())
	}
	wantToml := []string{"claude:work", "agy:alt"}
	if strings.Join(tomlIDs, ",") != strings.Join(wantToml, ",") {
		t.Fatalf("toml IDs = %v, want %v", tomlIDs, wantToml)
	}
	if cfgToml.Accounts[1].Env["HOME"] != "/tmp/agy-alt" {
		t.Fatalf("expected agy env HOME=/tmp/agy-alt, got %+v", cfgToml.Accounts[1].Env)
	}
}

func TestFetchAllFiveHarnessesAndMultiAccount(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)

	// 1. Claude: account 1 from .credentials.json, account 2 from macOS keychain (hex-encoded).
	claudeWorkDir := filepath.Join(home, ".claude")
	claudePersonalDir := filepath.Join(home, ".claude.personal")
	mustWriteFile(t, filepath.Join(claudeWorkDir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"tok-claude-work","subscriptionType":"max_5x"}}`)
	mustWriteFile(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"emailAddress":"work@corp.dev","planDisplayName":"Max 5x"}}`)
	if err := os.MkdirAll(claudePersonalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(claudePersonalDir, ".claude.json"), `{"oauthAccount":{"emailAddress":"personal@me.dev","planDisplayName":"Pro"}}`)

	// 2. Codex auth.json with JWT claims.
	codexDir := filepath.Join(home, ".codex")
	codexJWT := makeFakeJWT(t, map[string]any{
		"email": "coder@openai.test",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type":  "plus",
			"chatgpt_account_id": "acct-codex-1",
		},
	})
	mustWriteFile(t, filepath.Join(codexDir, "auth.json"), `{"tokens":{"access_token":"tok-codex","account_id":"acct-codex-1","id_token":"`+codexJWT+`"}}`)

	// 3. Cursor SQLite state.vscdb.
	cursorDB := filepath.Join(home, "cursor-state.vscdb")
	db, err := sql.Open("sqlite", cursorDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO ItemTable (key, value) VALUES
		('cursorAuth/accessToken', 'tok-cursor'),
		('cursorAuth/cachedEmail', 'dev@cursor.test'),
		('cursorAuth/stripeMembershipType', 'pro');`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// 4. OpenCode auth.json with Anthropic + OpenAI + GitHub Copilot OAuth entries.
	opencodeAuth := filepath.Join(home, ".local", "share", "opencode", "auth.json")
	mustWriteFile(t, opencodeAuth, `{
		"anthropic": {"type":"oauth","access":"tok-oc-claude"},
		"openai": {"type":"oauth","access":"tok-oc-codex","accountId":"acct-oc"},
		"github-copilot": {"type":"oauth","access":"tok-oc-copilot"}
	}`)

	// Mock HTTP servers.
	claudeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/oauth/usage" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer tok-claude-work":
			_, _ = w.Write([]byte(`{
				"five_hour": {"utilization": 42.0, "resets_at": "2026-12-12T05:15:00Z"},
				"seven_day": {"utilization": 26.0, "resets_at": "2026-12-16T15:00:00Z"},
				"seven_day_sonnet": {"utilization": 5.0, "resets_at": "2026-12-16T15:00:00Z"}
			}`))
		case "Bearer tok-claude-personal":
			_, _ = w.Write([]byte(`{
				"five_hour": {"utilization": 88.0, "resets_at": "2026-12-12T04:00:00Z"},
				"seven_day": {"utilization": 60.0, "resets_at": "2026-12-15T00:00:00Z"}
			}`))
		case "Bearer tok-oc-claude":
			_, _ = w.Write([]byte(`{
				"five_hour": {"utilization": 12.0, "resets_at": "2026-12-12T06:00:00Z"}
			}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer claudeSrv.Close()

	codexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{
			"plan_type": "plus",
			"rate_limit": {
				"primary_window": {"used_percent": 15, "limit_window_seconds": 18000, "reset_at": 1797055200},
				"secondary_window": {"used_percent": 33, "limit_window_seconds": 604800, "reset_at": 1797555200}
			}
		}`))
	}))
	defer codexSrv.Close()

	cursorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/aiserver.v1.DashboardService/GetCurrentPeriodUsage" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok-cursor" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{
			"billingCycleEnd": "2026-12-24T03:00:00Z",
			"planUsage": {
				"totalSpend": 2250,
				"includedSpend": 1500,
				"limit": 2000,
				"totalPercentUsed": 75.0,
				"autoPercentUsed": 40.0,
				"apiPercentUsed": 10.0
			}
		}`))
	}))
	defer cursorSrv.Close()

	githubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/copilot_internal/user" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{
			"login": "octocat",
			"copilot_plan": "pro",
			"quota_reset_date_utc": "2027-01-01T00:00:00Z",
			"quota_snapshots": {
				"premium_interactions": {"entitlement": 300, "remaining": 240, "percent_remaining": 80.0, "unlimited": false},
				"chat": {"unlimited": true}
			}
		}`))
	}))
	defer githubSrv.Close()

	personalSvc := "Claude Code-credentials-" + claudeKeychainHash(claudePersonalDir)
	hexKeychainJSON := hex.EncodeToString([]byte(`{"claudeAiOauth":{"accessToken":"tok-claude-personal","subscriptionType":"pro"}}`))

	poller := &Poller{
		HTTPClient:       claudeSrv.Client(),
		ClaudeAPIBaseURL: claudeSrv.URL,
		CodexAPIBaseURL:  codexSrv.URL,
		CursorAPIBaseURL: cursorSrv.URL,
		GitHubAPIBaseURL: githubSrv.URL,
		HomeDir:          home,
		GOOS:             "darwin",
		Getenv:           func(string) string { return "" },
		Now:              func() time.Time { return now },
		CachePath:        filepath.Join(home, "usage-cache.json"),
		TTL:              2 * time.Minute,
		LookPath:         func(string) (string, error) { return "/bin/fake", nil },
		RunCommand: func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			if name == "security" && len(args) >= 3 && args[2] == personalSvc {
				return []byte(hexKeychainJSON), nil
			}
			if name == "agy" && len(args) >= 1 && args[0] == "usage" {
				return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
					{"name":"Gemini Models","buckets":[
						{"id":"g-w","window":"weekly","remaining_fraction":0.96,"reset_time":"2026-12-18T16:00:00Z"},
						{"id":"g-5","window":"5h","remaining_fraction":0.94,"reset_time":"2026-12-12T03:20:00Z"}
					]},
					{"name":"Claude and GPT models","buckets":[
						{"id":"3p-5","window":"5h","remaining_fraction":1.0}
					]}
				]}}}`), nil
			}
			if name == "agy" && len(args) >= 1 && args[0] == "login" {
				return []byte("Signed in as dev@antigravity.test (Google OAuth).\n"), nil
			}
			return nil, errors.New("unexpected command")
		},
	}

	accounts := []AccountSpec{
		{ID: "claude:work", Harness: state.AgentClaude, Label: "work", ConfigDir: claudeWorkDir},
		{ID: "claude:personal", Harness: state.AgentClaude, Label: "personal", ConfigDir: claudePersonalDir},
		{ID: "codex:default", Harness: state.AgentCodex, Label: "default", ConfigDir: codexDir},
		{ID: "agy:default", Harness: state.AgentAgy, Label: "default"},
		{ID: "cursor:default", Harness: state.AgentCursor, Label: "default", StateDB: cursorDB},
		{ID: "opencode:default", Harness: state.AgentOpenCode, Label: "default", AuthFile: opencodeAuth},
	}

	snap := poller.Fetch(context.Background(), accounts, false)
	// 5 single-result accounts + 3 OpenCode providers = 8 entries.
	if len(snap.Accounts) != 8 {
		t.Fatalf("expected 8 usage entries, got %d: %+v", len(snap.Accounts), snap.Accounts)
	}

	// Verify Claude work + personal.
	if snap.Accounts[0].Plan != "Max 5x" || len(snap.Accounts[0].Windows) != 3 || snap.Accounts[0].Windows[0].UsedPercent != 42 {
		t.Fatalf("unexpected claude work: %+v", snap.Accounts[0])
	}
	if snap.Accounts[1].Email != "personal@me.dev" || snap.Accounts[1].Windows[0].UsedPercent != 88 {
		t.Fatalf("unexpected claude personal (keychain hex): %+v", snap.Accounts[1])
	}

	// Verify Codex.
	if snap.Accounts[2].Email != "coder@openai.test" || snap.Accounts[2].Plan != "Plus" || len(snap.Accounts[2].Windows) != 2 {
		t.Fatalf("unexpected codex: %+v", snap.Accounts[2])
	}

	// Verify Agy (5h ordered before 7d, remaining_fraction converted to used_percent).
	agy := snap.Accounts[3]
	if agy.Email != "dev@antigravity.test" || len(agy.Windows) != 3 {
		t.Fatalf("unexpected agy: %+v", agy)
	}
	if agy.Windows[0].Name != "Gem 5h" || int(agy.Windows[0].UsedPercent+0.5) != 6 {
		t.Fatalf("expected Gem 5h ~6%% used, got %+v", agy.Windows[0])
	}
	if agy.Windows[1].Name != "Gem 7d" || int(agy.Windows[1].UsedPercent+0.5) != 4 {
		t.Fatalf("expected Gem 7d ~4%% used, got %+v", agy.Windows[1])
	}

	// Verify Cursor.
	cur := snap.Accounts[4]
	if cur.Email != "dev@cursor.test" || cur.Plan != "Pro" || len(cur.Windows) != 3 || cur.Extra != "on-demand $7.50" {
		t.Fatalf("unexpected cursor: %+v", cur)
	}

	// Verify OpenCode (anthropic, openai, copilot).
	ocCopilot := snap.Accounts[7]
	if ocCopilot.Harness != state.AgentOpenCode || ocCopilot.Label != "copilot" || ocCopilot.Plan != "Pro" {
		t.Fatalf("unexpected opencode copilot: %+v", ocCopilot)
	}
	if len(ocCopilot.Windows) != 1 || ocCopilot.Windows[0].UsedPercent != 20 || ocCopilot.Windows[0].Detail != "60/300" {
		t.Fatalf("unexpected copilot window: %+v", ocCopilot.Windows)
	}
}

func TestPollerDiskCacheAndRateLimitStaleFallback(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	mustWriteFile(t, filepath.Join(claudeDir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"tok"}}`)

	var calls atomic.Int32
	var return429 atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if return429.Load() {
			w.Header().Set("Retry-After", "300")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":31.0,"resets_at":"2026-12-12T06:00:00Z"}}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	poller := &Poller{
		HTTPClient:       srv.Client(),
		ClaudeAPIBaseURL: srv.URL,
		HomeDir:          home,
		GOOS:             "linux",
		Getenv:           func(string) string { return "" },
		Now:              func() time.Time { return now },
		CachePath:        filepath.Join(home, "usage-cache.json"),
		TTL:              2 * time.Minute,
	}
	accs := []AccountSpec{{ID: "claude:default", Harness: state.AgentClaude, Label: "default", ConfigDir: claudeDir}}

	// First call fetches live.
	s1 := poller.Fetch(context.Background(), accs, false)
	if calls.Load() != 1 || len(s1.Accounts) != 1 || s1.Accounts[0].Windows[0].UsedPercent != 31 {
		t.Fatalf("first fetch unexpected: calls=%d snap=%+v", calls.Load(), s1)
	}

	// Second call within TTL hits disk cache (zero additional HTTP requests).
	now = now.Add(30 * time.Second)
	s2 := poller.Fetch(context.Background(), accs, false)
	if calls.Load() != 1 || s2.Accounts[0].Stale {
		t.Fatalf("expected cache hit without HTTP call, calls=%d snap=%+v", calls.Load(), s2)
	}

	// After TTL expires and server returns 429, stale windows are preserved and backoff prevents hammering.
	return429.Store(true)
	now = now.Add(3 * time.Minute)
	s3 := poller.Fetch(context.Background(), accs, false)
	if calls.Load() != 2 || !s3.Accounts[0].Stale || len(s3.Accounts[0].Windows) != 1 || s3.Accounts[0].Error != "rate limited" {
		t.Fatalf("expected stale preserved on 429, calls=%d snap=%+v", calls.Load(), s3)
	}

	// Immediate follow-up respects RateLimitedUntil without hitting HTTP again.
	now = now.Add(1 * time.Minute)
	s4 := poller.Fetch(context.Background(), accs, false)
	if calls.Load() != 2 || !s4.Accounts[0].Stale {
		t.Fatalf("expected backoff to suppress HTTP call, calls=%d snap=%+v", calls.Load(), s4)
	}
}

func TestPrefersUnexpiredCredentialCandidateOverExpiredStore(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)

	// Claude: expired .credentials.json + fresh macOS Keychain entry.
	claudeDir := filepath.Join(home, ".claude")
	expiredMs := now.Add(-24 * time.Hour).UnixMilli()
	freshMs := now.Add(2 * time.Hour).UnixMilli()
	mustWriteFile(t, filepath.Join(claudeDir, ".credentials.json"),
		`{"claudeAiOauth":{"accessToken":"tok-expired","expiresAt":`+jsonNumber(expiredMs)+`}}`)

	// Cursor: expired keychain JWT + fresh state.vscdb JWT.
	expiredCursorJWT := makeFakeJWT(t, map[string]any{"exp": now.Add(-24 * time.Hour).Unix()})
	freshCursorJWT := makeFakeJWT(t, map[string]any{"exp": now.Add(24 * time.Hour).Unix()})
	cursorDB := filepath.Join(home, "state.vscdb")
	db, err := sql.Open("sqlite", cursorDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO ItemTable (key, value) VALUES ('cursorAuth/accessToken', ?);`, freshCursorJWT)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	claudeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":20.0}}`))
	}))
	defer claudeSrv.Close()

	cursorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+freshCursorJWT {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"planUsage":{"totalPercentUsed":12.0}}`))
	}))
	defer cursorSrv.Close()

	poller := &Poller{
		HTTPClient:       claudeSrv.Client(),
		ClaudeAPIBaseURL: claudeSrv.URL,
		CursorAPIBaseURL: cursorSrv.URL,
		HomeDir:          home,
		GOOS:             "darwin",
		Getenv:           func(string) string { return "" },
		Now:              func() time.Time { return now },
		CachePath:        filepath.Join(home, "cache.json"),
		TTL:              time.Minute,
		RunCommand: func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			if name == "security" && len(args) >= 3 && args[2] == "Claude Code-credentials" {
				return []byte(`{"claudeAiOauth":{"accessToken":"tok-fresh","expiresAt":` + jsonNumber(freshMs) + `}}`), nil
			}
			if name == "security" && len(args) >= 3 && args[2] == "cursor-access-token" {
				return []byte(expiredCursorJWT), nil
			}
			return nil, errors.New("not found")
		},
	}

	snap := poller.Fetch(context.Background(), []AccountSpec{
		{ID: "claude:default", Harness: state.AgentClaude, Label: "default", ConfigDir: claudeDir},
		{ID: "cursor:default", Harness: state.AgentCursor, Label: "default", StateDB: cursorDB},
	}, false)

	if len(snap.Accounts) != 2 {
		t.Fatalf("expected 2 accounts, got %+v", snap.Accounts)
	}
	if snap.Accounts[0].Error != "" || len(snap.Accounts[0].Windows) != 1 || snap.Accounts[0].Windows[0].UsedPercent != 20 {
		t.Fatalf("expected fresh claude keychain token to succeed, got %+v", snap.Accounts[0])
	}
	if snap.Accounts[1].Error != "" || len(snap.Accounts[1].Windows) != 1 || snap.Accounts[1].Windows[0].UsedPercent != 12 {
		t.Fatalf("expected fresh cursor state.vscdb token to succeed, got %+v", snap.Accounts[1])
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
