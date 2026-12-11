package setup

import _ "embed"

// OpenCodeTUIPlugin is the bundled OpenCode 2.5+ TUI plugin source.
//
//go:embed opencode/tui.js
var OpenCodeTUIPlugin []byte
