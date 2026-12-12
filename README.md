# tmux-agents (TPM plugin branch)

Lightweight branch containing only the TPM bootstrap script for [`danhper/tmux-agents`](https://github.com/danhper/tmux-agents).

Install with TPM in `~/.tmux.conf`:

```tmux
set -g @plugin 'danhper/tmux-agents#plugin'
```

On load, `tmux-agents.tmux` uses an existing `tmux-agents` binary or downloads the matching prebuilt release archive (verified with `checksums.txt`) and runs `tmux-agents init`.
