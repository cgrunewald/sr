package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testDaemon(t *testing.T, goos string) *Daemon {
	t.Setenv("SR_HOME", "")
	return &Daemon{Root: t.TempDir(), Exe: "/opt/my tools/sr", Home: "/home/u", Path: "/usr/bin:/opt/a&b/bin",
		GOOS: goos, Label: "dev.sr.serve"}
}

func TestPlist(t *testing.T) {
	d := testDaemon(t, "darwin")
	p := d.Plist(Config{Addr: "0.0.0.0:8787", TLSCert: "/c.pem", TLSKey: "/k.pem"})
	for _, want := range []string{
		"<string>/opt/my tools/sr</string>", "<string>serve</string>", "<string>0.0.0.0:8787</string>",
		"<string>" + d.KeyPath() + "</string>", "<string>--tls-cert</string>", "<string>/k.pem</string>",
		"<string>/usr/bin:/opt/a&amp;b/bin</string>", "<key>KeepAlive</key>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist is missing %q", want)
		}
	}
	if strings.Contains(p, "sr-") {
		t.Error("the API key itself must not be written into the plist")
	}
	if _, err := exec.LookPath("plutil"); err == nil {
		f := filepath.Join(t.TempDir(), "x.plist")
		os.WriteFile(f, []byte(p), 0o600)
		if out, err := exec.Command("plutil", "-lint", f).CombinedOutput(); err != nil {
			t.Fatalf("plutil rejects the plist: %s", out)
		}
	}
	if d.UnitPath() != "/home/u/Library/LaunchAgents/dev.sr.serve.plist" {
		t.Errorf("unit path %q", d.UnitPath())
	}
}

func TestSystemdUnit(t *testing.T) {
	d := testDaemon(t, "linux")
	d.Path = `/usr/bin:/weird $HOME/100%`
	u := d.Unit(Config{Addr: "127.0.0.1:8787"})
	for _, want := range []string{
		`ExecStart="/opt/my tools/sr" "serve" "--addr" "127.0.0.1:8787" "--key-file" "` + d.KeyPath() + `"`,
		`Environment="PATH=/usr/bin:/weird $$HOME/100%%"`, "Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit is missing %q\n%s", want, u)
		}
	}
	if strings.Contains(u, "--tls-cert") {
		t.Error("TLS flags present without TLS configured")
	}
	if d.UnitPath() != "/home/u/.config/systemd/user/dev.sr.serve.service" {
		t.Errorf("unit path %q", d.UnitPath())
	}
}

func TestEnsureKey(t *testing.T) {
	d := testDaemon(t, "linux")
	created, err := d.ensureKey()
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	first, _ := os.ReadFile(d.KeyPath())
	if fi, _ := os.Stat(d.KeyPath()); fi.Mode().Perm() != 0o600 || len(strings.TrimSpace(string(first))) != 67 {
		t.Fatalf("key file mode %v, key %q", fi.Mode().Perm(), first)
	}
	// Reinstalling must keep the key clients already have.
	if created, _ := d.ensureKey(); created {
		t.Fatal("an existing key was replaced")
	}
	if second, _ := os.ReadFile(d.KeyPath()); string(second) != string(first) {
		t.Fatal("key changed")
	}
}

func TestLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:1": true, "localhost:1": true, "[::1]:1": true,
		"0.0.0.0:1": false, ":8787": false, "192.168.1.5:1": false, "bad": false,
	} {
		if Loopback(addr) != want {
			t.Errorf("Loopback(%q) = %v", addr, !want)
		}
	}
}

func TestInstallRejectsRelativeTLSPaths(t *testing.T) {
	d := testDaemon(t, "plan9")
	if _, err := d.Install(Config{Addr: "127.0.0.1:1", TLSCert: "cert.pem", TLSKey: "key.pem"}); err == nil ||
		!strings.Contains(err.Error(), "absolute") {
		t.Fatalf("err = %v", err)
	}
}
