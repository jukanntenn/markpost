package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	pingTimeout  = 10 * time.Second
	pingAttempts = 3
	// Healthchecks keeps roughly this many bytes of a ping body; the tail is
	// where a failure's reason sits.
	pingBodyMax = 10_000
)

// errRejected marks a 4xx or malformed ping target: retrying cannot fix it.
var errRejected = errors.New("healthchecks rejected the ping")

// healthchecks pings one Healthchecks check and is fail-open: an undeliverable
// ping is logged and never returned, so an unreachable monitoring host cannot
// fail the job it observes. A check that goes late is itself the alert
// Healthchecks raises.
type healthchecks struct {
	// url is the bare ping endpoint; empty leaves every ping a no-op.
	url    string
	client *http.Client
}

func newHealthchecks(pingURL string, client *http.Client) *healthchecks {
	return &healthchecks{url: strings.TrimSuffix(pingURL, "/"), client: client}
}

// start opens a run: Healthchecks then expects a closing ping within the
// check's grace time, which bounds how long the job may hang.
func (h *healthchecks) start(ctx context.Context) {
	h.ping(ctx, "/start", nil)
}

func (h *healthchecks) success(ctx context.Context, body string) {
	h.ping(ctx, "", &body)
}

func (h *healthchecks) fail(ctx context.Context, body string) {
	h.ping(ctx, "/fail", &body)
}

func (h *healthchecks) ping(ctx context.Context, suffix string, body *string) {
	if h == nil || h.url == "" {
		return
	}
	target := h.url + suffix
	method, data := http.MethodGet, []byte(nil)
	if body != nil {
		method, data = http.MethodPost, []byte(*body)
		if len(data) > pingBodyMax {
			data = data[len(data)-pingBodyMax:]
		}
	}

	for attempt := 1; ; attempt++ {
		err := h.send(ctx, method, target, data)
		if err == nil {
			return
		}
		// A rejection and the last attempt are final; the ones between are
		// retried with a growing delay.
		final := errors.Is(err, errRejected) || attempt == pingAttempts
		log := slog.Warn
		if final {
			log = slog.Error
		}
		log("healthchecks ping failed", "target", target, "attempt", attempt, "error", err)
		if final || !sleep(ctx, time.Duration(attempt)*time.Second) {
			return
		}
	}
}

func (h *healthchecks) send(ctx context.Context, method, target string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: %w", errRejected, err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return fmt.Errorf("%w: HTTP %d", errRejected, resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
