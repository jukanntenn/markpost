package jobs

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestHealthchecksPingShapes(t *testing.T) {
	rec := &recorder{}
	h := newHealthchecks("https://hc.example.com/ping/key/retention/", rec.client())
	ctx := context.Background()

	h.start(ctx)
	h.success(ctx, "posts deleted=3")
	h.fail(ctx, "boom")

	want := []string{
		"GET hc.example.com/ping/key/retention/start? []",
		"POST hc.example.com/ping/key/retention? [posts deleted=3]",
		"POST hc.example.com/ping/key/retention/fail? [boom]",
	}
	if got := rec.calls(); !slices.Equal(got, want) {
		t.Fatalf("pings = %q, want %q", got, want)
	}
}

func TestHealthchecksSendsOnlyTheTailOfALongBody(t *testing.T) {
	rec := &recorder{}
	h := newHealthchecks("https://hc.example.com/ping/key", rec.client())

	h.success(context.Background(), strings.Repeat("x", pingBodyMax)+"reason")

	want := "POST hc.example.com/ping/key? [" + strings.Repeat("x", pingBodyMax-len("reason")) + "reason]"
	if got := rec.calls(); len(got) != 1 || got[0] != want {
		t.Fatalf("pings = %q, want [%s]", got, want)
	}
}

func TestHealthchecksUnconfiguredIsANoOp(t *testing.T) {
	rec := &recorder{}
	ctx := context.Background()

	for _, h := range []*healthchecks{nil, newHealthchecks("", rec.client())} {
		h.start(ctx)
		h.success(ctx, "done")
		h.fail(ctx, "failed")
	}

	if got := rec.calls(); len(got) != 0 {
		t.Fatalf("an unconfigured pinger sent %q", got)
	}
}

// A ping that cannot be delivered must never surface as the job's failure.
func TestHealthchecksFailOpen(t *testing.T) {
	cases := []struct {
		name      string
		respond   func(*http.Request) *http.Response
		err       error
		wantCalls int
	}{
		{
			name:      "a server error is retried to the last attempt",
			respond:   func(*http.Request) *http.Response { return response(http.StatusServiceUnavailable, "") },
			wantCalls: 3,
		},
		{
			name:      "an unreachable host is retried to the last attempt",
			err:       errors.New("connection refused"),
			wantCalls: 3,
		},
		{
			name:      "a rejection is not retried",
			respond:   func(*http.Request) *http.Response { return response(http.StatusNotFound, "") },
			wantCalls: 1,
		},
		{
			name:      "a cancelled context ends the retries",
			respond:   func(*http.Request) *http.Response { return response(http.StatusServiceUnavailable, "") },
			wantCalls: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// synctest keeps the retry backoff off the wall clock.
			synctest.Test(t, func(t *testing.T) {
				rec := &recorder{respond: tc.respond, err: tc.err}
				ctx, cancel := context.WithCancel(context.Background())
				if tc.name == "a cancelled context ends the retries" {
					cancel()
				}

				newHealthchecks("https://hc.example.com/ping/key", rec.client()).fail(ctx, "failed")

				cancel()
				if got := len(rec.calls()); got != tc.wantCalls {
					t.Fatalf("pings = %d, want %d: %q", got, tc.wantCalls, rec.calls())
				}
			})
		})
	}
}
