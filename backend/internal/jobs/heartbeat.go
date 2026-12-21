package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	probeTimeout = 5 * time.Second
	pushTimeout  = 10 * time.Second
)

// heartbeat probes the readiness endpoint and pushes the verdict to the kuma
// push monitor. It never fails: the probe's answer is the verdict, and a push
// that cannot be delivered is logged — kuma's own silence detection covers a
// beat that never arrives.
func (s *Scheduler) heartbeat(ctx context.Context) error {
	ready := s.probeReady(ctx)
	if !ready && time.Since(s.startedAt) < s.cfg.Heartbeat.Interval {
		// Caddy starts beside this process: its first instants are not an
		// outage and must not be pushed as one.
		slog.Info("heartbeat: not ready during startup, withholding the down push")
		return nil
	}

	status, msg := "up", "ready"
	if !ready {
		status, msg = "down", "local readiness probe failed"
	}
	if err := s.pushKuma(ctx, status, msg); err != nil {
		slog.Warn("heartbeat push failed", "status", status, "error", err)
	}
	return nil
}

// probeReady insists the body says "ready": a gateway can answer 200 with an
// error page, and a false "up" here would mask an outage.
func (s *Scheduler) probeReady(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	resp, err := s.get(ctx, s.cfg.Heartbeat.URL)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		Status string `json:"status"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return false
	}
	return body.Status == "ready"
}

// pushKuma appends the verdict with "?": the push URL is the bare endpoint,
// and a second "status" from a copy-pasted query suffix would make kuma read
// the status as "not up" and mark the monitor down on every push.
func (s *Scheduler) pushKuma(ctx context.Context, status, msg string) error {
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()

	query := url.Values{"status": {status}, "msg": {msg}}.Encode()
	resp, err := s.get(ctx, s.cfg.Heartbeat.KumaURL+"?"+query)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *Scheduler) get(ctx context.Context, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return s.client.Do(req)
}
