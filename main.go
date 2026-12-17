package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultPort = "5069"

func envPublicURL() string {
	return strings.TrimRight(os.Getenv("PUBLIC_URL"), "/")
}

func envPort() string {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		return defaultPort
	}
	return port
}

func main() {
	srv := &http.Server{
		Handler:           newServer(newClient(nil), envPublicURL()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Resolution can chain several upstream requests; keep this in line
		// with the 120s upstream timeout rather than cutting slow lookups off.
		WriteTimeout:   2 * time.Minute,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}

	// addon.py listens on 0.0.0.0; tcp4 keeps that IPv4 wildcard binding
	// explicit instead of relying on platform dual-stack defaults.
	addr := "0.0.0.0:" + envPort()
	listener, err := net.Listen("tcp4", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("cinemana addon listening on %s", listener.Addr())
	if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
