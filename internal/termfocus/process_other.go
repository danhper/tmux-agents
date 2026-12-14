//go:build !linux && !darwin

package termfocus

func readProcess(int) (Process, int, bool) {
	return Process{}, 0, false
}

func executable(int) string { return "" }

func readProcessEnv(int) map[string]string { return nil }
