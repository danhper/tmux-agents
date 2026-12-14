package termfocus

import (
	"os"
	"strconv"
	"strings"
)

var procRoot = "/proc"

func readProcess(pid int) (Process, int, bool) {
	data, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return Process{}, 0, false
	}
	return parseStat(pid, string(data))
}

func parseStat(pid int, stat string) (Process, int, bool) {
	open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return Process{}, 0, false
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 2 {
		return Process{}, 0, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return Process{}, 0, false
	}
	return Process{PID: pid, Name: stat[open+1 : end]}, parent, true
}

func executable(pid int) string {
	path, _ := os.Readlink(procRoot + "/" + strconv.Itoa(pid) + "/exe")
	return path
}

func readProcessEnv(pid int) map[string]string {
	data, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return nil
	}
	return parseNullEnv(data)
}
