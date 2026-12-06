package main

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestEdgeRejectsNonPublicAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "169.254.169.254", "::1", "::ffff:10.0.0.1", "10.255.0.1", "100.64.50.1", "fc00::1", "64:ff9b::7f00:1"} {
		if publicDestination(netip.MustParseAddr(address)) {
			t.Errorf("allowed %s", address)
		}
	}
	if !publicDestination(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("blocked public address")
	}
}

func TestEdgeAuthorizationDoesNotForwardUntrustedRequests(t *testing.T) {
	e := &desktopEdge{}
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		method, target, credentials string
		want                        int
	}{
		{"GET", "http://ab.chatgpt.com/", "", http.StatusForbidden},
		{"CONNECT", "aixlau.me:443", "7:" + token, http.StatusForbidden},
		{"CONNECT", "ab.chatgpt.com:8443", "7:" + token, http.StatusForbidden},
		{"CONNECT", "ab.chatgpt.com:443", "", http.StatusProxyAuthRequired},
		{"CONNECT", "ab.chatgpt.com:443", "07:" + token, http.StatusProxyAuthRequired},
		{"CONNECT", "github.com:443", "", http.StatusProxyAuthRequired},
		{"CONNECT", "github.com:22", "7:" + token, http.StatusForbidden},
		{"CONNECT", "api.github.com:443", "7:" + token, http.StatusForbidden},
	} {
		r := httptest.NewRequest(tc.method, tc.target, nil)
		if tc.credentials != "" {
			r.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(tc.credentials)))
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s returned %d", tc.method, tc.target, w.Code)
		}
	}
}

func TestEdgeRequiresMatchingTLSName(t *testing.T) {
	for _, hostname := range []string{"ab.chatgpt.com", "wrong.example.org"} {
		t.Run(hostname, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = client.SetDeadline(time.Now().Add(time.Second))
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = tls.Client(client, &tls.Config{ServerName: hostname}).Handshake()
			}()
			defer func() { _ = server.Close(); <-done }()
			replayed, err := verifyClientSNI(server, bufio.NewReader(server), "ab.chatgpt.com")
			if hostname != "ab.chatgpt.com" {
				if err == nil {
					t.Fatal("mismatched TLS name was not rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var recordType [1]byte
			if _, err := io.ReadFull(replayed, recordType[:]); err != nil || recordType[0] != 22 {
				t.Fatalf("ClientHello was not replayed: %x, %v", recordType, err)
			}
		})
	}
}
