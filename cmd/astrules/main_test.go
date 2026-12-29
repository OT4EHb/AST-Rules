package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestReorderArgs(t *testing.T) {
	got := reorderArgs([]string{"input.c", "--lang=c", "-o", "out.c", "--dsl", "dsl.bfs"})
	want := []string{"--lang=c", "-o", "out.c", "--dsl", "dsl.bfs", "input.c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = reorderArgs([]string{"--", "-weird-file.c", "--lang=c"})
	want = []string{"--", "-weird-file.c", "--lang=c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCLICppDesugarVerifyAndCache(t *testing.T) {
	cxx, err := exec.LookPath("clang++")
	if err != nil {
		t.Skip("clang++ unavailable")
	}
	bin := filepath.Join(t.TempDir(), "astrules"+map[bool]string{true: ".exe", false: ""}[runtime.GOOS == "windows"])
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", bin, ".")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, data)
	}
	run := func(args ...string) (string, string, error) {
		cmd := exec.Command(bin, args...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
	input := filepath.Join("..", "..", "example", "cpp", "input.cpp")
	want, err := os.ReadFile(filepath.Join("..", "..", "example", "cpp", "expected.cpp"))
	if err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	checkArgs := []string{
		"--lang=cpp", "--dsl=cpp.sync", "--check", "--cache-dir", cacheDir,
		"--verify-cmd", fmt.Sprintf("%q -std=c++17 -Wall -Wextra -fsyntax-only {file}", cxx),
		input,
	}
	if _, stderr, err := run(checkArgs...); err != nil {
		t.Fatalf("CLI --check failed: %v\n%s", err, stderr)
	}
	args := []string{"--lang=cpp", "--dsl=cpp.sync", "--cache-dir", cacheDir, input}
	stdout, stderr, err := run(args...)
	if err != nil {
		t.Fatalf("CLI transform failed: %v\n%s", err, stderr)
	}
	if norm(stdout) != norm(string(want)) {
		t.Fatalf("CLI golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", stdout, want)
	}
	if !strings.Contains(stderr, "cache hit") {
		t.Fatalf("expected cache hit on second run, stderr=%q", stderr)
	}
	rulesOut, stderr, err := run("--lang=cpp", "--dsl=cpp.sync", "--dump-rules")
	if err != nil || !strings.Contains(rulesOut, "dsl.cpp.sync:cpp_sync_expand") {
		t.Fatalf("--dump-rules failed: %v\n%s\n%s", err, rulesOut, stderr)
	}
}

func norm(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
