# README demo for tmux-agents. Regenerate from the repository root with:
#
#   vhs demo/demo.tape
#
# Requires vhs (https://github.com/charmbracelet/vhs), tmux, git, go and python3.
# The agents are scripted (demo/fake-agent.sh) but drive the real hook pipeline.

Output demo/demo.gif

Require tmux
Require git
Require go
Require python3

Set Shell bash
Set FontSize 14
Set Width 1440
Set Height 820
Set Padding 12
Set Theme "Catppuccin Mocha"
Set TypingSpeed 60ms
Set CursorBlink false

Hide
Type "demo/setup.sh" Enter
Wait+Screen@90s /demo ready/
Type "clear" Enter
Type "(sleep 0.3; tmux -L tmux-agents-demo wait-for -S demo-go) & tmux -L tmux-agents-demo attach -t work" Enter
Sleep 300ms
Show

# Four agents across two sessions start working; the sidebar tracks them live.
Sleep 3.8s

# The Claude agent in the other window needs approval: focus the sidebar, select it, jump.
Ctrl+B
Left
Sleep 500ms
Type "k"
Sleep 600ms
Enter
Sleep 700ms

# Approve; the agent finishes and the sidebar shows its reply.
Type "y"
Sleep 1.6s

# Back to the sidebar: browse the Git tab for this repository.
Ctrl+B
Left
Sleep 400ms
Shift+Tab
Sleep 2s

Hide
Ctrl+B
Type "d"
Sleep 500ms
Type "tmux -L tmux-agents-demo kill-server" Enter
Sleep 1s
