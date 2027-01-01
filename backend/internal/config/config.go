// Package config provides configuration management for the application.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"
)

// Config holds all application configuration.
type Config struct {
	Debug         bool                `mapstructure:"debug"`
	PostKeyLength int                 `mapstructure:"post_key_length" validate:"gte=12"`
	Server        ServerConfig        `mapstructure:"server"`
	DB            DBConfig            `mapstructure:"db"`
	Admin         AdminConfig         `mapstructure:"admin"`
	Post          PostConfig          `mapstructure:"post"`
	CORS          CORSConfig          `mapstructure:"cors"`
	OAuth         OAuthConfig         `mapstructure:"oauth"`
	JWT           JWTConfig           `mapstructure:"jwt"`
	Ratelimit     RatelimitConfig     `mapstructure:"ratelimit"`
	Delivery      DeliveryConfig      `mapstructure:"delivery"`
	Render        RenderConfig        `mapstructure:"render"`
	Cloudflare    CloudflareConfig    `mapstructure:"cloudflare"`
	Observability ObservabilityConfig `mapstructure:"observability"`
	Retention     RetentionConfig     `mapstructure:"retention"`
	Heartbeat     HeartbeatConfig     `mapstructure:"heartbeat"`
}

// ServerConfig holds server-related configuration.
type ServerConfig struct {
	Host           string   `mapstructure:"host" validate:"required"`
	Port           uint16   `mapstructure:"port" validate:"required"`
	TrustedProxies []string `mapstructure:"trusted_proxies"`
	PublicURL      string   `mapstructure:"public_url" validate:"omitempty,url"`
}

// DBConfig holds database-related configuration.
type DBConfig struct {
	Driver   string `mapstructure:"driver" validate:"oneof=postgresql"`
	DSN      string `mapstructure:"dsn" validate:"required"`
	Timezone string `mapstructure:"timezone" validate:"omitempty,timezone"`
}

// AdminConfig holds admin-related configuration.
type AdminConfig struct {
	InitialUsername string `mapstructure:"initial_username" validate:"required"`
	InitialPassword string `mapstructure:"initial_password" validate:"required"`
}

// PostConfig holds post-related configuration.
type PostConfig struct {
	TitleMaxLength int `mapstructure:"title_max_length" validate:"gte=0"`
	BodyMaxBytes   int `mapstructure:"body_max_bytes" validate:"gte=0"`
	// EmailMaxBytes bounds the decoded size of the RFC 5322 message of an
	// email post. 0 = unlimited.
	EmailMaxBytes int `mapstructure:"email_max_bytes" validate:"gte=0"`
	RetentionDays int `mapstructure:"retention_days" validate:"gte=0"`
}

// CORSConfig holds CORS-related configuration.
type CORSConfig struct {
	AllowOrigins  []string `mapstructure:"allow_origins"`
	AllowHeaders  []string `mapstructure:"allow_headers"`
	ExposeHeaders []string `mapstructure:"expose_headers"`
}

// OAuthConfig holds OAuth-related configuration.
type OAuthConfig struct {
	GitHub GitHubOAuthConfig `mapstructure:"github"`
	OIDC   OIDCOAuthConfig   `mapstructure:"oidc"`
}

// GitHubOAuthConfig holds GitHub OAuth configuration.
type GitHubOAuthConfig struct {
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
	RedirectURL  string `mapstructure:"redirect_url" validate:"omitempty,url"`
	AuthURL      string `mapstructure:"auth_url" validate:"omitempty,url"`
	TokenURL     string `mapstructure:"token_url" validate:"omitempty,url"`
	UserURL      string `mapstructure:"user_url" validate:"omitempty,url"`
}

// OIDCOAuthConfig holds the OpenID Connect provider configuration. The
// provider's endpoints come from its discovery document, so only the issuer
// identifies it; issuer_url, client_id and redirect_url are all-or-nothing
// (validated at load). An empty client_secret makes markpost a public client
// that authenticates with PKCE alone.
type OIDCOAuthConfig struct {
	IssuerURL    string `mapstructure:"issuer_url" validate:"omitempty,url"`
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
	RedirectURL  string `mapstructure:"redirect_url" validate:"omitempty,url"`
	// ProviderName labels the sign-in button; empty falls back to a generic
	// OpenID Connect label on the frontend.
	ProviderName string `mapstructure:"provider_name"`
	// LinkByEmail lets a first-time sign-in adopt an existing local account
	// whose email matches, and only when the provider reports that email as
	// verified. Off keeps provider accounts strictly separate.
	LinkByEmail bool `mapstructure:"link_by_email"`
}

// Configured reports whether the OIDC provider is set up.
func (c OIDCOAuthConfig) Configured() bool {
	return c.IssuerURL != "" && c.ClientID != "" && c.RedirectURL != ""
}

// JWTConfig holds JWT-related configuration.
type JWTConfig struct {
	AccessSigningKey   string        `mapstructure:"access_signing_key" validate:"required"`
	RefreshSigningKey  string        `mapstructure:"refresh_signing_key" validate:"required"`
	AccessTokenExpire  time.Duration `mapstructure:"access_token_expire"`
	RefreshTokenExpire time.Duration `mapstructure:"refresh_token_expire"`
}

// RatelimitConfig holds rate limiting configuration for the three independent
// limiters. Each limiter is scoped to a route class and keyed on the dimension
// that actually identifies the actor (IP for the public read path, user_id for
// the authenticated write paths). Rates are per second; burst is the token
// bucket capacity. L2 carries an additional daily cap expressed as a per-second
// rate (1000/86400).
type RatelimitConfig struct {
	Read  RateLimitConfig `mapstructure:"read"`
	L2    RateLimitConfig `mapstructure:"public_write"`
	L3    RateLimitConfig `mapstructure:"authed_write"`
	Login RateLimitConfig `mapstructure:"login"`
}

// RateLimitConfig holds a single limiter's rate and burst, plus an optional
// secondary daily-cap rate (used only by L2's public-write limiter).
type RateLimitConfig struct {
	PerSecond   float64 `mapstructure:"per_second" validate:"gte=0"`
	Burst       int     `mapstructure:"burst" validate:"gte=0"`
	DailyPerSec float64 `mapstructure:"daily_per_second" validate:"gte=0"`
	DailyBurst  int     `mapstructure:"daily_burst" validate:"gte=0"`
}

// DeliveryConfig holds delivery-related configuration. The retry sequence and
// expiry wall are NOT here — they are hardcoded constants in
// internal/service/delivery/backoff.go (one channel kind today, so per-channel
// retry tuning has no consumer; see .agents/mrfcs/implemented/2026-07-10-persistent-best-effort-delivery-queue.md).
type DeliveryConfig struct {
	BodyPreviewChars int           `mapstructure:"body_preview_chars" validate:"gte=0"`
	RequestTimeout   time.Duration `mapstructure:"request_timeout" validate:"required"`
	Workers          int           `mapstructure:"workers" validate:"gte=1"`
	QueueSize        int           `mapstructure:"queue_size" validate:"gte=0"`
	ScanInterval     time.Duration `mapstructure:"scan_interval" validate:"required"`
	HistoryRetention time.Duration `mapstructure:"history_retention" validate:"required"`
}

// RenderConfig holds configuration for the in-process render cache
// (singleflight + ristretto). The cache stores rendered HTML/raw bodies keyed
// by QID + buildID; entries are invalidated on delete/prune and rotated on
// release. A small or self-hosted instance can disable or shrink it.
type RenderConfig struct {
	Enabled        bool `mapstructure:"enabled"`
	CacheSizeBytes int  `mapstructure:"cache_size_bytes" validate:"gte=0"`
	NumCounters    int  `mapstructure:"num_counters" validate:"gte=0"`
	BufferItems    int  `mapstructure:"buffer_items" validate:"gte=0"`
}

// CloudflareConfig holds the optional Cloudflare API credentials used for
// best-effort cache-tag purge on post deletion. Absent (the default) means the
// instance is self-hosted without Cloudflare; deletion still removes the origin
// render cache and DB row, and the CDN falls back to natural TTL expiry.
type CloudflareConfig struct {
	APIToken string `mapstructure:"api_token"`
	ZoneID   string `mapstructure:"zone_id"`
}

// ObservabilityConfig configures the three-pillar observability stack. All
// pillars export to the local filesystem under LogDir as JSONL; no external
// services are used (observability.md).
type ObservabilityConfig struct {
	// LogDir is the directory for app-*.jsonl / traces-*.jsonl / metrics-*.jsonl.
	// Defaults to "./logs" when empty.
	LogDir string `mapstructure:"log_dir"`
}

// RetentionConfig schedules the server's daily retention sweep: the two prune
// passes the prune-expired-posts and prune-delivery-history subcommands run,
// under the same per-row policy (a user's retention_days overrides the global
// window, 0 keeps forever, NULL inherits).
type RetentionConfig struct {
	// Schedule is a five-field cron expression evaluated in UTC; empty or "off"
	// disables the sweep.
	Schedule        string `mapstructure:"schedule"`
	BatchSize       int    `mapstructure:"batch_size" validate:"gte=0"`
	HealthchecksURL string `mapstructure:"healthchecks_url" validate:"omitempty,url"`
}

// HeartbeatConfig drives the availability heartbeat the server pushes to an
// uptime-kuma push monitor: a probe that does not report ready is pushed as
// down, and a silent server is the monitor's own late signal.
type HeartbeatConfig struct {
	// URL is the readiness endpoint probed — the container's own Caddy.
	URL      string        `mapstructure:"url" validate:"omitempty,url"`
	Interval time.Duration `mapstructure:"interval"`
	// KumaURL is the bare push endpoint; empty disables the heartbeat.
	KumaURL string `mapstructure:"kuma_url" validate:"omitempty,url"`
}

var (
	configInstance Config
	loadConfigOnce sync.Once
	loadErr        error
	configPath     string
)

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func loadConfig() {
	v := viper.New()

	setDefaults(v)

	if configPath != "" {
		exists, err := fileExists(configPath)
		if err != nil {
			loadErr = fmt.Errorf("failed to check config file: %w", err)
			return
		}
		if !exists {
			loadErr = fmt.Errorf("config file does not exist: %s", configPath)
			return
		}
		v.SetConfigFile(configPath)
		v.SetConfigType("toml")
		if err := v.ReadInConfig(); err != nil {
			loadErr = fmt.Errorf("failed to read config file: %w", err)
			return
		}
	} else {
		v.SetConfigType("toml")
		v.AddConfigPath(".")
		v.SetConfigName("config")
		// A missing ./config.toml is not fatal when no path was given: defaults
		// plus MARKPOST_* env vars are a complete configuration source on their
		// own, which is how the Docker Compose quick start is set up. Only an
		// explicit -c path is required to exist.
		var notFound viper.ConfigFileNotFoundError
		if err := v.ReadInConfig(); err != nil && !errors.As(err, &notFound) {
			loadErr = fmt.Errorf("failed to read config file: %w", err)
			return
		}
	}

	v.SetEnvPrefix("MARKPOST")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "__"))
	v.AutomaticEnv()

	if err := v.Unmarshal(&configInstance); err != nil {
		loadErr = fmt.Errorf("failed to unmarshal config: %w", err)
		return
	}

	validate := validator.New()
	if err := validate.Struct(&configInstance); err != nil {
		loadErr = fmt.Errorf("failed to validate config: %w", err)
		return
	}

	if err := validateOIDC(&configInstance.OAuth.OIDC); err != nil {
		loadErr = err
		return
	}
}

// validateOIDC enforces the all-or-nothing shape of the OIDC provider block
// and normalizes the issuer: the discovery document's `issuer` and the ID
// token's `iss` carry no trailing slash (OIDC Core compares `iss` as a plain
// string), so a slash typed into the config must not become a login failure.
func validateOIDC(c *OIDCOAuthConfig) error {
	c.IssuerURL = strings.TrimRight(strings.TrimSpace(c.IssuerURL), "/")
	set := map[string]bool{}
	for name, v := range map[string]string{
		"issuer_url": c.IssuerURL, "client_id": c.ClientID, "redirect_url": c.RedirectURL,
	} {
		set[name] = v != ""
	}
	if !set["issuer_url"] && !set["client_id"] && !set["redirect_url"] {
		return nil
	}
	if !set["issuer_url"] || !set["client_id"] || !set["redirect_url"] {
		return fmt.Errorf("oauth.oidc is partially configured: issuer_url, client_id and redirect_url must be set together")
	}
	return nil
}

// Load loads the configuration from the specified path.
func Load(path string) error {
	configPath = path
	loadConfigOnce.Do(loadConfig)
	return loadErr
}

// Get returns the loaded configuration.
func Get() Config {
	loadConfigOnce.Do(loadConfig)
	return configInstance
}

// ProjectURL is the markpost repository: where the brand link points when the
// deployment names no public address of its own.
const ProjectURL = "https://github.com/jukanntenn/markpost"

// SiteURL is the address the brand link carries — the deployment's public
// address where it has one, and the project's repository where it has none.
func SiteURL() string {
	if public := strings.TrimRight(strings.TrimSpace(Get().Server.PublicURL), "/"); public != "" {
		return public
	}
	return ProjectURL
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("debug", false)
	v.SetDefault("post_key_length", 16)
	v.SetDefault("server.host", "127.0.0.1")
	v.SetDefault("server.port", 7330)
	v.SetDefault("server.trusted_proxies", []string{"127.0.0.1", "::1"})
	v.SetDefault("server.public_url", "")
	v.SetDefault("db.driver", "postgresql")
	v.SetDefault("db.dsn", "host=127.0.0.1 user=markpost password=markpost dbname=markpost sslmode=disable")
	v.SetDefault("db.timezone", "UTC")
	v.SetDefault("admin.initial_username", "markpost")
	v.SetDefault("admin.initial_password", "markpost")
	v.SetDefault("post.title_max_length", 150)
	v.SetDefault("post.body_max_bytes", 32768)
	v.SetDefault("post.email_max_bytes", 32768) // 32 KiB
	v.SetDefault("post.retention_days", 7)
	v.SetDefault("cors.allow_origins", []string{"*"})
	v.SetDefault("cors.allow_headers", []string{"Content-Type", "Authorization", "X-OAuth-State"})
	v.SetDefault("cors.expose_headers", []string{
		"X-Rate-Limit-Limit",
		"X-Rate-Limit-Duration",
		"X-Rate-Limit-Request-Forwarded-For",
		"X-Rate-Limit-Request-Remote-Addr",
		"RateLimit-Limit",
		"RateLimit-Reset",
		"RateLimit-Remaining",
		// C2.4：429 的 Retry-After 必须暴露给浏览器读取（B1.10 倒计时）。
		"Retry-After",
	})
	v.SetDefault("oauth.github.client_id", "")
	v.SetDefault("oauth.github.client_secret", "")
	v.SetDefault("oauth.github.redirect_url", "")
	v.SetDefault("oauth.github.auth_url", "")
	v.SetDefault("oauth.github.token_url", "")
	v.SetDefault("oauth.github.user_url", "")
	// Registered so AutomaticEnv can resolve MARKPOST_OAUTH__OIDC__* (an absent
	// [oauth.oidc] section means "no OIDC provider").
	v.SetDefault("oauth.oidc.issuer_url", "")
	v.SetDefault("oauth.oidc.client_id", "")
	v.SetDefault("oauth.oidc.client_secret", "")
	v.SetDefault("oauth.oidc.redirect_url", "")
	v.SetDefault("oauth.oidc.provider_name", "")
	v.SetDefault("oauth.oidc.link_by_email", true)
	v.SetDefault("jwt.access_signing_key", "")
	v.SetDefault("jwt.refresh_signing_key", "")
	v.SetDefault("jwt.access_token_expire", "24h")
	v.SetDefault("jwt.refresh_token_expire", "720h")
	// L1 read: per-IP, generous — the CDN absorbs most reads; this only governs
	// the small fraction that revalidates against the origin.
	v.SetDefault("ratelimit.read.per_second", 100)
	v.SetDefault("ratelimit.read.burst", 200)
	// L2 public write: per user_id (resolved by PostKey). 10/min + a 1000/day cap,
	// matching the business hard limits.
	v.SetDefault("ratelimit.public_write.per_second", 0.1666666667)
	v.SetDefault("ratelimit.public_write.burst", 20)
	v.SetDefault("ratelimit.public_write.daily_per_second", 1000.0/86400)
	v.SetDefault("ratelimit.public_write.daily_burst", 1000)
	// L3 authenticated write: per user_id from the JWT. 30/min.
	v.SetDefault("ratelimit.authed_write.per_second", 0.5)
	v.SetDefault("ratelimit.authed_write.burst", 60)
	// C2.1 层 A: login endpoint IP limiter — 5/min per IP (dedicated limiter,
	// not shared with L1/L3).
	v.SetDefault("ratelimit.login.per_second", 5.0/60)
	v.SetDefault("ratelimit.login.burst", 5)
	v.SetDefault("delivery.body_preview_chars", 200)
	v.SetDefault("delivery.request_timeout", "5s")
	v.SetDefault("delivery.workers", 32)
	v.SetDefault("delivery.queue_size", 1024)
	v.SetDefault("delivery.scan_interval", "1s")
	v.SetDefault("delivery.history_retention", "168h")
	v.SetDefault("render.enabled", true)
	v.SetDefault("render.cache_size_bytes", 134217728) // 128 MiB
	v.SetDefault("render.num_counters", 100000)        // ~10x expected key count
	v.SetDefault("render.buffer_items", 64)
	// Registered purely so AutomaticEnv can resolve MARKPOST_CLOUDFLARE__*: viper
	// only reads an env var for a key it already knows, and these have no other
	// default source (an absent [cloudflare] section means "no Cloudflare").
	v.SetDefault("cloudflare.api_token", "")
	v.SetDefault("cloudflare.zone_id", "")
	v.SetDefault("observability.log_dir", "./logs")
	v.SetDefault("retention.schedule", "15 4 * * *")
	v.SetDefault("retention.batch_size", 1000)
	v.SetDefault("retention.healthchecks_url", "")
	v.SetDefault("heartbeat.url", "http://127.0.0.1:2053/api/v1/ready")
	v.SetDefault("heartbeat.interval", "60s")
	v.SetDefault("heartbeat.kuma_url", "")
}

// ResetForTest resets the configuration for testing purposes.
func ResetForTest() {
	configInstance = Config{}
	loadConfigOnce = sync.Once{}
	loadErr = nil
	configPath = ""
}
