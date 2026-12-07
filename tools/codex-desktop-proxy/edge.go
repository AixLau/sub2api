package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

const (
	maxTunnelBytes = 8 << 20
)

type desktopEdge struct {
	secret, authURL string
	authClient      *http.Client
	global          chan struct{}
	limiter         *rate.Limiter
	mu              sync.Mutex
	perUser         map[string]int
	perDevice       map[[32]byte]int
	connect         func(context.Context, string) (net.Conn, error)
}

func (e *desktopEdge) acquire(user string, device [32]byte) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.perUser[user] >= 12 || e.perDevice[device] >= 8 {
		return false
	}
	e.perUser[user]++
	e.perDevice[device]++
	return true
}

func (e *desktopEdge) release(user string, device [32]byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.perUser[user]--
	if e.perUser[user] == 0 {
		delete(e.perUser, user)
	}
	e.perDevice[device]--
	if e.perDevice[device] == 0 {
		delete(e.perDevice, device)
	}
}

func (e *desktopEdge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target := r.RequestURI
	if r.Method != http.MethodConnect || !allowedTarget(target) {
		http.Error(w, "Destination denied", http.StatusForbidden)
		return
	}
	user, token, ok := edgeCredential(r.Header.Get("Proxy-Authorization"))
	if !ok {
		w.Header().Set("Proxy-Authenticate", `Basic realm="Codex desktop"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	if !e.limiter.Allow() {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	select {
	case e.global <- struct{}{}:
		defer func() { <-e.global }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	verdict := e.authorize(r.Context(), user, token)
	if verdict != http.StatusNoContent {
		if verdict == http.StatusProxyAuthRequired {
			w.Header().Set("Proxy-Authenticate", `Basic realm="Codex desktop"`)
		}
		w.WriteHeader(verdict)
		return
	}
	device := sha256.Sum256([]byte(token))
	if !e.acquire(user, device) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	defer e.release(user, device)
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	upstream, err := e.connect(ctx, target)
	if err != nil {
		log.Printf("target=%s result=upstream_error error=%v", target, err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		log.Print(err)
		return
	}
	defer client.Close()
	deadline := time.Now().Add(10 * time.Minute)
	if err := client.SetDeadline(deadline); err != nil {
		return
	}
	if err := upstream.SetDeadline(deadline); err != nil {
		return
	}
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	host, _, _ := net.SplitHostPort(target)
	reader, err := verifyClientSNI(client, buffered.Reader, host)
	if err != nil {
		log.Printf("account=%s target=%s result=tls_name_rejected", user, target)
		return
	}
	transferred := relayLimited(client, reader, upstream)
	log.Printf("account=%s target=%s result=200 bytes=%d", user, target, transferred)
}

func edgeCredential(header string) (string, string, bool) {
	method, encoded, exists := strings.Cut(header, " ")
	if !exists || !strings.EqualFold(method, "Basic") || len(encoded) > 100 {
		return "", "", false
	}
	value, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", false
	}
	user, token, ok := strings.Cut(string(value), ":")
	if !ok || !validDeviceCredential(user, token) {
		return "", "", false
	}
	return user, token, true
}

func (e *desktopEdge) authorize(ctx context.Context, user, token string) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.authURL, nil)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	req.SetBasicAuth(user, token)
	req.Header.Set("X-Desktop-Proxy-Secret", e.secret)
	response, err := e.authClient.Do(req)
	if err != nil {
		log.Printf("authorize: %v", err)
		return http.StatusServiceUnavailable
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 2048))
	switch response.StatusCode {
	case http.StatusNoContent, http.StatusTooManyRequests:
		return response.StatusCode
	case http.StatusUnauthorized:
		return http.StatusProxyAuthRequired
	default:
		return http.StatusServiceUnavailable
	}
}

var excludedDestinationRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2002::/16"),
}

func publicDestination(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, reserved := range excludedDestinationRanges {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

func dialOfficialTarget(ctx context.Context, target string) (net.Conn, error) {
	host, _, _ := net.SplitHostPort(target)
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var lastError error
	for _, address := range addresses {
		if !publicDestination(address) {
			continue
		}
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address.String(), "443"))
		if err == nil {
			return conn, nil
		}
		lastError = err
	}
	return nil, fmt.Errorf("no reachable public destination for %s: %v", host, lastError)
}

// Inspect the clear ClientHello and replay it unchanged. No TLS termination or decryption.
func verifyClientSNI(conn net.Conn, buffered *bufio.Reader, host string) (io.Reader, error) {
	if err := conn.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return nil, err
	}
	var prefix bytes.Buffer
	seen := errors.New("client hello captured")
	inspection := inspectionConn{Conn: conn, reader: io.TeeReader(io.LimitReader(buffered, 64<<10), &prefix)}
	decoder := tls.Server(inspection, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if !strings.EqualFold(hello.ServerName, host) {
			return nil, errors.New("TLS server name does not match CONNECT authority")
		}
		return nil, seen
	}})
	if err := decoder.Handshake(); !errors.Is(err, seen) {
		return nil, fmt.Errorf("invalid TLS ClientHello: %w", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Minute)); err != nil {
		return nil, err
	}
	return io.MultiReader(bytes.NewReader(prefix.Bytes()), buffered), nil
}

type inspectionConn struct {
	net.Conn
	reader io.Reader
}

func (c inspectionConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (inspectionConn) Write(p []byte) (int, error)  { return len(p), nil }

// Both streams charge the same bounded byte budget.
type tunnelWriter struct {
	remaining *atomic.Int64
	conn      net.Conn
}

func (w tunnelWriter) Write(p []byte) (int, error) {
	for {
		remaining := w.remaining.Load()
		if remaining <= 0 {
			return 0, io.ErrShortWrite
		}
		count := min(remaining, int64(len(p)))
		if w.remaining.CompareAndSwap(remaining, remaining-count) {
			return w.conn.Write(p[:count])
		}
	}
}

func relayLimited(client net.Conn, buffered io.Reader, upstream net.Conn) int64 {
	var remaining atomic.Int64
	remaining.Store(maxTunnelBytes)
	finished := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(tunnelWriter{&remaining, upstream}, buffered); finished <- struct{}{} }()
	go func() { _, _ = io.Copy(tunnelWriter{&remaining, client}, upstream); finished <- struct{}{} }()
	<-finished
	_ = client.Close()
	_ = upstream.Close()
	<-finished
	return maxTunnelBytes - remaining.Load()
}
