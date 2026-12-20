package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	sessions "github.com/baum-ai/agentsessions/titles"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/hook"
	"github.com/danhper/tmux-agents/internal/notify"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/setup"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
	"github.com/danhper/tmux-agents/internal/tui"
	"github.com/danhper/tmux-agents/internal/update"
	"github.com/danhper/tmux-agents/internal/usage"
)

// Version is set via -ldflags "-X github.com/danhper/tmux-agents/internal/cli.Version=..."
var Version = ""

// ResolvedVersion returns the build version, falling back to Go build info.
func ResolvedVersion() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "0.1.0-dev"
}

// IO holds streams used by CLI commands (overridable in unit tests).
type IO struct {
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
	Getenv func(string) string
}

// NewRootCmd constructs the root cobra command.
func NewRootCmd(streams IO) *cobra.Command {
	if streams.In == nil {
		streams.In = os.Stdin
	}
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.ErrOut == nil {
		streams.ErrOut = os.Stderr
	}
	if streams.Getenv == nil {
		streams.Getenv = os.Getenv
	}

	root := &cobra.Command{
		Use:           "tmux-agents",
		Short:         "Tmux sidebar TUI monitoring AI coding agents in real-time",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       ResolvedVersion(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTUI(streams)
		},
	}
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.ErrOut)

	root.AddCommand(
		newVersionCmd(streams),
		newInitCmd(streams),
		newSelfUpdateCmd(streams),
		newHookCmd(streams),
		newSetupCmd(streams),
		newToggleCmd(streams),
		newToggleAllCmd(streams),
		newAutoCloseCmd(),
		newSyncWidthCmd(),
		newSetStatusCmd(streams),
		newJumpCmd(streams),
		newUsageCmd(streams),
	)
	return root
}

// Execute runs the CLI and exits with an appropriate status code.
func Execute() int {
	cmd := NewRootCmd(IO{})
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runTUI(streams IO) error {
	paneID := strings.TrimSpace(streams.Getenv("TMUX_PANE"))
	if paneID == "" {
		return errors.New("tmux-agents TUI must be run inside tmux ($TMUX_PANE is unset)")
	}
	store, err := state.Open(state.DefaultDir(streams.Getenv))
	if err != nil {
		return err
	}
	tc := tmux.NewClient()
	tc.Getenv = streams.Getenv
	model := tui.NewModel(store, tc, paneID, ResolvedVersion())
	defer model.Close()

	prog := tea.NewProgram(model)
	_, err = prog.Run()
	return err
}

func newVersionCmd(streams IO) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Fprintln(streams.Out, ResolvedVersion())
		},
	}
}

func newInitCmd(streams IO) *cobra.Command {
	var printOnly bool
	var binaryFlag string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Load tmux-agents keybindings, options, and hooks into tmux",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if printOnly {
				_, err := streams.Out.Write(tmux.EmbeddedConfig)
				return err
			}
			return tmux.NewClient().Init(cmd.Context(), binaryFlag)
		},
	}
	cmd.Flags().BoolVar(&printOnly, "print", false, "Print the embedded tmux configuration without loading it into tmux")
	cmd.Flags().StringVar(&binaryFlag, "binary", "", "Binary path to store in @agent_sidebar_bin (default: current executable)")
	return cmd
}

func newSelfUpdateCmd(streams IO) *cobra.Command {
	var dryRun bool
	var force bool
	var targetVersion string
	var binaryFlag string

	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Update tmux-agents to the latest GitHub release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := update.Run(cmd.Context(), update.Options{
				CurrentVersion: ResolvedVersion(),
				TargetVersion:  targetVersion,
				DryRun:         dryRun,
				Force:          force,
				BinaryPath:     binaryFlag,
				APIBaseURL:     streams.Getenv("TMUX_AGENTS_UPDATE_API_URL"),
				Getenv:         streams.Getenv,
			})
			if err != nil {
				return err
			}
			if res.DryRun {
				fmt.Fprintf(streams.Out, "Current version: %s\n", res.CurrentVersion)
				if res.NeedsUpdate {
					fmt.Fprintf(streams.Out, "Target version:  %s\n", res.LatestVersion)
					fmt.Fprintf(streams.Out, "Target binary:   %s\n", res.BinaryPath)
					fmt.Fprintf(streams.Out, "Asset:           %s\n", res.AssetName)
					fmt.Fprintf(streams.Out, "Download URL:    %s\n", res.AssetURL)
					fmt.Fprintf(streams.Out, "Dry run: would download, verify SHA-256 checksum, and replace %s.\n", res.BinaryPath)
				} else {
					fmt.Fprintf(streams.Out, "Latest version:  %s\n", res.LatestVersion)
					fmt.Fprintln(streams.Out, "Already up to date (dry run).")
				}
				return nil
			}
			if !res.Updated {
				fmt.Fprintf(streams.Out, "tmux-agents is already up to date (%s).\n", res.CurrentVersion)
				return nil
			}
			fmt.Fprintf(streams.Out, "Updated tmux-agents from %s to %s (%s).\n", res.CurrentVersion, res.LatestVersion, res.BinaryPath)
			fmt.Fprintln(streams.Out, "Run `tmux-agents init` (or reload tmux) and restart open sidebars to use the new version.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Check for updates and print planned actions without modifying any files")
	cmd.Flags().BoolVar(&force, "force", false, "Reinstall even if already on the target version")
	cmd.Flags().StringVar(&targetVersion, "version", "", "Install a specific release tag (e.g. v0.2.0) instead of latest")
	cmd.Flags().StringVar(&binaryFlag, "binary", "", "Target binary path to replace (default: current executable)")
	return cmd
}

func newHookCmd(streams IO) *cobra.Command {
	return &cobra.Command{
		Use:   "hook <agent> <event>",
		Short: "Process a coding agent hook payload from stdin",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return hook.Run(cmd.Context(), hook.Env{
				Tmux: tmux.NewClient(),
				NewNotifier: func(opts map[string]string) notify.Sender {
					return notify.NewSender(opts, remote.DefaultBin, exec.LookPath, func() bool {
						return remote.Available(streams.Getenv)
					})
				},
				Getenv:    streams.Getenv,
				Ancestors: proc.ReadAncestors,
				Stdin:     streams.In,
				Stdout:    streams.Out,
			}, args[0], args[1])
		},
	}
}

func newSetupCmd(streams IO) *cobra.Command {
	var installFlag bool
	var binaryFlag string

	cmd := &cobra.Command{
		Use:   "setup [claude|codex|cursor|agy|opencode|codex-daemon|telepane]",
		Short: "Print or install hook configuration for supported agents",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			opts := setup.Options{
				Getenv: streams.Getenv,
				Binary: binaryFlag,
			}
			if len(args) == 0 {
				data, err := setup.Manifest(opts)
				if err != nil {
					return err
				}
				fmt.Fprintln(streams.Out, string(data))
				return nil
			}
			target := strings.ToLower(strings.TrimSpace(args[0]))
			if target == "codex-daemon" {
				path, err := setup.SetupCodexDaemon(opts)
				if err != nil {
					return err
				}
				fmt.Fprintf(streams.Out, "Enabled Codex daemon pane mapping in %s. Restart Codex clients to apply it.\n", path)
				return nil
			}
			if target == "telepane" {
				if !installFlag {
					fmt.Fprintln(streams.Out, setup.TelepaneInventoryBlock())
					fmt.Fprintln(streams.Out, strings.TrimRight(setup.TelepaneMirrorBlock(opts), "\n"))
					return nil
				}
				res, err := setup.InstallTelepane(opts)
				if err != nil {
					return err
				}
				if res.AddedInventory {
					fmt.Fprintf(streams.Out, "Added [inventory] to %s so telepane publishes %s\n", res.Path, tmux.OptPaneRole)
				}
				if res.AddedMirror {
					fmt.Fprintf(streams.Out, "Added the %s mirror to %s\n", setup.TelepaneMirrorName, res.Path)
				}
				if res.ManualInventory {
					fmt.Fprintf(streams.Out, "%s has an [inventory] table that does not publish %s: add %q to its options, or this machine's sidebar panes are listed as shells on your other machines\n", res.Path, tmux.OptPaneRole, tmux.OptPaneRole)
				}
				if !res.Changed() {
					fmt.Fprintf(streams.Out, "%s already has what tmux-agents needs; nothing changed\n", res.Path)
					return nil
				}
				fmt.Fprintln(streams.Out, "Next: run `telepane service restart` so telepane picks up the change, on every machine you want to see here.")
				return nil
			}
			if installFlag {
				path, err := setup.Install(target, opts)
				if err != nil {
					return err
				}
				fmt.Fprintf(streams.Out, "Installed %s hooks into %s\n", target, path)
				return nil
			}
			data, err := setup.Snippet(target, opts)
			if err != nil {
				return err
			}
			fmt.Fprintln(streams.Out, string(data))
			return nil
		},
	}
	cmd.Flags().BoolVar(&installFlag, "install", false, "Merge hooks directly into the agent's config file (creates .bak backup); for telepane, add the mirror and the published pane role to its config")
	cmd.Flags().StringVar(&binaryFlag, "binary", "", "Binary path/command to write into hook entries (default: tmux-agents)")
	return cmd
}

func newToggleCmd(_ IO) *cobra.Command {
	var createOnly bool
	var inherit bool
	cmd := &cobra.Command{
		Use:   "toggle [window_id] [pane_path]",
		Short: "Toggle the sidebar pane in a tmux window",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := tmux.ToggleOptions{
				CreateOnly: createOnly,
				Inherit:    inherit,
			}
			if len(args) >= 1 {
				opts.WindowID = args[0]
			}
			if len(args) >= 2 {
				opts.PanePath = args[1]
			}
			return tmux.NewClient().Toggle(cmd.Context(), opts)
		},
	}
	cmd.Flags().BoolVar(&createOnly, "create-only", false, "Only create the sidebar if absent; never close it")
	cmd.Flags().BoolVar(&inherit, "inherit", false, "Only create the sidebar if the previous window in the session has one open")
	return cmd
}

func newToggleAllCmd(_ IO) *cobra.Command {
	return &cobra.Command{
		Use:   "toggle-all",
		Short: "Toggle the sidebar across all tmux windows",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return tmux.NewClient().ToggleAll(cmd.Context(), "")
		},
	}
}

func newAutoCloseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "auto-close <window_id>",
		Short: "Close a window if only sidebar panes remain (called from pane-exited hook)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tmux.NewClient().AutoClose(cmd.Context(), args[0])
		},
	}
}

func newSyncWidthCmd() *cobra.Command {
	var exclude string
	cmd := &cobra.Command{
		Use:   "sync-width [window_id]",
		Short: "Restore sidebar panes to their fixed width (called from tmux hooks)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			windowID := ""
			if len(args) == 1 {
				windowID = args[0]
			}
			return tmux.NewClient().SyncWidth(cmd.Context(), windowID, exclude)
		},
	}
	cmd.Flags().StringVar(&exclude, "exclude", "", "Window id to leave untouched")
	return cmd
}

func newSetStatusCmd(streams IO) *cobra.Command {
	return &cobra.Command{
		Use:   "set-status <running|background|waiting|idle|error|clear>",
		Short: "Manually set or clear status for the current tmux pane",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			paneID := strings.TrimSpace(streams.Getenv("TMUX_PANE"))
			if paneID == "" {
				return errors.New("$TMUX_PANE is unset")
			}
			store, err := state.Open(state.DefaultDir(streams.Getenv))
			if err != nil {
				return err
			}
			st := strings.ToLower(strings.TrimSpace(args[0]))
			if st == "clear" {
				return store.DeletePane(paneID)
			}
			_, err = store.UpdatePane(paneID, func(p *state.PaneState) {
				p.Status = state.PaneStatus(st)
				if p.Status == state.StatusRunning || p.Status == state.StatusIdle {
					p.Attention = false
					p.WaitReason = ""
				}
			})
			return err
		},
	}
}

func newJumpCmd(streams IO) *cobra.Command {
	var paneFlag string
	var clientFlag string

	cmd := &cobra.Command{
		Use:   "jump",
		Short: "Interactive fuzzy go-to-anything picker across all tmux panes (agents ranked first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			tc := tmux.NewClient()
			tc.Getenv = streams.Getenv
			store, _ := state.Open(state.DefaultDir(streams.Getenv))
			var codexThreads map[string]codexdaemon.Thread
			if sock := codexdaemon.SocketPath(streams.Getenv); sock != "" {
				if _, err := os.Stat(sock); err == nil {
					if cl, err := codexdaemon.Connect(ctx, sock, ResolvedVersion()); err == nil {
						codexThreads, _ = cl.Snapshot(ctx)
						_ = cl.Close()
					}
				}
			}

			items, err := tui.LoadJumpItems(ctx, tc, store, sessions.NewScanner(), codexThreads)
			if err != nil {
				return err
			}
			opts := tc.GlobalOptions(ctx)
			if tmux.OptionEnabled(opts, tmux.OptSidebarRemote) {
				if agents, others, _, err := remote.LoadAll(remote.Dir(streams.Getenv)); err == nil {
					if added := tui.RemoteJumpItems(agents, others, opts); len(added) > 0 {
						items = append(items, added...)
						tui.SortJumpItems(items)
					}
				}
			}
			model := tui.NewJumpModel(items, opts)
			prog := tea.NewProgram(model)
			if _, err := prog.Run(); err != nil {
				return err
			}
			if model.Chosen != nil {
				sourcePane := strings.TrimSpace(paneFlag)
				if sourcePane == "" {
					sourcePane = strings.TrimSpace(streams.Getenv("TMUX_PANE"))
				}
				if model.Chosen.Host != "" {
					bin := strings.TrimSpace(opts[tmux.OptSidebarTelepaneBin])
					target := model.Chosen.Target()
					windowID, err := remote.Open(ctx, bin, target)
					if err != nil {
						return err
					}
					_, err = tc.FocusTelepaneWindow(ctx, windowID, target, sourcePane, strings.TrimSpace(clientFlag))
					return err
				}
				return tc.FocusPaneWithOptions(ctx, tmux.FocusOptions{
					SessionName:  model.Chosen.SessionName,
					WindowID:     model.Chosen.WindowID,
					PaneID:       model.Chosen.PaneID,
					SourcePaneID: sourcePane,
					SourceClient: strings.TrimSpace(clientFlag),
				})
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&paneFlag, "pane", "", "Originating tmux pane ID (defaults to $TMUX_PANE)")
	cmd.Flags().StringVar(&clientFlag, "client", "", "Originating tmux client TTY")
	return cmd
}

func newUsageCmd(streams IO) *cobra.Command {
	var jsonOut bool
	var refresh bool
	var listOnly bool
	var accountsFlag string
	var configFlag string

	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Inspect configured plan usage accounts and current quota consumption",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			var tmuxOpts map[string]string
			if strings.TrimSpace(streams.Getenv("TMUX")) != "" {
				tmuxOpts = tmux.NewClient().GlobalOptions(ctx)
			}
			var extraClaude, extraCodex []string
			if store, err := state.Open(state.DefaultDir(streams.Getenv)); err == nil {
				if all, err := store.ReadAllPanes(); err == nil {
					for _, ps := range all {
						if ps.ClaudeConfigDir != "" {
							extraClaude = append(extraClaude, ps.ClaudeConfigDir)
						}
						if ps.CodexHome != "" {
							extraCodex = append(extraCodex, ps.CodexHome)
						}
					}
				}
			}

			cfg := usage.LoadConfig(usage.LoadOptions{
				Getenv:          streams.Getenv,
				TmuxOptions:     tmuxOpts,
				ConfigPath:      configFlag,
				AccountsSpec:    accountsFlag,
				ExtraClaudeDirs: extraClaude,
				ExtraCodexDirs:  extraCodex,
			})

			if listOnly {
				if jsonOut {
					enc := json.NewEncoder(streams.Out)
					enc.SetIndent("", "  ")
					return enc.Encode(cfg.Accounts)
				}
				if len(cfg.Accounts) == 0 {
					fmt.Fprintln(streams.Out, "No usage accounts discovered or configured.")
					return nil
				}
				for _, a := range cfg.Accounts {
					src := a.ConfigDir
					if src == "" {
						src = a.AuthFile
					}
					if src == "" {
						src = a.StateDB
					}
					if src != "" {
						fmt.Fprintf(streams.Out, "%-20s (%s)\n", a.EffectiveID(), src)
					} else {
						fmt.Fprintln(streams.Out, a.EffectiveID())
					}
				}
				return nil
			}

			poller := usage.NewPoller(cfg.RefreshInterval, ResolvedVersion())
			poller.Getenv = streams.Getenv
			snap := poller.Fetch(ctx, cfg.Accounts, refresh)

			if jsonOut {
				enc := json.NewEncoder(streams.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(snap)
			}
			if len(snap.Accounts) == 0 {
				fmt.Fprintln(streams.Out, "No usage accounts discovered or configured.")
				return nil
			}
			now := time.Now()
			for i, acc := range snap.Accounts {
				if i > 0 {
					fmt.Fprintln(streams.Out)
				}
				hdr := acc.Harness.Label()
				if acc.Label != "" && acc.Label != "default" {
					hdr += " · " + acc.Label
				}
				if acc.Email != "" {
					hdr += " <" + acc.Email + ">"
				}
				if acc.Plan != "" {
					hdr += " (" + acc.Plan + ")"
				}
				if acc.Stale {
					hdr += " [cached]"
				}
				fmt.Fprintln(streams.Out, hdr)
				if len(acc.Windows) == 0 {
					msg := acc.Error
					if msg == "" {
						msg = "no quota data"
					}
					fmt.Fprintf(streams.Out, "  %s\n", msg)
					continue
				}
				for _, w := range acc.Windows {
					resetStr := ""
					if w.ResetsAt != nil {
						d := w.ResetsAt.Sub(now).Round(time.Minute)
						if d <= 0 {
							resetStr = " (resets now)"
						} else {
							resetStr = fmt.Sprintf(" (resets in %s)", d)
						}
					}
					if w.Detail == "unlimited" {
						fmt.Fprintf(streams.Out, "  %-10s unlimited%s\n", w.Name, resetStr)
					} else if w.Detail != "" {
						fmt.Fprintf(streams.Out, "  %-10s %5.1f%% (%s)%s\n", w.Name, w.UsedPercent, w.Detail, resetStr)
					} else {
						fmt.Fprintf(streams.Out, "  %-10s %5.1f%%%s\n", w.Name, w.UsedPercent, resetStr)
					}
				}
				if acc.Extra != "" {
					fmt.Fprintf(streams.Out, "  %s\n", acc.Extra)
				}
				if acc.Stale && acc.Error != "" {
					fmt.Fprintf(streams.Out, "  cached: %s\n", acc.Error)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output usage snapshot as JSON")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Bypass local disk cache and fetch fresh usage")
	cmd.Flags().BoolVar(&listOnly, "list", false, "List resolved accounts without querying remote endpoints")
	cmd.Flags().StringVar(&accountsFlag, "accounts", "", "Comma-separated harness/account filter override (same syntax as @sidebar_usage_accounts)")
	cmd.Flags().StringVar(&configFlag, "config", "", "Path to usage.toml config file")
	return cmd
}

// Keep context import used cleanly for future subcommands.
var _ = context.Background
