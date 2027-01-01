package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStablePathSurvivesHomebrewUpgrade(t *testing.T) {
	prefix := t.TempDir()
	install := func(version string) string {
		t.Helper()
		exe := filepath.Join(prefix, "Cellar", "sr", version, "bin", "sr")
		if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, []byte(version), 0755); err != nil {
			t.Fatal(err)
		}
		return exe
	}
	old := install("0.5.1")
	if got := StablePath(old); got != old {
		t.Fatalf("without an opt link: got %s, want %s", got, old)
	}

	opt := filepath.Join(prefix, "opt", "sr")
	if err := os.MkdirAll(filepath.Dir(opt), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/sr/0.5.1", opt); err != nil {
		t.Fatal(err)
	}
	stable := StablePath(old)
	if want := filepath.Join(opt, "bin", "sr"); stable != want {
		t.Fatalf("got %s, want %s", stable, want)
	}

	install("0.7.0")
	if err := os.Remove(opt); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/sr/0.7.0", opt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(prefix, "Cellar", "sr", "0.5.1")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(stable); err != nil || string(b) != "0.7.0" {
		t.Fatalf("after the upgrade: %q, %v", b, err)
	}
	// A supervisor still running the deleted version launches again on a handoff.
	if got := StablePath(old); got != stable {
		t.Fatalf("from the deleted version: got %s, want %s", got, stable)
	}
}

func TestStablePathLeavesOtherPaths(t *testing.T) {
	for _, exe := range []string{"/usr/local/bin/sr", "/opt/homebrew/bin/sr", "/home/me/go/bin/sr", "/sr", "sr"} {
		if got := StablePath(exe); got != exe {
			t.Errorf("StablePath(%q) = %q", exe, got)
		}
	}
}
