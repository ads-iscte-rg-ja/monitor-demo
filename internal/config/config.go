// Package config reads the demo's settings from the environment.
package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Defaults: the repositories side by side, with monitor-remote run from its
// own folder (its AGENT_SOCKET default), and central on its Compose ports.
const (
	DefaultAgentSocket  = "../monitor-remote/monitor-agent.sock"
	DefaultAddr         = ":8090"
	DefaultApp          = "monitor-demo"
	DefaultEnvironment  = "demo"
	DefaultQueueLimit   = 200
	DefaultDashboardURL = "http://localhost:3333"
	maxQueueLimit       = 1_000_000
)

// Config is how the demo reaches the agent and serves its page.
type Config struct {
	// AgentSocket is monitor-remote's AGENT_SOCKET (MONITOR_AGENT_SOCKET).
	AgentSocket string
	// Addr is where the page and /health listen (DEMO_ADDR). Central probes
	// /health from its container, so the default listens on every interface.
	Addr string
	// App and Environment name the records in central (DEMO_APP, DEMO_ENVIRONMENT).
	App         string
	Environment string
	// QueueLimit is the SDK's memory queue while the remote is down
	// (DEMO_QUEUE_LIMIT). It is small so that a long outage shows the drops.
	QueueLimit int
	// DashboardURL is central's dashboard, linked from the page (CENTRAL_DASHBOARD_URL).
	DashboardURL string
}

// Load reads the configuration through getenv (os.Getenv).
func Load(getenv func(string) string) (Config, error) {
	c := Config{
		AgentSocket:  value(getenv, "MONITOR_AGENT_SOCKET", DefaultAgentSocket),
		Addr:         value(getenv, "DEMO_ADDR", DefaultAddr),
		App:          value(getenv, "DEMO_APP", DefaultApp),
		Environment:  value(getenv, "DEMO_ENVIRONMENT", DefaultEnvironment),
		QueueLimit:   DefaultQueueLimit,
		DashboardURL: value(getenv, "CENTRAL_DASHBOARD_URL", DefaultDashboardURL),
	}
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return c, fmt.Errorf("DEMO_ADDR must be host:port or :port: %w", err)
	}
	if raw := strings.TrimSpace(getenv("DEMO_QUEUE_LIMIT")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > maxQueueLimit {
			return c, fmt.Errorf("DEMO_QUEUE_LIMIT must be an integer from 1 to %d", maxQueueLimit)
		}
		c.QueueLimit = limit
	}
	return c, nil
}

func value(getenv func(string) string, name, fallback string) string {
	if v := strings.TrimSpace(getenv(name)); v != "" {
		return v
	}
	return fallback
}
