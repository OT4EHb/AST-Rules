package build

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"astrules/internal/engine"
	"astrules/internal/plugin"
	"astrules/plugins"
)

func TestSplitCommand(t *testing.T) {
	args, err := splitCommand(`clang -fsyntax-only "-std=c11" '{file}'`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"clang", "-fsyntax-only", "-std=c11", "{file}"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q, want %q", args, want)
	}
	if _, err := splitCommand(`echo "unterminated`); err == nil {
		t.Fatal("expected unterminated quote error")
	}
}

func TestVerifySuccessAndFailure(t *testing.T) {
	if err := Verify("", "int main() { return 0; }", ".c"); err != nil {
		t.Fatal(err)
	}
	if err := Verify("astrules-no-such-command {file}", "x", ".c"); err == nil {
		t.Fatal("expected verify failure")
	}
	if runtime.GOOS == "windows" {
		if err := Verify(`cmd /c type {file}`, "hello-verify", ".txt"); err != nil {
			t.Fatalf("verify with cmd failed: %v", err)
		}
	} else {
		if err := Verify(`cat {file}`, "hello-verify", ".txt"); err != nil {
			t.Fatalf("verify with cat failed: %v", err)
		}
	}
}

func TestCacheKeyAndRoundTrip(t *testing.T) {
	reg := plugin.NewRegistry()
	if err := reg.LoadFS(plugins.Embedded, "builtin"); err != nil {
		t.Fatal(err)
	}
	opts := engine.Options{
		Lang: "lang.c", DSLs: []string{"dsl.bfs"}, MaxIter: 8, Strict: true,
	}
	data, err := os.ReadFile("../../example/input.c")
	if err != nil {
		t.Fatal(err)
	}
	cache := NewCache(t.TempDir())
	key, err := cache.Key(reg, opts, string(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := cache.Load(key); err != nil || ok {
		t.Fatalf("expected cache miss, got ok=%v err=%v", ok, err)
	}
	if err := cache.Store(key, "cached-result"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := cache.Load(key)
	if err != nil || !ok || got != "cached-result" {
		t.Fatalf("cache round trip failed: ok=%v got=%q err=%v", ok, got, err)
	}
	other, err := cache.Key(reg, opts, string(data)+"\n")
	if err != nil || other == key {
		t.Fatalf("cache key did not include source: %s vs %s (%v)", key, other, err)
	}
	opts.Strict = false
	other, err = cache.Key(reg, opts, string(data))
	if err != nil || other == key {
		t.Fatalf("cache key did not include options: %s vs %s (%v)", key, other, err)
	}
	if err := cache.Store("", "short-key"); err != nil {
		t.Fatalf("short key store failed: %v", err)
	}
	if got, ok, err := cache.Load(""); err != nil || !ok || got != "short-key" {
		t.Fatalf("short key load failed: ok=%v got=%q err=%v", ok, got, err)
	}
}
