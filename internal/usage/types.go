package usage

import (
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

const (
	// DefaultRefreshInterval is the default polling interval for plan usage.
	DefaultRefreshInterval = 120 * time.Second
	// MinRefreshInterval guards against aggressive polling of rate-limited endpoints.
	MinRefreshInterval = 30 * time.Second
	// DefaultRateLimitBackoff is applied when a provider returns HTTP 429 without Retry-After.
	DefaultRateLimitBackoff = 5 * time.Minute

	defaultClaudeBaseURL = "https://api.anthropic.com"
	defaultCodexBaseURL  = "https://chatgpt.com"
	defaultCursorBaseURL = "https://api2.cursor.sh"
	defaultGitHubBaseURL = "https://api.github.com"
)

// AccountSpec configures one harness account to track in the Plan Usage panel.
type AccountSpec struct {
	ID              string            `toml:"id" json:"id"`
	Harness         state.AgentType   `toml:"harness" json:"harness"`
	Label           string            `toml:"label" json:"label"`
	ConfigDir       string            `toml:"config_dir" json:"config_dir,omitempty"`
	AuthFile        string            `toml:"auth_file" json:"auth_file,omitempty"`
	StateDB         string            `toml:"state_db" json:"state_db,omitempty"`
	KeychainService string            `toml:"keychain_service" json:"keychain_service,omitempty"`
	KeychainAccount string            `toml:"keychain_account" json:"keychain_account,omitempty"`
	TokenEnv        string            `toml:"token_env" json:"token_env,omitempty"`
	Provider        string            `toml:"provider" json:"provider,omitempty"` // optional filter for opencode providers (anthropic, openai, github-copilot)
	Command         string            `toml:"command" json:"command,omitempty"`   // optional binary override (e.g. for agy or codex)
	Env             map[string]string `toml:"env" json:"env,omitempty"`
	Enabled         *bool             `toml:"enabled" json:"enabled,omitempty"`
	AutoDiscovered  bool              `toml:"-" json:"auto_discovered,omitempty"`
}

// IsEnabled reports whether this account is enabled (defaults to true when Enabled is nil).
func (a AccountSpec) IsEnabled() bool {
	if a.Enabled == nil {
		return true
	}
	return *a.Enabled
}

// EffectiveID returns the canonical identifier "<harness>:<label>" when ID is unset.
func (a AccountSpec) EffectiveID() string {
	if a.ID != "" {
		return a.ID
	}
	lbl := a.Label
	if lbl == "" {
		lbl = "default"
	}
	return string(a.Harness) + ":" + lbl
}

// QuotaWindow represents a single rolling or billing-cycle quota bucket.
type QuotaWindow struct {
	Name        string     `json:"name"`
	Group       string     `json:"group,omitempty"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
	Detail      string     `json:"detail,omitempty"`
}

// AccountUsage holds the latest plan usage snapshot for one account (or sub-provider).
type AccountUsage struct {
	AccountID        string          `json:"account_id"`
	Harness          state.AgentType `json:"harness"`
	Label            string          `json:"label"`
	Email            string          `json:"email,omitempty"`
	Plan             string          `json:"plan,omitempty"`
	Windows          []QuotaWindow   `json:"windows,omitempty"`
	Extra            string          `json:"extra,omitempty"`
	Error            string          `json:"error,omitempty"`
	FetchedAt        time.Time       `json:"fetched_at,omitempty"`
	Stale            bool            `json:"stale,omitempty"`
	RateLimitedUntil *time.Time      `json:"rate_limited_until,omitempty"`
}

// Snapshot holds usage results across all visible configured accounts.
type Snapshot struct {
	Accounts  []AccountUsage `json:"accounts"`
	FetchedAt time.Time      `json:"fetched_at"`
}

// Config holds the resolved usage polling & account selection settings.
type Config struct {
	Accounts        []AccountSpec
	RefreshInterval time.Duration
	AutoDiscover    bool
	Show            []string
	Hide            []string
}
