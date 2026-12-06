package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	listenAddress = "127.0.0.1:47321"
	upstreamHost  = "proxy.aixlau.me"
	upstreamAddr  = upstreamHost + ":3131"
	pacURL        = "http://" + listenAddress + "/codex.pac"
	healthURL     = "http://" + listenAddress + "/codex-proxy-health"
)

// Keep this list aligned with the destination ACL on 222.
var desktopHosts = []string{
	"ab.chatgpt.com",
	"auth.openai.com",
	"chat.openai.com",
	"chatgpt.com",
	"desktop.chat.openai.com",
	"github.com",
	"persistent.oaistatic.com",
}

func allowedTarget(authority string) bool {
	host, port, err := net.SplitHostPort(authority)
	if err != nil || port != "443" {
		return false
	}
	for _, allowed := range desktopHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}
	return false
}

func pacScript() string {
	hosts, _ := json.Marshal(desktopHosts)
	return fmt.Sprintf(`function FindProxyForURL(url, host) {
    var hosts = %s;
    if (url.indexOf("https://") !== 0 && url.indexOf("wss://") !== 0) return "DIRECT";
    host = host.toLowerCase();
    for (var i = 0; i < hosts.length; i++) {
        if (hosts[i] === host) return "PROXY %s";
    }
    return "DIRECT";
}
`, hosts, listenAddress)
}

type tunnelDialer struct {
	address   string
	tlsConfig *tls.Config
	auth      string
}

func newTunnelDialer(username, password string) tunnelDialer {
	return tunnelDialer{
		address:   upstreamAddr,
		tlsConfig: &tls.Config{ServerName: upstreamHost, MinVersion: tls.VersionTLS12},
		auth:      "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password)),
	}
}

func (d tunnelDialer) open(ctx context.Context, target string) (net.Conn, *bufio.Reader, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var network net.Dialer
	raw, err := network.DialContext(ctx, "tcp", d.address)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to 222: %w", err)
	}
	conn := tls.Client(raw, d.tlsConfig)
	succeeded := false
	defer func() {
		if !succeeded {
			_ = raw.Close()
		}
	}()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, nil, err
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, nil, fmt.Errorf("verify 222 TLS: %w", err)
	}
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Host: target},
		Host:   target,
		Header: http.Header{"Proxy-Authorization": {d.auth}},
	}
	if err := request.Write(conn); err != nil {
		return nil, nil, fmt.Errorf("write CONNECT: %w", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, nil, fmt.Errorf("read CONNECT response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("222 refused CONNECT with HTTP %d", response.StatusCode)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, nil, err
	}
	succeeded = true
	return conn, reader, nil
}

func localProxy(dialer tunnelDialer) http.Handler {
	slots := make(chan struct{}, 32)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Host == listenAddress {
			switch r.URL.Path {
			case "/codex.pac":
				w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
				_, _ = io.WriteString(w, pacScript())
				return
			case "/codex-proxy-health":
				w.Header().Set("Cache-Control", "no-store")
				_, _ = io.WriteString(w, "aixlau-codex-proxy\n")
				return
			}
		}
		if r.Method != http.MethodConnect || !allowedTarget(r.RequestURI) {
			http.Error(w, "Destination denied", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Too many tunnels", http.StatusServiceUnavailable)
			return
		}
		upstream, reader, err := dialer.open(r.Context(), r.RequestURI)
		if err != nil {
			log.Printf("CONNECT %s: %v", r.RequestURI, err)
			http.Error(w, "222 tunnel unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, downstream, err := http.NewResponseController(w).Hijack()
		if err != nil {
			log.Printf("CONNECT %s: hijack: %v", r.RequestURI, err)
			return
		}
		defer client.Close()
		if _, err := downstream.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if err := downstream.Flush(); err != nil {
			return
		}
		log.Printf("CONNECT %s: 200", r.RequestURI)
		finished := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(upstream, downstream.Reader); finished <- struct{}{} }()
		go func() { _, _ = io.Copy(client, reader); finished <- struct{}{} }()
		<-finished
		_ = client.Close()
		_ = upstream.Close()
		<-finished
	})
}

func serveProxy(dialer tunnelDialer, onListening func()) error {
	listener, err := net.Listen("tcp4", listenAddress)
	if err != nil {
		return fmt.Errorf("open %s: %w", listenAddress, err)
	}
	server := &http.Server{
		Handler:           localProxy(dialer),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       15 * time.Second,
		MaxHeaderBytes:    12 << 10,
	}
	log.Printf("Listening on %s", listenAddress)
	if onListening != nil {
		go onListening()
	}
	return server.Serve(listener)
}

func localHealth() error {
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{}}
	response, err := client.Get(healthURL)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 64))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK || string(body) != "aixlau-codex-proxy\n" {
		return errors.New("unexpected response from local forwarding port")
	}
	return nil
}
