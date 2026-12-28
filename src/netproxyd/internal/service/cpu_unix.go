//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func processCPUTicks(pid int) (uint64, bool) {
	content, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	_, processFields, found := strings.CutLast(string(content), ")")
	if !found {
		return 0, false
	}
	fields := strings.Fields(processFields)
	if len(fields) <= 12 {
		return 0, false
	}
	user, userErr := strconv.ParseUint(fields[11], 10, 64)
	system, systemErr := strconv.ParseUint(fields[12], 10, 64)
	return user + system, userErr == nil && systemErr == nil
}

func systemCPUTicks() (uint64, int) {
	content, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 1
	}
	var total uint64
	cpuCount := 0
	for line := range strings.SplitSeq(string(content), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			break
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "cpu" {
			if len(fields) > 1 {
				for _, value := range fields[1:] {
					part, parseErr := strconv.ParseUint(value, 10, 64)
					if parseErr == nil {
						total += part
					}
				}
			}
			continue
		}
		if after, ok := strings.CutPrefix(fields[0], "cpu"); ok {
			if _, err := strconv.Atoi(after); err == nil {
				cpuCount++
			}
		}
	}
	if cpuCount == 0 {
		cpuCount = 1
	}
	return total, cpuCount
}
