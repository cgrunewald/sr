package tailnet

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

const status = `{"BackendState":"Running","Self":{"HostName":"studio","DNSName":"studio.tail1234.ts.net.","OS":"macOS","Online":false},
"Peer":{"k1":{"HostName":"pi","DNSName":"pi.tail1234.ts.net.","OS":"linux","Online":true},
"k2":{"HostName":"phone","DNSName":"phone.tail1234.ts.net.","OS":"iOS","Online":false},
"k3":{"HostName":"shared","DNSName":"","OS":"linux","Online":true}}}`

func TestParseStatus(t *testing.T) {
	self, peers, err := ParseStatus([]byte(status))
	if err != nil {
		t.Fatal(err)
	}
	if self.DNSName != "studio.tail1234.ts.net" || !self.Online {
		t.Fatalf("self %+v", self)
	}
	if len(peers) != 2 || peers[0].Name != "phone" || peers[1].DNSName != "pi.tail1234.ts.net" || !peers[1].Online {
		t.Fatalf("peers %+v", peers)
	}
	if _, _, err := ParseStatus([]byte(`{"BackendState":"Stopped"}`)); err == nil {
		t.Fatal("a stopped client must be an error")
	}
}

// Find must report only nodes that answer as sr, and skip offline ones
// without waiting for them.
func TestFind(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc(IdentityPath, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"service":"sr","name":"x"}`) })
	sr := httptest.NewServer(mux)
	defer sr.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"service":"other"}`) }))
	defer other.Close()
	_, srPort, _ := net.SplitHostPort(sr.Listener.Addr().String())
	port, _ := strconv.Atoi(srPort)

	// Both test servers are on 127.0.0.1; only the sr one listens on port.
	self := Node{Name: "me", DNSName: "127.0.0.1", OS: "macOS", Online: true}
	peers := []Node{
		{Name: "off", DNSName: "127.0.0.1", Online: false},
		{Name: "nothing", DNSName: "localhost.invalid", Online: true},
	}
	got := Find(context.Background(), self, peers, port)
	if len(got) != 1 || !got[0].Self || got[0].URL != "http://127.0.0.1:"+srPort || got[0].Name != "me" {
		t.Fatalf("found %+v", got)
	}
	_, otherPort, _ := net.SplitHostPort(other.Listener.Addr().String())
	p2, _ := strconv.Atoi(otherPort)
	if got := Find(context.Background(), self, nil, p2); len(got) != 0 {
		t.Fatalf("a non-sr service was reported: %+v", got)
	}
}
