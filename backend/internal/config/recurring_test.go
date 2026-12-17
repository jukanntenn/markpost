package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The recurring jobs default to what the retired host cron ran — a daily
// sweep, a heartbeat every minute — with no monitoring target: nothing is
// pushed anywhere until one is configured.
func TestLoad_RecurringJobDefaults(t *testing.T) {
	ResetForTest()
	path := writeTestConfig(t)
	defer func() { _ = os.Remove(path) }()

	if err := Load(path); err != nil {
		t.Fatalf("Load error: %v", err)
	}

	cfg := Get()
	if cfg.Retention.Schedule != "15 4 * * *" {
		t.Errorf("retention.schedule = %q, want a daily sweep", cfg.Retention.Schedule)
	}
	if cfg.Retention.BatchSize != 1000 {
		t.Errorf("retention.batch_size = %d, want 1000", cfg.Retention.BatchSize)
	}
	if cfg.Heartbeat.URL != "http://127.0.0.1:2053/api/v1/ready" {
		t.Errorf("heartbeat.url = %q, want the container's Caddy", cfg.Heartbeat.URL)
	}
	if cfg.Heartbeat.Interval != time.Minute {
		t.Errorf("heartbeat.interval = %s, want 1m", cfg.Heartbeat.Interval)
	}
	if cfg.Retention.HealthchecksURL != "" || cfg.Heartbeat.KumaURL != "" {
		t.Errorf("monitor targets = %q / %q, want none by default", cfg.Retention.HealthchecksURL, cfg.Heartbeat.KumaURL)
	}
}

func TestLoad_MonitorTargetsComeFromEnv(t *testing.T) {
	ResetForTest()
	path := writeTestConfig(t)
	defer func() { _ = os.Remove(path) }()
	t.Setenv("MARKPOST_RETENTION__HEALTHCHECKS_URL", "https://hc.example.com/ping/key/retention")
	t.Setenv("MARKPOST_HEARTBEAT__KUMA_URL", "https://kuma.example.com/api/push/token")
	t.Setenv("MARKPOST_RETENTION__SCHEDULE", "off")

	if err := Load(path); err != nil {
		t.Fatalf("Load error: %v", err)
	}

	cfg := Get()
	if cfg.Retention.HealthchecksURL != "https://hc.example.com/ping/key/retention" {
		t.Errorf("retention.healthchecks_url = %q", cfg.Retention.HealthchecksURL)
	}
	if cfg.Heartbeat.KumaURL != "https://kuma.example.com/api/push/token" {
		t.Errorf("heartbeat.kuma_url = %q", cfg.Heartbeat.KumaURL)
	}
	if cfg.Retention.Schedule != "off" {
		t.Errorf("retention.schedule = %q, want the env override", cfg.Retention.Schedule)
	}
}

func TestLoad_RejectsMalformedMonitorTarget(t *testing.T) {
	ResetForTest()
	path := writeTestConfig(t)
	defer func() { _ = os.Remove(path) }()
	t.Setenv("MARKPOST_HEARTBEAT__KUMA_URL", "kuma.example.com/api/push/token")

	err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "failed to validate config") {
		t.Fatalf("Load = %v, want a validation error for a push URL without a scheme", err)
	}
}
