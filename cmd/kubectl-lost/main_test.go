package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunArgs(t *testing.T) {
	cases := []struct {
		name             string
		args             []string
		wantCode         int
		wantOut, wantErr string // substrings; "" means the stream must be empty
	}{
		{"-h: help on stdout", []string{"-h"}, 0, "Usage:", ""},
		{"--help: help on stdout", []string{"--help"}, 0, "Usage:", ""},
		{"unknown flag: error and help on stderr", []string{"--probe"}, 2, "", "unknown flag: --probe"},
		{"kubectl flag -n accepted", []string{"-n", "web", "-h"}, 0, "Usage:", ""},
		{"one arg: help on stderr", []string{"a"}, 2, "", "Usage:"},
		{"two args: not implemented", []string{"a", "b"}, 2, "", "not implemented yet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := run(c.args, &out, &errb)
			if code != c.wantCode {
				t.Errorf("exit code = %d, want %d", code, c.wantCode)
			}
			check(t, "stdout", out.String(), c.wantOut)
			check(t, "stderr", errb.String(), c.wantErr)
		})
	}
}

// A broken ~/.kube/lost.yaml is a tool error (exit 2), not a failed check (exit 1).
// Load fails before any network call, so no cluster is needed.
func TestRunBadConfigExits2(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeFile(t, filepath.Join(home, ".kube", "lost.yaml"), "contexts:\n  c:\n    kube_proxy: {}\n")
	kc := filepath.Join(home, "kubeconfig")
	writeFile(t, kc, `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {}}]
contexts: [{name: c, context: {cluster: c, user: u}}]
current-context: c
`)

	var out, errb bytes.Buffer
	code := run([]string{"--kubeconfig", kc}, &out, &errb)
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(out.String(), "✗ config") || !strings.Contains(out.String(), "kube_proxy") {
		t.Errorf("stdout should name the config error, got:\n%s", out.String())
	}
}

func check(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s should be empty, got:\n%s", stream, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s should contain %q, got:\n%s", stream, want, got)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
