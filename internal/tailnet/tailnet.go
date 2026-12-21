// Package tailnet talks to the local Tailscale client: who is on the tailnet,
// which peers run sr, and publishing sr inside the tailnet over HTTPS.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Binary finds the tailscale command line tool.
func Binary() (string, error) {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale",
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/usr/bin/tailscale"} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("tailscale is not installed on this machine")
}

// Node is a machine on the tailnet.
type Node struct {
	Name    string // short host name
	DNSName string // MagicDNS name without the trailing dot
	OS      string
	Online  bool
}

type statusNode struct {
	HostName string
	DNSName  string
	OS       string
	Online   bool
}

// ParseStatus reads `tailscale status --json`.
func ParseStatus(data []byte) (self Node, peers []Node, err error) {
	var st struct {
		BackendState string
		Self         statusNode
		Peer         map[string]statusNode
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return self, nil, err
	}
	if st.BackendState != "Running" {
		return self, nil, fmt.Errorf("tailscale is not connected (state: %s)", st.BackendState)
	}
	conv := func(n statusNode) Node {
		return Node{Name: n.HostName, DNSName: strings.TrimSuffix(n.DNSName, "."), OS: n.OS, Online: n.Online}
	}
	self = conv(st.Self)
	self.Online = true
	for _, p := range st.Peer {
		if p.DNSName != "" {
			peers = append(peers, conv(p))
		}
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].DNSName < peers[j].DNSName })
	return self, peers, nil
}

// Status asks the local Tailscale client about the tailnet.
func Status(ctx context.Context) (self Node, peers []Node, err error) {
	bin, err := Binary()
	if err != nil {
		return self, nil, err
	}
	out, err := exec.CommandContext(ctx, bin, "status", "--json").Output()
	if err != nil {
		return self, nil, fmt.Errorf("tailscale status: %w", err)
	}
	return ParseStatus(out)
}

// Service is an sr server found on the tailnet.
type Service struct {
	Name string `json:"name"`
	Host string `json:"host"`
	URL  string `json:"url"`
	OS   string `json:"os"`
	Self bool   `json:"self"`
}

// IdentityPath is the unauthenticated endpoint an sr server identifies itself on.
const IdentityPath = "/.well-known/sr"

var probeClient = &http.Client{Timeout: 2500 * time.Millisecond}

// probe returns the base URL the node serves sr on, or "".
func probe(ctx context.Context, host string, port int) string {
	for _, scheme := range []string{"https", "http"} {
		base := fmt.Sprintf("%s://%s:%d", scheme, host, port)
		req, err := http.NewRequestWithContext(ctx, "GET", base+IdentityPath, nil)
		if err != nil {
			continue
		}
		resp, err := probeClient.Do(req)
		if err != nil {
			continue
		}
		var id struct {
			Service string `json:"service"`
		}
		err = json.NewDecoder(resp.Body).Decode(&id)
		resp.Body.Close()
		if err == nil && resp.StatusCode == 200 && id.Service == "sr" {
			return base
		}
	}
	return ""
}

// Find probes the nodes for sr servers listening on port.
func Find(ctx context.Context, self Node, peers []Node, port int) []Service {
	nodes := append([]Node{self}, peers...)
	found := make([]*Service, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		if !n.Online || n.DNSName == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if url := probe(ctx, n.DNSName, port); url != "" {
				found[i] = &Service{Name: n.Name, Host: n.DNSName, URL: url, OS: n.OS, Self: i == 0}
			}
		}()
	}
	wg.Wait()
	out := []Service{}
	for _, s := range found {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out
}

// Discover lists the sr servers on this machine's tailnet.
func Discover(ctx context.Context, port int) ([]Service, error) {
	self, peers, err := Status(ctx)
	if err != nil {
		return nil, err
	}
	return Find(ctx, self, peers, port), nil
}

func run(args ...string) error {
	bin, err := Binary()
	if err != nil {
		return err
	}
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tailscale %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Serve publishes http://127.0.0.1:<port> inside the tailnet as
// https://<this machine>:<port>, with a certificate Tailscale manages. It is
// reachable only by members of the tailnet.
func Serve(port int) error {
	return run("serve", "--bg", fmt.Sprintf("--https=%d", port), fmt.Sprintf("http://127.0.0.1:%d", port))
}

// ServeOff stops publishing the port.
func ServeOff(port int) error {
	return run("serve", fmt.Sprintf("--https=%d", port), "off")
}
