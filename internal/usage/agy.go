package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

var agySignedInEmailRe = regexp.MustCompile(`(?i)signed in as\s+([^\s()]+)`)

type agyUsageJSON struct {
	Status  string `json:"status"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string  `json:"id"`
					Name              string  `json:"name"`
					Window            string  `json:"window"`
					RemainingFraction float64 `json:"remaining_fraction"`
					ResetTime         string  `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func (p *Poller) fetchAgy(ctx context.Context, spec AccountSpec) (AccountUsage, error) {
	bin := spec.Command
	if bin == "" {
		bin = "agy"
	}
	if _, err := p.lookPath(bin); err != nil {
		return AccountUsage{}, errors.New("agy not found")
	}

	env := agyEnv(spec)
	out, err := p.runCmd(ctx, env, bin, "usage", "--json")
	if err != nil {
		msg := strings.ToLower(strings.TrimSpace(string(out)))
		if strings.Contains(msg, "not signed in") || strings.Contains(msg, "login") || strings.Contains(msg, "auth") {
			return AccountUsage{}, errors.New("not signed in")
		}
		return AccountUsage{}, errors.New("agy usage failed")
	}

	u, err := parseAgyUsageJSON(out, spec, p.now())
	if err != nil {
		return AccountUsage{}, err
	}

	// Best-effort email lookup via `agy login --status`.
	statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if statusOut, err := p.runCmd(statusCtx, env, bin, "login", "--status"); err == nil {
		if m := agySignedInEmailRe.FindStringSubmatch(string(statusOut)); len(m) == 2 {
			u.Email = strings.TrimSpace(m[1])
		}
	}

	return u, nil
}

func agyEnv(spec AccountSpec) []string {
	overrides := map[string]string{}
	if spec.ConfigDir != "" {
		overrides["HOME"] = spec.ConfigDir
	}
	for k, v := range spec.Env {
		overrides[k] = v
	}
	if len(overrides) == 0 {
		return nil
	}
	return mergeEnv(os.Environ(), overrides)
}

func parseAgyUsageJSON(raw []byte, spec AccountSpec, now time.Time) (AccountUsage, error) {
	// Extract JSON object even if CLI printed a leading notice line.
	trimmed := strings.TrimSpace(string(raw))
	if idx := strings.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	var doc agyUsageJSON
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
		return AccountUsage{}, fmt.Errorf("invalid agy usage: %w", err)
	}
	if doc.Command == nil || doc.Command.Data == nil {
		return AccountUsage{}, errors.New("no quota data")
	}

	u := AccountUsage{
		AccountID: spec.EffectiveID(),
		Harness:   spec.Harness,
		Label:     spec.Label,
		FetchedAt: now,
	}
	if u.Harness == state.AgentUnknown {
		u.Harness = state.AgentAgy
	}

	multiGroup := len(doc.Command.Data.Groups) > 1
	for _, grp := range doc.Command.Data.Groups {
		shortGrp := shortenAgyGroup(grp.Name)
		// Order 5h before weekly within each group for consistency with Claude/Codex.
		var ordered []int
		for i, b := range grp.Buckets {
			if strings.EqualFold(b.Window, "5h") {
				ordered = append(ordered, i)
			}
		}
		for i, b := range grp.Buckets {
			if !strings.EqualFold(b.Window, "5h") {
				ordered = append(ordered, i)
			}
		}
		for _, idx := range ordered {
			b := grp.Buckets[idx]
			winLbl := shortenAgyWindow(b.Window, b.Name)
			name := winLbl
			if multiGroup && shortGrp != "" {
				name = shortGrp + " " + winLbl
			}
			var resets *time.Time
			if ts, ok := parseISO8601(b.ResetTime); ok {
				resets = &ts
			}
			used := clampPercent((1.0 - b.RemainingFraction) * 100.0)
			u.Windows = append(u.Windows, QuotaWindow{
				Name:        name,
				Group:       grp.Name,
				UsedPercent: used,
				ResetsAt:    resets,
			})
		}
	}
	return u, nil
}

func shortenAgyGroup(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(low, "gemini"):
		return "Gem"
	case strings.Contains(low, "claude") || strings.Contains(low, "gpt") || strings.Contains(low, "3p"):
		return "3P"
	default:
		fields := strings.Fields(name)
		if len(fields) > 0 {
			w := fields[0]
			if len(w) > 6 {
				w = w[:6]
			}
			return w
		}
		return ""
	}
}

func shortenAgyWindow(window, name string) string {
	low := strings.ToLower(strings.TrimSpace(window))
	switch low {
	case "5h", "five_hour", "five-hour":
		return "5h"
	case "weekly", "7d", "week":
		return "7d"
	case "daily", "24h", "1d":
		return "1d"
	}
	lowName := strings.ToLower(name)
	switch {
	case strings.Contains(lowName, "five hour") || strings.Contains(lowName, "5h"):
		return "5h"
	case strings.Contains(lowName, "weekly") || strings.Contains(lowName, "7d"):
		return "7d"
	default:
		if window != "" {
			return window
		}
		return "win"
	}
}
