package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"golang.org/x/time/rate"
)

const (
	edgeAddr       = "127.0.0.1:3132"
	backendAuthURL = "http://127.0.0.1:8080/api/v1/desktop-proxy/authorize"
)

func main() {
	secret := os.Getenv("DESKTOP_PROXY_EDGE_SECRET")
	if len(secret) < 32 {
		log.Fatal("DESKTOP_PROXY_EDGE_SECRET must contain at least 32 bytes")
	}
	edge := &desktopEdge{
		secret: secret, authURL: backendAuthURL, authClient: &http.Client{
			Timeout: 4 * time.Second, Transport: &http.Transport{},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		global:    make(chan struct{}, 128),
		limiter:   rate.NewLimiter(32, 64),
		perUser:   make(map[string]int),
		perDevice: make(map[[32]byte]int),
		connect:   dialOfficialTarget,
	}
	server := &http.Server{Addr: edgeAddr, Handler: edge, ReadHeaderTimeout: 4 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096}
	log.Fatal(server.ListenAndServe())
}
