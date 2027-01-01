// Package daemon installs `sr serve` as a per-user background service:
// a launchd agent on macOS, a systemd user unit on Linux.
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"sr/internal/core"
	"sr/internal/tailnet"
)

// Config is what the service runs with.
type Config struct {
	Addr    string `json:"addr"`
	TLSCert string `json:"tls_cert,omitempty"`
	TLSKey  string `json:"tls_key,omitempty"`
	// Tailscale publishes the (loopback) service inside the tailnet over
	// HTTPS on the same port.
	Tailscale bool `json:"tailscale,omitempty"`
}

// Port is the TCP port in Addr.
func (c Config) Port() int {
	_, p, _ := net.SplitHostPort(c.Addr)
	n, _ := strconv.Atoi(p)
	return n
}

// Daemon describes the service for the current user and platform.
type Daemon struct {
	Root  string // sr's state directory
	Exe   string // the sr binary the service runs
	Home  string
	Path  string // PATH for the service, so it can find the agent CLIs
	GOOS  string
	Label string
}

func New(root string) (*Daemon, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	exe = core.StablePath(exe)
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	label := os.Getenv("SR_DAEMON_LABEL")
	if label == "" {
		label = "dev.sr.serve"
	}
	return &Daemon{Root: root, Exe: exe, Home: home, Path: os.Getenv("PATH"), GOOS: runtime.GOOS, Label: label}, nil
}

// Loopback reports whether addr only accepts connections from this machine.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func (d *Daemon) KeyPath() string    { return filepath.Join(d.Root, "api-key") }
func (d *Daemon) configPath() string { return filepath.Join(d.Root, "daemon.json") }

// Config returns what the installed service was set up with.
func (d *Daemon) Config() (Config, error) {
	var c Config
	b, err := os.ReadFile(d.configPath())
	if err != nil {
		return c, errors.New("the daemon is not installed (run `sr daemon install`)")
	}
	return c, json.Unmarshal(b, &c)
}

// PairingLink is what a client app opens or scans to connect: the address
// clients should use and the API key.
func (d *Daemon) PairingLink() (link, address string, err error) {
	c, err := d.Config()
	if err != nil {
		return "", "", err
	}
	key, err := os.ReadFile(d.KeyPath())
	if err != nil {
		return "", "", err
	}
	host, _, _ := net.SplitHostPort(c.Addr)
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	switch {
	case c.Tailscale:
		self, _, err := tailnet.Status(context.Background())
		if err != nil {
			return "", "", err
		}
		address = fmt.Sprintf("https://%s:%d", self.DNSName, c.Port())
		name = self.Name
	case Loopback(c.Addr):
		return "", "", errors.New("the daemon only listens on this machine; reinstall it with --tailscale (or a reachable --addr) to pair another device")
	default:
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			host, _ = os.Hostname()
		}
		scheme := "http"
		if c.TLSCert != "" {
			scheme = "https"
		}
		address = fmt.Sprintf("%s://%s:%d", scheme, host, c.Port())
	}
	q := url.Values{"url": {address}, "key": {strings.TrimSpace(string(key))}, "name": {name}}
	// Spaces as %20: not every URL parser reads "+" in a query as a space.
	return "sr://pair?" + strings.ReplaceAll(q.Encode(), "+", "%20"), address, nil
}
func (d *Daemon) logPath() string { return filepath.Join(d.Root, "daemon.log") }

func (d *Daemon) UnitPath() string {
	if d.GOOS == "darwin" {
		return filepath.Join(d.Home, "Library", "LaunchAgents", d.Label+".plist")
	}
	return filepath.Join(d.Home, ".config", "systemd", "user", d.Label+".service")
}

func (d *Daemon) LogHint() string {
	if d.GOOS == "darwin" {
		return d.logPath()
	}
	return "journalctl --user -u " + d.Label
}

// args is the service's command line.
func (d *Daemon) args(c Config) []string {
	a := []string{d.Exe, "serve", "--addr", c.Addr, "--key-file", d.KeyPath()}
	if c.TLSCert != "" {
		a = append(a, "--tls-cert", c.TLSCert, "--tls-key", c.TLSKey)
	}
	return a
}

func xmlEscape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Plist renders the launchd agent definition.
func (d *Daemon) Plist(c Config) string {
	var args strings.Builder
	for _, a := range d.args(c) {
		fmt.Fprintf(&args, "\t\t<string>%s</string>\n", xmlEscape(a))
	}
	env := fmt.Sprintf("\t\t<key>PATH</key>\n\t\t<string>%s</string>\n", xmlEscape(d.Path))
	if home := os.Getenv("SR_HOME"); home != "" {
		env += fmt.Sprintf("\t\t<key>SR_HOME</key>\n\t\t<string>%s</string>\n", xmlEscape(home))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
%s	</array>
	<key>EnvironmentVariables</key>
	<dict>
%s	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, xmlEscape(d.Label), args.String(), env, xmlEscape(d.logPath()), xmlEscape(d.logPath()))
}

// systemdQuote quotes one word for an Exec line or Environment assignment.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

// Unit renders the systemd user unit.
func (d *Daemon) Unit(c Config) string {
	var words []string
	for _, a := range d.args(c) {
		words = append(words, systemdQuote(a))
	}
	env := "Environment=" + systemdQuote("PATH="+d.Path) + "\n"
	if home := os.Getenv("SR_HOME"); home != "" {
		env += "Environment=" + systemdQuote("SR_HOME="+home) + "\n"
	}
	return fmt.Sprintf(`[Unit]
Description=sr chat completions API
After=network-online.target

[Service]
ExecStart=%s
%sRestart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, strings.Join(words, " "), env)
}

// ensureKey creates the API key file if there is none.
func (d *Daemon) ensureKey() (created bool, err error) {
	if b, err := os.ReadFile(d.KeyPath()); err == nil && strings.TrimSpace(string(b)) != "" {
		return false, os.Chmod(d.KeyPath(), 0o600)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return false, err
	}
	return true, os.WriteFile(d.KeyPath(), []byte("sr-"+hex.EncodeToString(raw)+"\n"), 0o600)
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *Daemon) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// Install writes the service definition and (re)starts the service. It
// reports whether a new API key was generated.
func (d *Daemon) Install(c Config) (keyCreated bool, err error) {
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return false, fmt.Errorf("invalid address %q: %v", c.Addr, err)
	}
	for _, f := range []string{c.TLSCert, c.TLSKey} {
		if f != "" && !filepath.IsAbs(f) {
			return false, fmt.Errorf("%s: TLS files must be absolute paths, because the service does not run in this directory", f)
		}
	}
	if c.Tailscale && !Loopback(c.Addr) {
		return false, errors.New("--tailscale publishes a loopback service; leave --addr on 127.0.0.1")
	}
	if c.Tailscale && c.TLSCert != "" {
		return false, errors.New("--tailscale provides HTTPS itself; do not combine it with --tls-cert")
	}
	if keyCreated, err = d.ensureKey(); err != nil {
		return false, err
	}
	if old, err := d.Config(); err == nil && old.Tailscale && (!c.Tailscale || old.Port() != c.Port()) {
		tailnet.ServeOff(old.Port()) // the previous install published a port we no longer use
	}
	saved, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(d.configPath(), saved, 0o600); err != nil {
		return keyCreated, err
	}
	if err := d.start(c); err != nil {
		return keyCreated, err
	}
	if c.Tailscale {
		return keyCreated, tailnet.Serve(c.Port())
	}
	return keyCreated, nil
}

// start writes the service definition and (re)starts the service.
func (d *Daemon) start(c Config) error {
	if err := os.MkdirAll(filepath.Dir(d.UnitPath()), 0o755); err != nil {
		return err
	}
	switch d.GOOS {
	case "darwin":
		exec.Command("launchctl", "bootout", d.domain()+"/"+d.Label).Run() // replace a running one
		if err := os.WriteFile(d.UnitPath(), []byte(d.Plist(c)), 0o644); err != nil {
			return err
		}
		// launchd can refuse a bootstrap while the old instance is still
		// shutting down.
		var err error
		for attempt := 0; attempt < 10; attempt++ {
			if err = run("launchctl", "bootstrap", d.domain(), d.UnitPath()); err == nil {
				return nil
			}
			time.Sleep(300 * time.Millisecond)
		}
		return err
	case "linux":
		if err := os.WriteFile(d.UnitPath(), []byte(d.Unit(c)), 0o644); err != nil {
			return err
		}
		if err := run("systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		if err := run("systemctl", "--user", "enable", d.Label+".service"); err != nil {
			return err
		}
		return run("systemctl", "--user", "restart", d.Label+".service")
	}
	return fmt.Errorf("the daemon is not supported on %s", d.GOOS)
}

// Uninstall stops the service and removes its definition.
func (d *Daemon) Uninstall() error {
	if _, err := os.Stat(d.UnitPath()); err != nil {
		return errors.New("the daemon is not installed")
	}
	if c, err := d.Config(); err == nil && c.Tailscale {
		tailnet.ServeOff(c.Port())
	}
	os.Remove(d.configPath())
	switch d.GOOS {
	case "darwin":
		exec.Command("launchctl", "bootout", d.domain()+"/"+d.Label).Run()
	case "linux":
		exec.Command("systemctl", "--user", "disable", "--now", d.Label+".service").Run()
		defer exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	return os.Remove(d.UnitPath())
}

// Status describes whether the service is installed and running.
func (d *Daemon) Status() string {
	if _, err := os.Stat(d.UnitPath()); err != nil {
		return "not installed"
	}
	running := false
	switch d.GOOS {
	case "darwin":
		out, err := exec.Command("launchctl", "print", d.domain()+"/"+d.Label).Output()
		running = err == nil && strings.Contains(string(out), "state = running")
	case "linux":
		running = exec.Command("systemctl", "--user", "is-active", "--quiet", d.Label+".service").Run() == nil
	}
	state := "installed but not running"
	if running {
		state = "running"
	}
	return fmt.Sprintf("%s\nunit: %s\nlogs: %s", state, d.UnitPath(), d.LogHint())
}
