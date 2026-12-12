package codexdaemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/danhper/tmux-agents/internal/state"
)

// Thread holds read-only state observed from the local Codex daemon.
type Thread struct {
	ID         string
	Name       string
	Cwd        string
	Preview    string
	Status     state.PaneStatus
	WaitReason string
}

// RateLimitWindow holds one rolling quota window from Codex's `account/rateLimits/read`.
type RateLimitWindow struct {
	WindowDurationMins int     `json:"windowDurationMins"`
	UsedPercent        float64 `json:"usedPercent"`
	ResetsAt           int64   `json:"resetsAt"`
}

// RateLimits holds primary/secondary quota windows returned by Codex app-server.
type RateLimits struct {
	Primary   *RateLimitWindow `json:"primary"`
	Secondary *RateLimitWindow `json:"secondary"`
}

// AccountInfo holds basic identity metadata returned by Codex `account/read`.
type AccountInfo struct {
	Email    string
	PlanType string
}

// Client talks read-only JSON-RPC over a Unix-domain WebSocket to Codex's local daemon.
type Client struct {
	conn   *websocket.Conn
	nextID uint64
}

// Connect opens a WebSocket connection over the Unix socket at socketPath and performs
// the read-only initialize/initialized handshake.
func Connect(ctx context.Context, socketPath, version string) (*Client, error) {
	if socketPath == "" {
		return nil, errors.New("empty codex daemon socket path")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dctx, "unix", socketPath)
			},
		},
	}

	conn, _, err := websocket.Dial(dialCtx, "ws://localhost/rpc", &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(8 * 1024 * 1024)

	c := &Client{conn: conn}
	if version == "" {
		version = "dev"
	}
	_, err = c.request(dialCtx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "tmux_agents", "version": version},
		"capabilities": map[string]any{"experimentalApi": true},
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "init failed")
		return nil, err
	}
	if err := c.send(dialCtx, map[string]any{"method": "initialized"}); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "initialized failed")
		return nil, err
	}
	return c, nil
}

// Close closes the underlying WebSocket connection.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close(websocket.StatusNormalClosure, "")
}

func (c *Client) send(ctx context.Context, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.conn.Write(ctx, websocket.MessageText, data)
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.nextID++
	reqID := c.nextID
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if err := c.send(reqCtx, map[string]any{
		"id":     reqID,
		"method": method,
		"params": params,
	}); err != nil {
		return nil, err
	}

	for {
		msgType, data, err := c.conn.Read(reqCtx)
		if err != nil {
			return nil, err
		}
		if msgType != websocket.MessageText {
			continue
		}
		var env struct {
			ID     *uint64         `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(data, &env) != nil || env.ID == nil || *env.ID != reqID {
			continue
		}
		if len(env.Error) > 0 && string(env.Error) != "null" {
			return nil, fmt.Errorf("codex rpc %s error: %s", method, string(env.Error))
		}
		if len(env.Result) == 0 {
			return nil, fmt.Errorf("codex rpc %s missing result", method)
		}
		return env.Result, nil
	}
}

// Snapshot reads all loaded threads from the daemon (read-only: does not resume or subscribe).
func (c *Client) Snapshot(ctx context.Context) (map[string]Thread, error) {
	threads := make(map[string]Thread)
	var cursor any = nil

	for {
		rawPage, err := c.request(ctx, "thread/loaded/list", map[string]any{
			"cursor": cursor,
			"limit":  100,
		})
		if err != nil {
			return nil, err
		}
		var page struct {
			Data       []string `json:"data"`
			NextCursor *string  `json:"nextCursor"`
		}
		if err := json.Unmarshal(rawPage, &page); err != nil {
			return nil, err
		}
		for _, id := range page.Data {
			rawThread, err := c.request(ctx, "thread/read", map[string]any{
				"threadId":     id,
				"includeTurns": false,
			})
			if err != nil {
				continue
			}
			var wrapper struct {
				Thread *wireThread `json:"thread"`
			}
			if json.Unmarshal(rawThread, &wrapper) == nil && wrapper.Thread != nil {
				if th, ok := parseThread(wrapper.Thread); ok {
					threads[th.ID] = th
				}
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		if prev, ok := cursor.(string); ok && prev == *page.NextCursor {
			return nil, errors.New("repeated codex daemon cursor")
		}
		cursor = *page.NextCursor
	}
	return threads, nil
}

// ReadRateLimits queries Codex's read-only `account/rateLimits/read` JSON-RPC endpoint.
func (c *Client) ReadRateLimits(ctx context.Context) (*RateLimits, error) {
	raw, err := c.request(ctx, "account/rateLimits/read", map[string]any{})
	if err != nil {
		return nil, err
	}
	return ParseRateLimitsResult(raw)
}

// ParseRateLimitsResult parses the `result` object from `account/rateLimits/read`.
func ParseRateLimitsResult(raw json.RawMessage) (*RateLimits, error) {
	var resp struct {
		RateLimits *RateLimits      `json:"rateLimits"`
		Primary    *RateLimitWindow `json:"primary"`
		Secondary  *RateLimitWindow `json:"secondary"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if resp.RateLimits != nil {
		return resp.RateLimits, nil
	}
	if resp.Primary != nil || resp.Secondary != nil {
		return &RateLimits{Primary: resp.Primary, Secondary: resp.Secondary}, nil
	}
	return nil, errors.New("codex rateLimits missing in response")
}

// ReadAccount queries Codex's read-only `account/read` JSON-RPC endpoint.
func (c *Client) ReadAccount(ctx context.Context) (*AccountInfo, error) {
	raw, err := c.request(ctx, "account/read", map[string]any{})
	if err != nil {
		return nil, err
	}
	return ParseAccountResult(raw)
}

// ParseAccountResult parses the `result` object from `account/read`.
func ParseAccountResult(raw json.RawMessage) (*AccountInfo, error) {
	var resp struct {
		Account *struct {
			Email    string `json:"email"`
			PlanType string `json:"planType"`
		} `json:"account"`
		Email    string `json:"email"`
		PlanType string `json:"planType"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	info := &AccountInfo{
		Email:    resp.Email,
		PlanType: resp.PlanType,
	}
	if resp.Account != nil {
		if resp.Account.Email != "" {
			info.Email = resp.Account.Email
		}
		if resp.Account.PlanType != "" {
			info.PlanType = resp.Account.PlanType
		}
	}
	return info, nil
}

type wireThread struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Cwd     string `json:"cwd"`
	Preview string `json:"preview"`
	Status  *struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags"`
	} `json:"status"`
}

func parseThread(w *wireThread) (Thread, bool) {
	if w == nil || w.ID == "" || w.Status == nil {
		return Thread{}, false
	}
	var waitReason string
	for _, f := range w.Status.ActiveFlags {
		switch f {
		case "waitingOnApproval":
			waitReason = "permission"
		case "waitingOnUserInput":
			waitReason = "input"
		}
		if waitReason != "" {
			break
		}
	}
	var st state.PaneStatus
	switch w.Status.Type {
	case "active":
		if waitReason != "" {
			st = state.StatusWaiting
		} else {
			st = state.StatusRunning
		}
	case "idle":
		st = state.StatusIdle
	case "systemError":
		st = state.StatusError
	default:
		st = state.StatusUnknown
	}
	return Thread{
		ID:         w.ID,
		Name:       strings.Join(strings.Fields(w.Name), " "),
		Cwd:        w.Cwd,
		Preview:    w.Preview,
		Status:     st,
		WaitReason: waitReason,
	}, true
}
