package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"sr/internal/core"
)

func homeOf(l core.Launch) string {
	home := os.Getenv("HOME")
	for _, s := range l.Set {
		if v, ok := strings.CutPrefix(s, "HOME="); ok {
			home = v
		}
	}
	return home
}

// launches starts an account in each way that sr does.
func launches(t *testing.T, a core.Account) (map[string]core.Launch, func()) {
	t.Helper()
	base, err := Antigravity.Base(a, core.Profile{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := Antigravity.Interactive(a, &core.Session{EventFile: filepath.Join(t.TempDir(), "s.events")}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	server, _, err := Antigravity.Headless(a, core.HeadlessRequest{Prompt: "Hello", Tmp: tmp})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]core.Launch{"one-shot": base, "session": session, "server": server}, func() {
		session.Cleanup()
		if err := os.RemoveAll(tmp); err != nil {
			t.Fatal(err)
		}
	}
}

func userKeychain(t *testing.T) (dir, db string) {
	t.Helper()
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", user)
	t.Setenv("SR_ANTIGRAVITY_BIN", "/usr/bin/true")
	dir = filepath.Join(user, "Library", "Keychains")
	db = filepath.Join(dir, "login.keychain-db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, db
}

// The native login is in the user's keychain, which macOS looks for under HOME.
func TestNativeAntigravityReachesTheKeychain(t *testing.T) {
	isolate(t)
	dir, db := userKeychain(t)
	user := os.Getenv("HOME")
	native := core.Account{Provider: "antigravity", Name: "default", Native: true}
	ls, cleanup := launches(t, native)
	check := func(name, home string) {
		t.Helper()
		if got, err := filepath.EvalSymlinks(filepath.Join(home, "Library", "Keychains")); err != nil || got != dir {
			t.Errorf("%s: keychains at %q, %v", name, got, err)
		}
	}
	for name, l := range ls {
		check(name, homeOf(l))
		if slices.Contains(l.Set, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1") {
			t.Errorf("%s: the native login is not in a file", name)
		}
	}
	// A nested sr must not link to a home that is deleted before its own.
	t.Setenv("HOME", homeOf(ls["session"]))
	inner := t.TempDir()
	linkKeychains(inner)
	t.Setenv("HOME", user)
	cleanup()
	check("nested", inner)
	if b, err := os.ReadFile(db); err != nil || string(b) != "secret" {
		t.Fatalf("clean-up reached the user's keychain: %q %v", b, err)
	}
}

// agy has one keychain entry for all logins, so a managed account that can
// reach the user's keychain runs as the native account.
func TestManagedAntigravityStaysOutOfTheKeychain(t *testing.T) {
	isolate(t)
	userKeychain(t)
	a := core.Account{Provider: "antigravity", Name: "work", Home: t.TempDir()}
	marker := filepath.Join(Antigravity.data(a), "antigravity-oauth-token-unified-session")
	ls, cleanup := launches(t, a)
	defer cleanup()
	for name, l := range ls {
		if _, err := os.Stat(filepath.Join(homeOf(l), "Library", "Keychains")); !os.IsNotExist(err) {
			t.Errorf("%s: can reach the user's keychain: %v", name, err)
		}
		if got := slices.Contains(l.Set, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"); got != (runtime.GOOS == "darwin") {
			t.Errorf("%s: file storage is %v on %s", name, got, runtime.GOOS)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marked an account without a token as signed in: %v", err)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	// Earlier versions left a token without its marker.
	if err := os.WriteFile(strings.TrimSuffix(marker, "-session"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	Antigravity.environment(a)
	if fi, err := os.Stat(marker); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("existing login would be lost: %v %v", fi, err)
	}
}
