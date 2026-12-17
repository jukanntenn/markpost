package jobs

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"markpost/internal/config"
)

func TestNewRejectsUnschedulableJobs(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{
			name: "a retention schedule that is not a cron expression",
			cfg:  config.Config{Retention: config.RetentionConfig{Schedule: "every day"}},
			want: "retention schedule",
		},
		{
			name: "a heartbeat interval of zero",
			cfg: config.Config{Heartbeat: config.HeartbeatConfig{
				URL:     readyURL,
				KumaURL: kumaURL,
			}},
			want: "heartbeat interval",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

// With no schedule and no push target there is nothing to run: an empty
// configuration must not start a scheduler that wakes up.
func TestDisabledJobsScheduleNothing(t *testing.T) {
	s, err := New(config.Config{}, nil)
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	if got := len(s.sched.Jobs()); got != 0 {
		t.Fatalf("scheduled %d jobs, want 0", got)
	}

	s.Start()
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop = %v", err)
	}
}

func TestOffDisablesTheSweep(t *testing.T) {
	for _, schedule := range []string{"", "off", "OFF"} {
		s, err := New(config.Config{Retention: config.RetentionConfig{Schedule: schedule}}, nil)
		if err != nil {
			t.Fatalf("New(%q) = %v", schedule, err)
		}
		if got := len(s.sched.Jobs()); got != 0 {
			t.Errorf("schedule %q scheduled %d jobs, want 0", schedule, got)
		}
	}
}

func TestHeartbeatFiresImmediatelyThenEveryInterval(t *testing.T) {
	// synctest moves the interval off the wall clock.
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{respond: func(req *http.Request) *http.Response {
			return caddyOnly(req, func(*http.Request) *http.Response { return response(http.StatusOK, `{"status":"ready"}`) })
		}}
		s, err := New(config.Config{
			Heartbeat: config.HeartbeatConfig{URL: readyURL, Interval: time.Minute, KumaURL: kumaURL},
		}, nil, WithHTTPClient(rec.client()))
		if err != nil {
			t.Fatalf("New = %v", err)
		}
		s.Start()
		defer func() {
			if err := s.Stop(context.Background()); err != nil {
				t.Errorf("Stop = %v", err)
			}
		}()
		synctest.Wait()

		// The first run lands at once and, probe ready, pushes immediately.
		if got := len(rec.callsTo("kuma.example.com")); got != 1 {
			t.Fatalf("pushes after start = %d, want 1", got)
		}

		time.Sleep(90 * time.Second)
		synctest.Wait()
		if got := len(rec.callsTo("kuma.example.com")); got != 2 {
			t.Fatalf("pushes after 90s = %d, want 2 (t=0 and t=60s)", got)
		}
	})
}

func TestRetentionFiresOnItsCronSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// synctest's clock starts at midnight UTC on 2000-01-01. The job
		// goroutine appends while the test reads, so the slice is guarded.
		var mu sync.Mutex
		var runs []time.Time
		snapshot := func() []time.Time {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(runs)
		}
		cfg := config.Config{}
		cfg.Retention.Schedule = "15 4 * * *"
		s, err := New(cfg, nil)
		if err != nil {
			t.Fatalf("New = %v", err)
		}
		s.sweepFn = func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			runs = append(runs, time.Now())
			return nil
		}
		s.Start()
		defer func() {
			if err := s.Stop(context.Background()); err != nil {
				t.Errorf("Stop = %v", err)
			}
		}()
		synctest.Wait()

		if got := snapshot(); len(got) != 0 {
			t.Fatalf("sweep ran %d times before its schedule", len(got))
		}
		// Past the second 04:15: the clock starts at midnight on day one.
		time.Sleep(29 * time.Hour)
		synctest.Wait()

		want := []time.Time{
			time.Date(2000, 1, 1, 4, 15, 0, 0, time.UTC),
			time.Date(2000, 1, 2, 4, 15, 0, 0, time.UTC),
		}
		got := snapshot()
		for i := range got {
			got[i] = got[i].UTC()
		}
		if !slices.Equal(got, want) {
			t.Fatalf("sweep ran at %v, want %v", got, want)
		}
	})
}
