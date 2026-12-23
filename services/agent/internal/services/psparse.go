package services

import (
	"path/filepath"
	"strconv"
	"strings"
)

// parsePS reads `ps -o pid=,uid=,rss=,pcpu=,args=` output.
func parsePS(out string, uid int) []Process {
	list := []Process{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		owner, err2 := strconv.Atoi(f[1])
		rss, err3 := strconv.ParseInt(f[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		p := Process{PID: pid, Own: owner == uid, MemoryBytes: rss * 1024, args: f[4:], path: f[4], Name: filepath.Base(f[4])}
		if cpu, err := strconv.ParseFloat(strings.ReplaceAll(f[3], ",", "."), 64); err == nil {
			p.CPUPercent = &cpu
		}
		list = append(list, p)
	}
	return list
}

// parsePIDText reads "pid text" lines where the text may contain spaces.
func parsePIDText(out string) map[int]string {
	m := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		pidText, rest, ok := strings.Cut(strings.TrimLeft(line, " "), " ")
		if pid, err := strconv.Atoi(pidText); ok && err == nil {
			m[pid] = strings.TrimSpace(rest)
		}
	}
	return m
}
