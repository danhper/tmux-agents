package main

import (
	"os"

	"github.com/danhper/tmux-agents/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
