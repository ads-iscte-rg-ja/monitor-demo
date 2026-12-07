package config

import "testing"

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{AgentSocket: DefaultAgentSocket, Addr: DefaultAddr, App: DefaultApp, Environment: DefaultEnvironment,
		QueueLimit: DefaultQueueLimit, DashboardURL: DefaultDashboardURL}
	if c != want {
		t.Fatalf("got %+v, want %+v", c, want)
	}
}

func TestEnvironmentOverridesTheDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{
		"MONITOR_AGENT_SOCKET": "/run/agent.sock", "DEMO_ADDR": "127.0.0.1:9000", "DEMO_APP": " shop ",
		"DEMO_ENVIRONMENT": "stage", "DEMO_QUEUE_LIMIT": "50", "CENTRAL_DASHBOARD_URL": "http://central:3333",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.AgentSocket != "/run/agent.sock" || c.Addr != "127.0.0.1:9000" || c.App != "shop" || c.Environment != "stage" ||
		c.QueueLimit != 50 || c.DashboardURL != "http://central:3333" {
		t.Fatalf("unexpected %+v", c)
	}
}

func TestInvalidValuesAreRefused(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"address without port": {"DEMO_ADDR": "localhost"},
		"queue limit zero":     {"DEMO_QUEUE_LIMIT": "0"},
		"queue limit text":     {"DEMO_QUEUE_LIMIT": "many"},
		"queue limit too big":  {"DEMO_QUEUE_LIMIT": "1000001"},
	} {
		if _, err := Load(env(values)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
