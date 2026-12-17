package jobs

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"markpost/internal/config"
)

const (
	readyURL = "http://caddy/api/v1/ready"
	kumaURL  = "https://kuma.example.com/api/push/token"
)

func notReady(*http.Request) *http.Response {
	return response(http.StatusServiceUnavailable, "")
}

func ready(*http.Request) *http.Response {
	return response(http.StatusOK, `{"status":"ready"}`)
}

func newHeartbeat(rec *recorder, sinceStart time.Duration) *Scheduler {
	return &Scheduler{
		cfg:       config.Config{Heartbeat: config.HeartbeatConfig{URL: readyURL, KumaURL: kumaURL, Interval: time.Minute}},
		client:    rec.client(),
		startedAt: time.Now().Add(-sinceStart),
	}
}

func TestHeartbeatPushesTheProbeVerdict(t *testing.T) {
	up := []string{"GET kuma.example.com/api/push/token?msg=ready&status=up []"}
	down := []string{"GET kuma.example.com/api/push/token?msg=local+readiness+probe+failed&status=down []"}

	cases := []struct {
		name       string
		ready      func(*http.Request) *http.Response
		sinceStart time.Duration
		wantKuma   []string
	}{
		{
			name:       "ready is pushed as up",
			sinceStart: 2 * time.Minute,
			wantKuma:   up,
		},
		{
			name:       "an error status is pushed as down",
			ready:      notReady,
			sinceStart: 2 * time.Minute,
			wantKuma:   down,
		},
		{
			// A gateway can answer 200 with an error page; the body decides.
			name:       "a body that is not ready is pushed as down",
			ready:      func(*http.Request) *http.Response { return response(http.StatusOK, `{"status":"error"}`) },
			sinceStart: 2 * time.Minute,
			wantKuma:   down,
		},
		{
			name:       "not ready within the first interval is probed but not pushed",
			ready:      notReady,
			sinceStart: 0,
			wantKuma:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probe := tc.ready
			if probe == nil {
				probe = ready
			}
			rec := &recorder{respond: func(req *http.Request) *http.Response { return caddyOnly(req, probe) }}

			if err := newHeartbeat(rec, tc.sinceStart).heartbeat(context.Background()); err != nil {
				t.Fatalf("heartbeat = %v, want nil", err)
			}

			if got := rec.callsTo("caddy"); len(got) != 1 {
				t.Fatalf("probes = %q, want exactly one", got)
			}
			if got, want := rec.callsTo("kuma.example.com"), tc.wantKuma; len(got) != len(want) || (len(want) == 1 && got[0] != want[0]) {
				t.Fatalf("kuma pushes = %q, want %q", got, want)
			}
		})
	}
}

// A kuma that cannot be reached is kuma's own silence to detect: the
// heartbeat logs it and keeps its nil.
func TestHeartbeatSurvivesAnUnreachableKuma(t *testing.T) {
	cases := map[string]*recorder{
		"error status": {respond: func(*http.Request) *http.Response {
			return response(http.StatusBadGateway, "")
		}},
		"connection error": {err: errors.New("connection refused")},
	}

	for name, rec := range cases {
		t.Run(name, func(t *testing.T) {
			if err := newHeartbeat(rec, 2*time.Minute).heartbeat(context.Background()); err != nil {
				t.Fatalf("heartbeat = %v, want nil", err)
			}
		})
	}
}

// caddyOnly lets the readiness endpoint answer through respond and leaves
// kuma's push to the recorder's default 200.
func caddyOnly(req *http.Request, respond func(*http.Request) *http.Response) *http.Response {
	if req.URL.Host != "caddy" {
		return response(http.StatusOK, "")
	}
	return respond(req)
}
