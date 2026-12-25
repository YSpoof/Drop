package main

import (
	"strings"

	"drop/internal/signaling"
)

const defaultPort = "4321"

// config is the server configuration, read from environment variables.
type config struct {
	port       string                  // PORT
	signaling  signaling.ServerOptions // DROP_CLIENT_IP_HEADER, DROP_ALLOWED_ORIGINS
	iceServers []signaling.ICEServer   // DROP_STUN_URLS; empty means the hub's default
}

func readConfig(getenv func(string) string) config {
	cfg := config{
		port: getenv("PORT"),
		signaling: signaling.ServerOptions{
			ClientIPHeader: getenv("DROP_CLIENT_IP_HEADER"),
			AllowedOrigins: splitList(getenv("DROP_ALLOWED_ORIGINS")),
		},
	}
	if cfg.port == "" {
		cfg.port = defaultPort
	}
	if urls := splitList(getenv("DROP_STUN_URLS")); len(urls) > 0 {
		cfg.iceServers = []signaling.ICEServer{{URLs: urls}}
	}
	return cfg
}

// splitList returns the trimmed, non-empty entries of a comma-separated list.
func splitList(s string) []string {
	var entries []string
	for entry := range strings.SplitSeq(s, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}
