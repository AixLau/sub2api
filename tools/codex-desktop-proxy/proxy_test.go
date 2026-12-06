package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDesktopProxyRejectsAllOtherTraffic(t *testing.T) {
	proxy := localProxy(tunnelDialer{})
	for _, tc := range []struct{ method, target string }{
		{"GET", "https://ab.chatgpt.com/v1/initialize"},
		{"CONNECT", "ab.chatgpt.com:8443"},
		{"CONNECT", "ab.chatgpt.com.example.org:443"},
		{"CONNECT", "api.github.com:443"},
		{"CONNECT", "github.com.example.org:443"},
		{"CONNECT", "github.com:8443"},
		{"CONNECT", "aixlau.me:443"},
		{"CONNECT", "127.0.0.1:443"},
		{"CONNECT", "[::1]:443"},
	} {
		r := httptest.NewRequest(tc.method, tc.target, nil)
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s returned %d", tc.method, tc.target, w.Code)
		}
	}
	for _, host := range desktopHosts {
		if !allowedTarget(host+":443") || !strings.Contains(pacScript(), `"`+host+`"`) {
			t.Errorf("handler and PAC must route %s", host)
		}
	}
	if strings.Contains(pacScript(), `"aixlau.me"`) || !strings.Contains(pacScript(), `return "DIRECT"`) {
		t.Fatal("model gateway must direct-connect")
	}
}

func TestSquidAndDesktopShareAllowedHosts(t *testing.T) {
	config, err := os.ReadFile("squid.conf")
	if err != nil {
		t.Fatal(err)
	}
	var squidHosts []string
	for line := range strings.SplitSeq(string(config), "\n") {
		if domains, ok := strings.CutPrefix(line, "acl codex_desktop_domains dstdomain -n "); ok {
			squidHosts = append(squidHosts, strings.Fields(domains)...)
		}
	}
	want := slices.Clone(desktopHosts)
	slices.Sort(want)
	slices.Sort(squidHosts)
	if !slices.Equal(squidHosts, want) {
		t.Fatalf("Squid targets %v differ from desktop targets %v", squidHosts, want)
	}
}

func TestTunnelDialsTLSProxyWithSeparateAuthentication(t *testing.T) {
	const target = "github.com:443"
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.RequestURI != target || r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\nready")
		_ = buffered.Flush()
		packet := make([]byte, len("hello"))
		if _, err := io.ReadFull(buffered, packet); err != nil || string(packet) != "hello" {
			t.Errorf("expected relayed bytes, got %q, %v", packet, err)
		}
		_, _ = fmt.Fprint(conn, "ok")
	}))
	defer proxy.Close()
	dialer := newTunnelDialer("user", "pass")
	dialer.address = proxy.Listener.Addr().String()
	dialer.tlsConfig = proxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	dialer.tlsConfig.ServerName = "example.com"
	forwarder := httptest.NewServer(localProxy(dialer))
	defer forwarder.Close()
	conn, err := net.DialTimeout("tcp", forwarder.Listener.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\nhello", target, target); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT returned %d", response.StatusCode)
	}
	received, err := io.ReadAll(reader)
	if err != nil || string(received) != "readyok" {
		t.Fatalf("got %q, %v", received, err)
	}
	dialer.auth = ""
	if _, _, err := dialer.open(t.Context(), target); err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("expected denial, got %v", err)
	}
}
