// Package jobs runs the server's own recurring work — the availability
// heartbeat and the retention sweep — on one scheduler that starts with serve
// and stops with it. Each job owns its monitoring signal: the heartbeat pushes
// an uptime-kuma verdict, the sweep pings a Healthchecks check.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-co-op/gocron/v2"
	"gorm.io/gorm"

	"markpost/internal/config"
)

type Scheduler struct {
	sched         gocron.Scheduler
	cfg           config.Config
	db            *gorm.DB
	client        *http.Client
	retentionPing *healthchecks
	startedAt     time.Time
	// sweepFn is what the schedule invokes; tests substitute it to observe firing.
	sweepFn func(context.Context) error
}

type Option func(*Scheduler)

// WithHTTPClient replaces the client the jobs probe and ping with.
func WithHTTPClient(c *http.Client) Option {
	return func(s *Scheduler) { s.client = c }
}

// New builds the scheduler for the jobs the configuration enables: a
// retention sweep on retention.schedule, a heartbeat on heartbeat.kuma_url.
// An invalid schedule fails here, so a bad expression surfaces at startup
// rather than as a sweep that never runs.
func New(cfg config.Config, db *gorm.DB, opts ...Option) (*Scheduler, error) {
	s := &Scheduler{cfg: cfg, db: db, client: &http.Client{}}
	s.sweepFn = s.sweep
	for _, opt := range opts {
		opt(s)
	}
	sched, err := gocron.NewScheduler(gocron.WithLocation(time.UTC), gocron.WithLogger(gocronLogger{}))
	if err != nil {
		return nil, fmt.Errorf("failed to create scheduler: %w", err)
	}

	if r := cfg.Retention; scheduleEnabled(r.Schedule) {
		s.retentionPing = newHealthchecks(r.HealthchecksURL, s.client)
		_, err = sched.NewJob(
			gocron.CronJob(r.Schedule, false),
			gocron.NewTask(func(ctx context.Context) error { return s.sweepFn(ctx) }),
			gocron.WithName("retention"),
			gocron.WithSingletonMode(gocron.LimitModeReschedule),
		)
		if err != nil {
			return nil, fmt.Errorf("invalid retention schedule %q: %w", r.Schedule, err)
		}
	}

	if h := cfg.Heartbeat; h.KumaURL != "" {
		_, err = sched.NewJob(
			gocron.DurationJob(h.Interval),
			gocron.NewTask(s.heartbeat),
			gocron.WithName("heartbeat"),
			gocron.WithSingletonMode(gocron.LimitModeReschedule),
			gocron.WithStartAt(gocron.WithStartImmediately()),
		)
		if err != nil {
			return nil, fmt.Errorf("invalid heartbeat interval %s: %w", h.Interval, err)
		}
	}

	s.sched = sched
	return s, nil
}

// Start begins running the enabled jobs. The heartbeat probes at once and
// then every interval; the sweep waits for its schedule.
func (s *Scheduler) Start() {
	s.startedAt = time.Now()
	s.sched.Start()
	slog.Info("recurring jobs started",
		"retention_schedule", s.cfg.Retention.Schedule,
		"retention_healthchecks", s.cfg.Retention.HealthchecksURL != "",
		"heartbeat_interval", s.cfg.Heartbeat.Interval,
		"heartbeat_kuma", s.cfg.Heartbeat.KumaURL != "",
	)
}

// Stop cancels the jobs' contexts and waits for the running ones, or for ctx.
func (s *Scheduler) Stop(ctx context.Context) error {
	return s.sched.ShutdownWithContext(ctx)
}

// scheduleEnabled treats an empty expression and "off" alike. An environment
// variable cannot carry an empty value through viper, so env-only deployments
// need the word to turn the sweep off.
func scheduleEnabled(schedule string) bool {
	return schedule != "" && !strings.EqualFold(schedule, "off")
}

// gocronLogger routes the scheduler's own diagnostics into slog; its default
// logger discards them.
type gocronLogger struct{}

func (gocronLogger) Debug(msg string, args ...any) { slog.Debug(msg, args...) }
func (gocronLogger) Info(msg string, args ...any)  { slog.Info(msg, args...) }
func (gocronLogger) Warn(msg string, args ...any)  { slog.Warn(msg, args...) }
func (gocronLogger) Error(msg string, args ...any) { slog.Error(msg, args...) }
