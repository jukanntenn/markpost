// Package main provides the entry point for the Markpost server.
//
// @title Markpost API
// @version 1.0
// @description Markpost backend API for post management and delivery.
// @host localhost:7330
// @BasePath /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description "Bearer <access_token>"
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"markpost/internal/domain/delivery"

	"markpost/cmd"
	_ "markpost/docs"
	v1 "markpost/internal/api/rest/v1"
	"markpost/internal/config"
	"markpost/internal/domain/settings"
	"markpost/internal/domain/user"
	"markpost/internal/infra"
	"markpost/internal/jobs"
	"markpost/internal/middleware"
	"markpost/internal/observability"
	"markpost/internal/service/admin"
	"markpost/internal/service/auth"
	deliverysvc "markpost/internal/service/delivery"
	"markpost/internal/service/me"
	postsvc "markpost/internal/service/post"

	"github.com/gin-contrib/cors"
	ginI18n "github.com/gin-contrib/i18n"
	"github.com/gin-gonic/gin"
	"github.com/pelletier/go-toml/v2"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"github.com/urfave/cli/v2"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
	"golang.org/x/text/language"
	"gorm.io/gorm"
)

var authSvc *auth.Service
var postSvc *postsvc.Service
var jwtSvc *auth.JWTService

var userRepo user.Repository
var tokenRepo user.TokenRepository
var settingsRepo settings.Repository

// version is injected at build time via -ldflags "-X main.version=..." for
// Docker builds (which lack a .git directory). Local `go build`/`go run` leave
// it empty, in which case effectiveVersion falls back to the VCS revision that
// Go embeds automatically.
var version = ""

// effectiveVersion returns the build version: the ldflags-injected value when
// set (Docker builds), otherwise the short VCS revision embedded by the Go
// toolchain (local builds), finally "undefined" as a last resort.
func effectiveVersion() string {
	info, _ := debug.ReadBuildInfo()
	return versionFrom(version, info)
}

// versionFrom resolves the version over an injected string and a build info.
// The arguments keep the fallbacks testable: a test binary's own build info
// carries the checkout's VCS revision.
func versionFrom(injected string, info *debug.BuildInfo) string {
	if injected != "" {
		return injected
	}
	if info != nil {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 8 {
				return "dev-" + s.Value[:8]
			}
		}
	}
	return "undefined"
}

// UseCors configures CORS middleware for the gin router.
func UseCors(r *gin.Engine) {
	cfg := config.Get()
	c := cors.DefaultConfig()
	c.AllowOrigins = cfg.CORS.AllowOrigins
	c.AllowHeaders = cfg.CORS.AllowHeaders
	c.ExposeHeaders = cfg.CORS.ExposeHeaders
	r.Use(cors.New(c))
}

func main() {
	app := &cli.App{
		Name:    "markpost",
		Usage:   "Markpost backend server and management commands",
		Version: effectiveVersion(),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Usage:   "Path to config file",
			},
		},
		Commands: []*cli.Command{
			{
				Name:  "serve",
				Usage: "Start HTTP server",
				Action: func(c *cli.Context) error {
					serve(c.String("config"))
					return nil
				},
			},
			{
				Name:  "reset-password",
				Usage: "Reset a user's password and revoke all sessions",
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:     "username",
						Aliases:  []string{"u"},
						Usage:    "Username of the user to reset",
						Required: true,
					},
					&cli.StringFlag{
						Name:    "password",
						Aliases: []string{"p"},
						Usage:   "New password (generates a random one if omitted)",
					},
				},
				Action: func(c *cli.Context) error {
					return cmd.RunResetPassword(c.String("config"), c.String("username"), c.String("password"))
				},
			},
			{
				Name:  "import-fake-posts",
				Usage: "Import fake posts from a JSON file (for load-test seeding)",
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:     "file",
						Aliases:  []string{"f"},
						Usage:    "Path to the JSON file produced by tools/generate_fake_data",
						Required: true,
					},
				},
				Action: func(c *cli.Context) error {
					return cmd.RunImportFakePosts(c.String("config"), c.String("file"))
				},
			},
			{
				Name:  "migrate",
				Usage: "Run database migrations (postgres)",
				Subcommands: []*cli.Command{
					{
						Name:  "up",
						Usage: "Apply all pending migrations",
						Action: func(c *cli.Context) error {
							return cmd.RunMigrateUp(c.String("config"))
						},
					},
					{
						Name:  "down",
						Usage: "Roll back N migrations",
						Flags: []cli.Flag{
							&cli.IntFlag{Name: "steps", Value: 1, Usage: "Number of migrations to roll back"},
						},
						Action: func(c *cli.Context) error {
							return cmd.RunMigrateDown(c.String("config"), c.Int("steps"))
						},
					},
					{
						Name:  "force",
						Usage: "Force-set migration version (for baselining an existing DB)",
						Flags: []cli.Flag{
							&cli.IntFlag{Name: "version", Required: true, Usage: "Target version"},
						},
						Action: func(c *cli.Context) error {
							return cmd.RunMigrateForce(c.String("config"), c.Int("version"))
						},
					},
					{
						Name:  "version",
						Usage: "Print current migration version",
						Action: func(c *cli.Context) error {
							return cmd.RunMigrateVersion(c.String("config"))
						},
					},
				},
			},
			{
				Name:  "seed-users",
				Usage: "Create test users with post_keys (and optional delivery channels) for load testing",
				Flags: []cli.Flag{
					&cli.IntFlag{
						Name:  "count",
						Usage: "Number of users to create",
						Value: 100,
					},
					&cli.StringFlag{
						Name:  "prefix",
						Usage: "Username prefix for seeded users",
						Value: "loadtest",
					},
					&cli.StringFlag{
						Name:  "password",
						Usage: "Password for seeded users",
						Value: "loadtestpass",
					},
					&cli.IntFlag{
						Name:  "channels",
						Usage: "Number of Feishu delivery channels to attach per user",
						Value: 0,
					},
					&cli.StringFlag{
						Name:  "channel-keywords",
						Usage: "Keyword filter expression for each delivery channel",
						Value: "",
					},
				},
				Action: func(c *cli.Context) error {
					return cmd.RunSeedUsers(
						c.String("config"),
						c.Int("count"),
						c.String("prefix"),
						c.String("password"),
						c.Int("channels"),
						c.String("channel-keywords"),
					)
				},
			},
			{
				Name:  "prune-expired-posts",
				Usage: "Delete posts older than the retention window (also scheduled by serve)",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "dry-run",
						Usage: "Count expired posts without deleting",
					},
					&cli.IntFlag{
						Name:  "batch-size",
						Usage: "Rows deleted per statement (0 = server default)",
						Value: 0,
					},
				},
				Action: func(c *cli.Context) error {
					return cmd.RunPruneExpiredPosts(c.String("config"), c.Bool("dry-run"), c.Int("batch-size"))
				},
			},
			{
				Name:  "prune-delivery-history",
				Usage: "Delete delivery_history rows older than the retention window (also scheduled by serve)",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "dry-run",
						Usage: "Count old rows without deleting",
					},
					&cli.IntFlag{
						Name:  "batch-size",
						Usage: "Rows deleted per statement (0 = server default)",
						Value: 0,
					},
				},
				Action: func(c *cli.Context) error {
					return cmd.RunPruneDeliveryHistory(c.String("config"), c.Bool("dry-run"), c.Int("batch-size"))
				},
			},
		},
		Action: func(c *cli.Context) error {
			serve(c.String("config"))
			return nil
		},
	}

	if err := app.Run(os.Args); err != nil {
		log.Fatalf("Failed to run markpost: %v", err)
	}
}

// historyExpiryCounter adapts the AttemptRepository's history-shaped expiry
// counter to the admin service's RetentionCounter port.
type historyExpiryCounter struct {
	repo delivery.AttemptRepository
}

func (h historyExpiryCounter) CountExpiringForUsers(ctx context.Context, userIDs []int, vipOnly bool, cutoff *time.Time) (int64, error) {
	return h.repo.CountHistoryExpiringForUsers(ctx, userIDs, vipOnly, cutoff)
}

func serve(configPath string) {
	if err := config.Load(configPath); err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	cfg := config.Get()

	dbInstance, err := infra.New(cfg.DB.DSN, cfg.DB.Timezone)
	if err != nil {
		log.Fatalf("Failed to init database: %v", err)
	}

	// Readiness probe backing store: the pool beneath gorm, extracted once so
	// the /api/v1/ready handler can take it as a Pinger without the API
	// layer importing gorm.
	sqlDB, err := dbInstance.DB().DB()
	if err != nil {
		log.Fatalf("Failed to get database pool: %v", err)
	}

	// Observability: three pillars (logs/traces/metrics). File mode writes the
	// local JSONL files; OTLP mode (OTEL_EXPORTER_OTLP_ENDPOINT set) ships all
	// three pillars to the collector, with app logs dual-written locally as
	// the crash channel.
	logDir := cfg.Observability.LogDir
	if logDir == "" {
		logDir = "./logs"
	}
	appLogger := observability.NewAppLogger(logDir)
	tracesLogger := observability.NewTracesLogger(logDir)
	metricsLogger := observability.NewMetricsLogger(logDir)
	providers, err := observability.Init(appLogger, tracesLogger, metricsLogger)
	if err != nil {
		log.Fatalf("Failed to init observability: %v", err)
	}
	// Structured logging with trace_id/span_id correlation (observability.md
	// §trace↔log 关联). Replaces the default text handler. The level applies
	// to both the file and the OTLP channel: debug stays local/dev only.
	logLevel := slog.LevelInfo
	if cfg.Debug {
		logLevel = slog.LevelDebug
	}
	providers.InstallSlogDefault(appLogger, logLevel)

	// Timezone self-check: emit the resolved process TZ, the configured DB
	// timezone, and the live Postgres session timezone so any future drift
	// (process zone vs. configured zone vs. NowFunc) is visible in app-*.jsonl.
	logTimezoneSelfCheck(cfg.DB.Timezone, dbInstance.DB())

	// Business metrics (docs/metrics.md is the generated inventory; runtime
	// go.* metrics come from contrib runtime started inside Init). Resolved
	// once; instruments are no-ops before Init, so this is safe in any boot
	// order.
	metrics := observability.NewMetrics()

	userRepo = infra.NewUserRepository(dbInstance.DB(), cfg.PostKeyLength)
	tokenRepo = infra.NewTokenRepository(dbInstance.DB())
	settingsRepo = infra.NewSettingsRepository(dbInstance.DB())

	RegisterValidators()

	jwtSvc = auth.NewJWTService(
		cfg.JWT.AccessSigningKey,
		cfg.JWT.RefreshSigningKey,
		cfg.JWT.AccessTokenExpire,
		cfg.JWT.RefreshTokenExpire,
	)

	oauthEndpoint := github.Endpoint
	if cfg.OAuth.GitHub.AuthURL != "" {
		oauthEndpoint.AuthURL = cfg.OAuth.GitHub.AuthURL
	}
	if cfg.OAuth.GitHub.TokenURL != "" {
		oauthEndpoint.TokenURL = cfg.OAuth.GitHub.TokenURL
	}

	authSvc = auth.NewService(
		userRepo,
		tokenRepo,
		&oauth2.Config{
			ClientID:     cfg.OAuth.GitHub.ClientID,
			ClientSecret: cfg.OAuth.GitHub.ClientSecret,
			RedirectURL:  cfg.OAuth.GitHub.RedirectURL,
			Scopes:       []string{"user:email"},
			Endpoint:     oauthEndpoint,
		},
		jwtSvc,
		"markpost",
		cfg.Admin.InitialPassword,
		auth.WithMetrics(&authMetrics{metrics}),
	).WithUserURL(cfg.OAuth.GitHub.UserURL)
	if stateStore, err := auth.NewRistrettoOAuthStateStore(); err == nil {
		authSvc = authSvc.WithOAuthStateStore(stateStore)
	} else {
		slog.Error("OAuth state store disabled", "error", err)
	}
	authSvc = authSvc.WithVIPStrategy(settingsRepo)
	authSvc = authSvc.WithOIDC(
		cfg.OAuth.OIDC.IssuerURL,
		cfg.OAuth.OIDC.ClientID,
		cfg.OAuth.OIDC.ClientSecret,
		cfg.OAuth.OIDC.RedirectURL,
		cfg.OAuth.OIDC.LinkByEmail,
	)

	slog.Info("initializing first admin user", "username", cfg.Admin.InitialUsername)
	if err := authSvc.InitializeFirstAdmin(context.Background(), cfg.Admin.InitialUsername); err != nil {
		slog.Error("failed to initialize first admin", "error", err)
		os.Exit(1)
	}

	postRepo := infra.NewPostRepository(dbInstance.DB())
	postEmailRepo := infra.NewPostEmailRepository(dbInstance.DB())

	deliveryRepo := infra.NewDeliveryChannelRepository(dbInstance.DB())
	attemptRepo := infra.NewAttemptRepository(dbInstance.DB())
	deliverySvc := deliverysvc.NewService(deliveryRepo, attemptRepo)

	postDeliverySvc := deliverysvc.NewPostDeliveryService().WithEmailReader(postEmailRepo)
	deliveryDispatcher := deliverysvc.NewDispatcher(
		attemptRepo, deliveryRepo, postRepo, postDeliverySvc,
		deliverysvc.WithMetrics(&dispatcherMetrics{metrics}),
	)
	dispatcherCtx, dispatcherCancel := context.WithCancel(context.Background())
	defer dispatcherCancel()
	deliveryDispatcher.Start(dispatcherCtx)
	defer deliveryDispatcher.Stop()

	postSvc = postsvc.NewService(postRepo, deliveryDispatcher,
		postsvc.WithMetrics(&postMetrics{metrics}),
		postsvc.WithEmailRepository(postEmailRepo),
	)

	auditRepo := infra.NewAuditRepository(dbInstance.DB())
	adminSvc := admin.NewService(userRepo, postSvc, deliverySvc, attemptRepo, tokenRepo, auditRepo)
	adminSvc.SetUserMutator(userRepo)
	adminSvc.SetChannelMutator(deliveryRepo)
	adminSvc.SetSettingsStore(settingsRepo)
	// Retention impact previews need raw post/history expiry counters and the
	// global fallback windows mirrored from config (MRFC
	// 2026-08-31-per-user-history-retention-policy).
	adminSvc.SetRetentionCounters(postRepo, historyExpiryCounter{attemptRepo}, cfg.Post.RetentionDays, cfg.Delivery.HistoryRetention)

	// Self-scoped reads resolve against the same global fallback windows the
	// prune sweeps use (MRFC 2026-09-02-user-facing-retention-visibility).
	meSvc := me.NewService(cfg.Post.RetentionDays, cfg.Delivery.HistoryRetention)

	// gin.New (not gin.Default): we install otelgin for HTTP spans and our own
	// Fallback panic recovery, replacing gin's built-in Logger/Recovery
	// (observability.md §初始化装配).
	r := gin.New()
	r.LoadHTMLGlob("templates/*")

	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		log.Fatalf("Failed to set trusted proxies: %v", err)
	}

	// otelgin creates a trace span per HTTP request (method/path/status/latency).
	r.Use(otelgin.Middleware("markpost"))
	r.Use(middleware.ActiveRequests())

	r.Use(ginI18n.Localize(ginI18n.WithBundle(&ginI18n.BundleCfg{
		RootPath: "./locales",
		AcceptLanguage: []language.Tag{
			language.English,
			language.SimplifiedChinese,
			language.TraditionalChinese,
			language.Japanese,
		},
		DefaultLanguage:  language.English,
		UnmarshalFunc:    toml.Unmarshal,
		FormatBundleFile: "toml",
	})))

	r.Use(middleware.Fallback())

	UseCors(r)

	slog.Info("initializing rate limiting")
	SetupRoutes(r, deliverySvc, adminSvc, meSvc, sqlDB)

	listenAddr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	slog.Info("server starting", "addr", listenAddr)

	scheduler, err := jobs.New(cfg, dbInstance.DB())
	if err != nil {
		log.Fatalf("Failed to init recurring jobs: %v", err)
	}

	// The listener is bound before the recurring jobs start: the heartbeat
	// probes this server's own front door, so it must be open first, and a
	// bind failure must surface here instead of as a pushed outage.
	var lc net.ListenConfig
	listener, err := lc.Listen(context.Background(), "tcp", listenAddr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", listenAddr, err)
	}
	scheduler.Start()

	// Graceful shutdown: on SIGINT/SIGTERM stop accepting connections, flush
	// OTel exporters (so no buffered spans/metrics are lost), close the
	// timberjack loggers, stop the delivery dispatcher, and close the DB.
	srv := &http.Server{
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			dispatcherCancel()
			deliveryDispatcher.Stop()
			slog.Error("failed to start server", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	slog.Info("shutting down")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := scheduler.Stop(shutdownCtx); err != nil {
		slog.Error("recurring jobs shutdown error", "error", err)
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}
	dispatcherCancel()
	deliveryDispatcher.Stop()
	if err := providers.Shutdown(shutdownCtx); err != nil {
		slog.Error("observability shutdown error", "error", err)
	}
	if err := dbInstance.Close(); err != nil {
		slog.Error("failed to close database", "error", err)
	}
	slog.Info("server stopped")
}

// logTimezoneSelfCheck emits the process TZ, the configured DB timezone, and
// the live Postgres session timezone. The container has no zone of its own, so
// the one configuration that drifts them — a DSN carrying its own `timezone=`,
// which leaves the session on another zone than the configured one — shows up
// here in app-*.jsonl, making timestamp issues diagnosable instead of silent.
func logTimezoneSelfCheck(cfgTimezone string, db *gorm.DB) {
	processTZ, _ := time.Now().Zone()
	sessionTZ := "unknown"
	var pgTZ string
	if err := db.Raw("SHOW TIME ZONE").Scan(&pgTZ).Error; err == nil {
		sessionTZ = pgTZ
	}
	slog.Info("timezone resolved",
		"process_zone", processTZ,
		"config_db_timezone", cfgTimezone,
		"postgres_session_timezone", sessionTZ,
	)
}

// SetupRoutes configures all API routes for the application.
func SetupRoutes(r *gin.Engine, deliverySvc *deliverysvc.Service, adminSvc *admin.Service, meSvc *me.Service, sqlDB *sql.DB) {
	cfg := config.Get()

	// Three independent rate limiters, each scoped to a route class and keyed on
	// the dimension that identifies the actor. They replace the single global
	// limiter so read throttling is no longer coupled to write throttling.
	l1Read := middleware.NewLimiter(cfg.Ratelimit.Read.PerSecond, cfg.Ratelimit.Read.Burst)
	l2Write := middleware.NewLimiter(cfg.Ratelimit.L2.PerSecond, cfg.Ratelimit.L2.Burst)
	l2Daily := middleware.NewLimiter(cfg.Ratelimit.L2.DailyPerSec, cfg.Ratelimit.L2.DailyBurst)
	l3Write := middleware.NewLimiter(cfg.Ratelimit.L3.PerSecond, cfg.Ratelimit.L3.Burst)
	// C2.1 层 A：登录端点专用 IP 限流（默认 5/min），不复用 L1/L3。
	loginLimiter := middleware.NewLimiter(cfg.Ratelimit.Login.PerSecond, cfg.Ratelimit.Login.Burst)

	if cfg.Debug {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler, ginSwagger.URL("/swagger/doc.json")))
	}

	apiV1 := r.Group("/api/v1")
	apiV1.Use(middleware.NoStore())
	apiV1.GET("/health", v1.Health())
	apiV1.GET("/ready", v1.Readiness(sqlDB))
	apiV1.GET("/version", v1.Version(effectiveVersion()))

	oauthGroup := apiV1.Group("/oauth")
	{
		oauthGroup.GET("/providers", v1.ListProviders(authSvc))
		oauthGroup.GET("/url", v1.GenerateGitHubOAuthURL(authSvc))
		oauthGroup.POST("/login", middleware.RateLimitByIP(loginLimiter), v1.LoginGitHub(authSvc))
		oauthGroup.GET("/oidc/url", v1.GenerateOIDCOAuthURL(authSvc))
		oauthGroup.POST("/oidc/login", middleware.RateLimitByIP(loginLimiter), v1.LoginOIDC(authSvc))
	}

	authGroup := apiV1.Group("/auth")
	{
		authGroup.POST("/login", middleware.RateLimitByIP(loginLimiter), v1.LoginWithUsername(authSvc))
		authGroup.POST("/refresh", v1.RefreshToken(authSvc))
	}

	jwtAuth := apiV1.Group("")
	jwtAuth.Use(middleware.AuthWithBlacklist(jwtSvc, userRepo, tokenRepo))
	{
		jwtAuth.GET("/post-key", v1.QueryPostKey(authSvc))
		jwtAuth.GET("/posts", v1.PostsList(postSvc))
		jwtAuth.GET("/me", v1.MeProfile())
		jwtAuth.GET("/me/retention", v1.MeRetention(meSvc))

		// L3: authenticated state changes keyed on user_id (from JWT). Reads
		// (GET) stay outside the limiter so listing does not consume the write
		// budget.
		jwtWrite := jwtAuth.Group("")
		jwtWrite.Use(middleware.RateLimitByUserID(l3Write))
		{
			jwtWrite.POST("/auth/logout", v1.Logout(authSvc))
			jwtWrite.POST("/auth/change-password", v1.ChangePassword(authSvc))
			jwtWrite.DELETE("/posts/:id", v1.DeleteOwnPost(postSvc))
			jwtWrite.POST("/post-key/rotate", v1.RotatePostKey(authSvc))
			jwtWrite.DELETE("/auth/sessions", v1.RevokeAllSessions(authSvc))
			jwtWrite.DELETE("/auth/sessions/:token_id", v1.RevokeSession(authSvc))
		}
		jwtAuth.GET("/auth/sessions", v1.ListSessions(authSvc))

		deliveryGroup := jwtAuth.Group("/delivery/channels")
		{
			deliveryGroup.GET("", v1.ListDeliveryChannels(deliverySvc))
			deliveryGroup.POST("", middleware.RateLimitByUserID(l3Write), v1.CreateDeliveryChannel(deliverySvc))
			deliveryGroup.PATCH("/:id", middleware.RateLimitByUserID(l3Write), v1.UpdateDeliveryChannel(deliverySvc))
			deliveryGroup.DELETE("/:id", middleware.RateLimitByUserID(l3Write), v1.DeleteDeliveryChannel(deliverySvc))
			deliveryGroup.POST("/:id/test", middleware.RateLimitByUserID(l3Write), v1.TestDeliveryChannel(deliverySvc))
		}
		jwtAuth.GET("/delivery/history", v1.ListDeliveryHistory(deliverySvc))
		jwtAuth.GET("/delivery/latest", v1.LatestDeliveryPerChannel(deliverySvc))
		jwtAuth.GET("/delivery/stats", v1.DeliveryStats(deliverySvc))
		jwtAuth.GET("/delivery/pending", v1.PendingDeliveryAttempts(deliverySvc))

		adminGroup := jwtAuth.Group("/admin")
		adminGroup.Use(middleware.RequireAdmin())
		{
			adminGroup.GET("/users", v1.AdminListUsers(adminSvc))
			adminGroup.GET("/users/:id", v1.AdminGetUser(adminSvc))
			adminGroup.POST("/users", middleware.RateLimitByUserID(l3Write), v1.AdminCreateUser(adminSvc))
			adminGroup.PATCH("/users/:id/role", middleware.RateLimitByUserID(l3Write), v1.AdminSetUserRole(adminSvc))
			adminGroup.POST("/users/:id/password", middleware.RateLimitByUserID(l3Write), v1.AdminResetUserPassword(adminSvc))
			adminGroup.PATCH("/users/:id/active", middleware.RateLimitByUserID(l3Write), v1.AdminSetUserActive(adminSvc))
			adminGroup.PATCH("/users/:id/vip", middleware.RateLimitByUserID(l3Write), v1.AdminSetUserVIP(adminSvc))
			adminGroup.PATCH("/users/:id/retention", middleware.RateLimitByUserID(l3Write), v1.AdminSetUserRetention(adminSvc))
			adminGroup.POST("/users/retention/bulk", middleware.RateLimitByUserID(l3Write), v1.AdminBulkSetRetention(adminSvc))
			adminGroup.POST("/retention/impact", v1.AdminRetentionImpact(adminSvc))
			adminGroup.GET("/retention/defaults", v1.AdminRetentionDefaults(adminSvc))
			adminGroup.DELETE("/users/:id", middleware.RateLimitByUserID(l3Write), v1.AdminDeleteUser(adminSvc))
			adminGroup.GET("/users/:id/sessions", v1.AdminListSessions(adminSvc))
			adminGroup.DELETE("/users/:id/sessions", middleware.RateLimitByUserID(l3Write), v1.AdminRevokeUserSessions(adminSvc))
			adminGroup.GET("/posts", v1.AdminListPosts(adminSvc))
			adminGroup.GET("/delivery/channels", v1.AdminListChannels(adminSvc))
			adminGroup.POST("/delivery/channels", middleware.RateLimitByUserID(l3Write), v1.AdminCreateChannel(adminSvc))
			adminGroup.PATCH("/delivery/channels/:id/enabled", middleware.RateLimitByUserID(l3Write), v1.AdminSetChannelEnabled(adminSvc))
			adminGroup.DELETE("/delivery/channels/:id", middleware.RateLimitByUserID(l3Write), v1.AdminDeleteChannel(adminSvc))
			adminGroup.GET("/delivery/history", v1.AdminListDeliveryHistory(adminSvc))
			adminGroup.GET("/delivery/stats", v1.AdminDeliveryStats(adminSvc))
			adminGroup.GET("/audit-logs", v1.AdminListAuditLogs(adminSvc))
			adminGroup.GET("/stats", v1.AdminGetStats(adminSvc))
			adminGroup.GET("/settings", v1.AdminGetSettings(adminSvc))
			adminGroup.PUT("/settings/:key", middleware.RateLimitByUserID(l3Write), v1.AdminSetSetting(adminSvc))
			adminGroup.GET("/locked-channels", v1.AdminLockedChannels(adminSvc))
			adminGroup.DELETE("/sessions/:token_id", middleware.RateLimitByUserID(l3Write), v1.AdminRevokeSession(adminSvc))
			adminGroup.DELETE("/posts/:id", middleware.RateLimitByUserID(l3Write), v1.DeleteAnyPost(postSvc, adminSvc))
		}
	}

	// L2: public writes keyed on user_id, resolved by PostKey. The 10/min and
	// 1000/day limiters chain so both must pass.
	r.POST("/:post_key", middleware.PostKey(userRepo), middleware.RateLimitByUserID(l2Write, l2Daily), v1.CreatePost(postSvc))
	r.GET("/static/:filename", v1.StaticAsset())
	// L1: public reads keyed on client IP.
	r.GET("/:id", middleware.RateLimitByIP(l1Read), v1.RenderPost(postSvc))

	r.NoRoute(v1.NotFound())
}
