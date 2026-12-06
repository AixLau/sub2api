package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacLaunchAgent(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "AixLau & Codex", macBinary)
	logFile := filepath.Join(dir, "proxy.log")
	plist := filepath.Join(dir, macLabel+".plist")
	if err := os.WriteFile(plist, []byte(launchAgent(program, logFile)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, field := range []struct {
		key, want string
	}{
		{"Label", macLabel},
		{"ProgramArguments.0", program},
		{"ProgramArguments.1", "serve"},
		{"RunAtLoad", "true"},
		{"KeepAlive", "true"},
		{"StandardErrorPath", logFile},
	} {
		out, err := exec.Command("/usr/bin/plutil", "-extract", field.key, "raw", "-o", "-", plist).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != field.want {
			t.Errorf("%s = %q, want %q (error: %v)", field.key, got, field.want, err)
		}
	}
}
