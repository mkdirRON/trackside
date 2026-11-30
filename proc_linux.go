//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
)

// parentInfo returns a process's parent and its command name.
func parentInfo(pid int) (ppid int, comm string, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", false
	}
	s := string(b)
	open, close := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || close < open {
		return 0, "", false
	}
	fields := strings.Fields(s[close+1:]) // state, ppid, ...
	if len(fields) < 2 {
		return 0, "", false
	}
	ppid, err = strconv.Atoi(fields[1])
	return ppid, s[open+1 : close], err == nil
}
