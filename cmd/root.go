package cmd

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/xuboboo/web2api/core"
	browserprofile "github.com/xuboboo/web2api/core/browser"
	"github.com/xuboboo/web2api/platform"
)

const (
	version               = "0.8.19"
	defaultConfigFilename = "config"
	envPrefix             = "WEB2API"
)

type Config struct {
	Server         ServerConfig         `mapstructure:"server"`
	App            AppConfig            `mapstructure:"app"`
	Proxies        core.ProxiesConfig   `mapstructure:"proxies"`
	Cache          CacheConfig          `mapstructure:"cache"`
	IndexJobs      IndexJobsConfig      `mapstructure:"index_jobs"`
	Resilience     ResilienceConfig     `mapstructure:"resilience"`
	CircuitBreaker CircuitBreakerConfig `mapstructure:"circuit_breaker"`
	CORS           CORSConfig           `mapstructure:"cors"`
	BaiduConfig    EngineConfig         `mapstructure:"baidu"`
	BingConfig     BingConfig           `mapstructure:"bing"`
	// Mainland-China engines.
	SogouConfig EngineConfig `mapstructure:"sogou"`
	So360Config EngineConfig `mapstructure:"so360"`

	// Platform backs the 收录查询平台: API keys, quotas, usage journal, admin
	// auth (JWT) and the static admin panel data. Field names are fixed by the
	// product contract and map 1:1 onto the config.yaml `platform:` node.
	Platform platform.PlatformConfig `mapstructure:"platform"`

	// Stability carries the engine cooldown state machine knobs (契约 A):
	// stability.engine_cooldown.{steps_minutes, reset_after_minutes}.
	Stability core.StabilityConfig `mapstructure:"stability"`

	// Security carries the platform hardening knobs (契约 B) plus the optional
	// data-plane auth switch: security.{admin_rate_per_minute, data_plane_auth,
	// login_lockout.{fails, minutes}}.
	Security platform.SecurityConfig `mapstructure:"security"`
}

type ServerConfig struct {
	Host          string `mapstructure:"host"`
	Port          int    `mapstructure:"port"`
	ConfigPath    string `mapstructure:"config_path"`
	IsDebug       bool   `mapstructure:"debug"`
	IsVerbose     bool   `mapstructure:"verbose"`
	IsQuiet       bool   `mapstructure:"quiet"`
	IsRawRequests bool   `mapstructure:"raw_requests"`
	Insecure      bool   `mapstructure:"insecure"`
}

type AppConfig struct {
	Timeout        int    `mapstructure:"timeout"`
	BrowserPath    string `mapstructure:"browser_path"`
	ProfilesJSON   string `mapstructure:"profiles"`
	IsBrowserHead  bool   `mapstructure:"head"`
	IsLeaveHead    bool   `mapstructure:"leave_head"`
	IsLeakless     bool   `mapstructure:"leakless"`
	BlockResources string `mapstructure:"block_resources"`
	BlockTrackers  bool   `mapstructure:"block_trackers"`
	DebugEndpoints bool   `mapstructure:"debug_endpoints"`
	LogFormat      string `mapstructure:"log_format"`
	LogLevel       string `mapstructure:"log_level"`
	SaveLog        bool   `mapstructure:"save_log"`
	// LogMaxMB / LogBackups bound the serve-mode ./logs.txt with size-triggered
	// rolling (S4-GAP 日志轮转). 0 disables rotation (legacy infinite append).
	LogMaxMB   int `mapstructure:"log_max_mb"`
	LogBackups int `mapstructure:"log_backups"`
	// LogRetentionDays deletes rotated log files older than this many days
	// (serve log + audit log). 0 = keep every rotation, only the backup cap applies.
	LogRetentionDays int           `mapstructure:"log_retention_days"`
	MaxProcesses     int           `mapstructure:"max_processes"`
	IdleTTL          time.Duration `mapstructure:"idle_ttl"`
	// MaxConcurrentRequests caps in-flight search/index requests (0 = unlimited).
	MaxConcurrentRequests int `mapstructure:"max_concurrent_requests"`
}

type EngineConfig struct {
	core.SearchEngineOptions `mapstructure:",squash"`
	Proxy                    string `mapstructure:"proxy"`
	// Disabled leaves the engine out of serve: no endpoints registered.
	Disabled bool `mapstructure:"disabled"`
}

type BingConfig struct {
	EngineConfig `mapstructure:",squash"`
	// SearchBox types the query on the homepage; false opens /search directly.
	SearchBox bool `mapstructure:"search_box"`
}

type CacheConfig struct {
	TTLSeconds int `mapstructure:"ttl_seconds"`
	MaxSize    int `mapstructure:"max_size"`
	// IndexCheckTTLSeconds caches index/check batch responses for this long
	// (S4-GAP 性能项 a). 0 = off (每次真实打引擎, 现语义保持).
	IndexCheckTTLSeconds int `mapstructure:"index_check_ttl_seconds"`
}

// IndexJobsConfig is the `index_jobs:` node: the asynchronous batch queue used
// when /v1/index/check receives more URLs than one synchronous request can hold.
type IndexJobsConfig struct {
	Enabled bool `mapstructure:"enabled"`
	// Dir is where job state is persisted (default <platform.data_dir>/index_jobs).
	Dir string `mapstructure:"dir"`
	// MaxURLs caps one submission.
	MaxURLs int `mapstructure:"max_urls"`
	// MaxQueuedURLs and MaxQueuedURLBytes bound the total resident URL input set.
	MaxQueuedURLs     int64 `mapstructure:"max_queued_urls"`
	MaxQueuedURLBytes int64 `mapstructure:"max_queued_url_bytes"`
	// Chunk sizes one progress write.
	Chunk int `mapstructure:"chunk"`
	// MaxUnitRetries retries a URL blocked by a transient engine condition.
	MaxUnitRetries int `mapstructure:"max_unit_retries"`
	// RetentionDays enables deletion of terminal jobs after this many days.
	RetentionDays    int           `mapstructure:"retention_days"`
	ScheduleEnabled  bool          `mapstructure:"schedule_enabled"`
	ScheduleInterval time.Duration `mapstructure:"schedule_interval"`
	// Pace optionally overrides the inter-unit delay for specific engines,
	// e.g. so360: {min_seconds: 60, max_seconds: 180}. A random interval in
	// this range is applied between jobs units instead of the engine's fixed
	// token-bucket pace. Empty = use the engine's own rate limiter.
	Pace map[string]EnginePaceConfig `mapstructure:"pace"`
}

// EnginePaceConfig is an inclusive [min,max] random delay in seconds.
type EnginePaceConfig struct {
	MinSeconds int `mapstructure:"min_seconds"`
	MaxSeconds int `mapstructure:"max_seconds"`
	Chunk      int `mapstructure:"chunk"`     // Maximum URLs per round when this engine is selected.
	ChunkMin   int `mapstructure:"chunk_min"` // Minimum; defaults to Chunk.
}

type ResilienceConfig struct {
	MaxRetries            int  `mapstructure:"max_retries"`
	AllowEndpointFallback bool `mapstructure:"allow_endpoint_fallback"`
}

type CircuitBreakerConfig struct {
	Failures        int `mapstructure:"failures"`
	RecoverySeconds int `mapstructure:"recovery_seconds"`
	Successes       int `mapstructure:"successes"`
}

type CORSConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	AllowOrigins string `mapstructure:"allow_origins"`
	AllowMethods string `mapstructure:"allow_methods"`
	AllowHeaders string `mapstructure:"allow_headers"`
	MaxAge       int    `mapstructure:"max_age"`
}

var (
	config                 = Config{}
	resolvedConfigFilePath string
)

var flagToConfigKey = map[string]string{
	"host":                    "server.host",
	"port":                    "server.port",
	"timeout":                 "app.timeout",
	"config":                  "server.config_path",
	"browser-path":            "app.browser_path",
	"profiles-json":           "app.profiles",
	"verbose":                 "server.verbose",
	"debug":                   "server.debug",
	"quiet":                   "server.quiet",
	"head":                    "app.head",
	"leakless":                "app.leakless",
	"raw":                     "server.raw_requests",
	"leave":                   "app.leave_head",
	"proxy":                   "proxies.global",
	"debug-endpoints":         "app.debug_endpoints",
	"insecure":                "server.insecure",
	"cache_ttl":               "cache.ttl_seconds",
	"cache_max_size":          "cache.max_size",
	"max_retries":             "resilience.max_retries",
	"allow_endpoint_fallback": "resilience.allow_endpoint_fallback",
	"cb_failures":             "circuit_breaker.failures",
	"cb_recovery":             "circuit_breaker.recovery_seconds",
	"cb_successes":            "circuit_breaker.successes",
	"log_format":              "app.log_format",
}

var RootCmd = &cobra.Command{
	Use:          "web2api",
	Short:        "Web2API",
	Long:         `Get [Baidu, Sogou, 360, Bing] search engine results via API or CLI.`,
	Version:      version,
	SilenceUsage: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		err := initializeConfig(cmd)
		if err != nil {
			return err
		}
		if err := browserprofile.LoadProfilesFromJSON(config.App.ProfilesJSON); err != nil {
			return fmt.Errorf("load app.profiles: %w", err)
		}

		logFormat, err := core.NormalizeLogFormat(config.App.LogFormat)
		if err != nil {
			return err
		}
		config.App.LogFormat = logFormat

		// One-shot CLI commands default to quiet so stdout is payload-only.
		// Server mode keeps request logs unless server.quiet is set.
		quiet := config.Server.IsQuiet
		if commandDefaultsToQuiet(cmd) && !cmd.Flags().Changed("quiet") {
			quiet = true
		}
		config.Server.IsQuiet = quiet

		level, override, err := logLevelOverride(cmd.Flags(), config.App.LogLevel)
		if err != nil {
			return err
		}
		core.InitLoggerWithRetention(config.Server.IsVerbose, config.Server.IsDebug, quiet, config.App.SaveLog, config.App.LogFormat, config.App.LogMaxMB, config.App.LogBackups, config.App.LogRetentionDays)
		if override {
			logrus.SetLevel(level)
		}
		logrus.WithField("config", sanitizedConfigForLog(config)).Debug("Final config")
		return nil
	},
}

// Explicit verbosity flags override app.log_level from env or config.
func logLevelOverride(flags *pflag.FlagSet, raw string) (logrus.Level, bool, error) {
	typed := flags.Changed("quiet") || flags.Changed("verbose") || flags.Changed("debug")
	raw = strings.TrimSpace(raw)
	if raw == "" || (typed && !flags.Changed("log_level")) {
		return 0, false, nil
	}
	level, err := logrus.ParseLevel(raw)
	if err != nil || level < logrus.ErrorLevel {
		return 0, false, fmt.Errorf("invalid log level %q: expected error, warn, info, debug or trace", raw)
	}
	return level, true, nil
}

func commandDefaultsToQuiet(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Name() != serveCMD.Name()
}

func sanitizedConfigForLog(cfg Config) map[string]interface{} {
	return map[string]interface{}{
		"server": cfg.Server,
		"app": map[string]interface{}{
			"timeout":            cfg.App.Timeout,
			"browser_path":       cfg.App.BrowserPath != "",
			"profiles":           cfg.App.ProfilesJSON != "",
			"head":               cfg.App.IsBrowserHead,
			"leave_head":         cfg.App.IsLeaveHead,
			"leakless":           cfg.App.IsLeakless,
			"block_resources":    cfg.App.BlockResources,
			"block_trackers":     cfg.App.BlockTrackers,
			"debug_endpoints":    cfg.App.DebugEndpoints,
			"log_format":         cfg.App.LogFormat,
			"log_level":          cfg.App.LogLevel,
			"save_log":           cfg.App.SaveLog,
			"log_max_mb":         cfg.App.LogMaxMB,
			"log_backups":        cfg.App.LogBackups,
			"log_retention_days": cfg.App.LogRetentionDays,
			"max_processes":      cfg.App.MaxProcesses,
			"idle_ttl":           cfg.App.IdleTTL.String(),
		},
		"proxies": map[string]interface{}{
			"global":                  maskedProxyForLog(cfg.Proxies.Global),
			"entries":                 len(cfg.Proxies.Entries),
			"allow_request_proxy_url": cfg.Proxies.AllowRequestProxyURL,
			"health":                  cfg.Proxies.Health,
			"lanes":                   cfg.Proxies.Lanes,
		},
		"cache":           cfg.Cache,
		"resilience":      cfg.Resilience,
		"circuit_breaker": cfg.CircuitBreaker,
		"cors":            cfg.CORS,
		"baidu":           cfg.BaiduConfig,
		"bing":            cfg.BingConfig,
		"sogou":           cfg.SogouConfig,
		"so360":           cfg.So360Config,
		"platform": map[string]interface{}{
			"enabled":              cfg.Platform.Enabled,
			"data_dir":             cfg.Platform.DataDir,
			"admin_username":       cfg.Platform.AdminUsername,
			"admin_password_set":   strings.TrimSpace(cfg.Platform.AdminPassword) != "",
			"jwt_expire_hours":     cfg.Platform.JWTExpireHours,
			"usage_retention_days": cfg.Platform.UsageRetentionDays,
		},
		"stability": cfg.Stability,
		"security":  cfg.Security,
	}
}

func maskedProxyForLog(proxyURL string) string {
	if strings.TrimSpace(proxyURL) == "" {
		return ""
	}
	return core.MaskProxyURL(proxyURL)
}

// Bind each cobra flag to its associated viper configuration (config file and environment variable)
func bindFlags(cmd *cobra.Command, vpr *viper.Viper) {
	cmd.Flags().VisitAll(func(flg *pflag.Flag) {
		if isLocalProbeFlag(cmd, flg) {
			return // Probe arguments belong to the local command, outside service configuration.
		}
		configName, ok := flagToConfigKey[flg.Name]
		if !ok {
			configName = "app." + flg.Name
		}

		if err := vpr.BindPFlag(configName, flg); err != nil {
			logrus.WithError(err).Error(fmt.Sprintf("Unable to bind flag %s: %v", flg.Name, err))
		}

		if flg.Changed {
			val, err := parseFlagValue(flg)
			if err != nil {
				logrus.WithError(err).Error(fmt.Sprintf("Unable to parse flag %s: %v", flg.Name, err))
				return
			}
			vpr.Set(configName, val)
		}
	})
}

// isLocalProbeFlag reports whether flg is a per-invocation argument of a
// one-shot command that never reads it back from the service config. Binding
// such flags into viper leaks them into AllKeys() as unknown "app.*" keys: the
// startup report then warns on every invocation, and WEB2API_STRICT_CONFIG=1
// makes the command fail before it can run (search's limit/lang/region/...
// options all read their flag variables directly).
func isLocalProbeFlag(cmd *cobra.Command, flg *pflag.Flag) bool {
	switch cmd.Name() {
	case "fingerprint-check", "search":
		return cmd.LocalNonPersistentFlags().Lookup(flg.Name) == flg
	default:
		return false
	}
}

func parseFlagValue(flg *pflag.Flag) (interface{}, error) {
	switch flg.Value.Type() {
	case "string":
		return flg.Value.String(), nil
	case "bool":
		return strconv.ParseBool(flg.Value.String())
	case "int":
		return strconv.Atoi(flg.Value.String())
	default:
		return flg.Value.String(), nil
	}
}

// Initialize Viper
func initializeConfig(cmd *cobra.Command) error {
	resolvedConfigFilePath = ""
	v := viper.New()
	setConfigDefaults(v)

	explicitConfigPath := strings.TrimSpace(cmd.Flag("config").Value.String())
	if explicitConfigPath == "" {
		explicitConfigPath = strings.TrimSpace(os.Getenv(envPrefix + "_SERVER_CONFIG_PATH"))
	}

	if explicitConfigPath != "" {
		v.SetConfigFile(explicitConfigPath)
	} else {
		// Base name of the config file, without the file extension
		v.SetConfigName(defaultConfigFilename)
		v.AddConfigPath(".")
	}

	// 1. Config file (lowest priority). Return an error if we cannot parse the config file.
	err := v.ReadInConfig()
	if err != nil {
		if explicitConfigPath != "" {
			return fmt.Errorf("cannot read config %q: %w", explicitConfigPath, err)
		}
		// No ./config.* is normal for go install and release binaries, defaults apply.
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return fmt.Errorf("cannot read config: %w", err)
		}
	}
	if used := strings.TrimSpace(v.ConfigFileUsed()); used != "" {
		resolvedConfigFilePath = used
	}

	// 2. Environment variables (medium priority). Bind environment variables to their equivalent keys with underscores
	for _, key := range v.AllKeys() {
		envKey := envPrefix + "_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
		err := v.BindEnv(key, envKey)
		if err != nil {
			logrus.WithError(err).Error(fmt.Sprintf("Unable to bind ENV value: %v", err))
		}
	}

	// 3. Command flags (highest priority). Bind the current command's flags to viper
	bindFlags(cmd, v)

	// Keep compatibility with historical typo in local configs. Runs after all
	// sources are merged so CLI flags and env vars take precedence over the typo key.
	if v.IsSet("app.block_resorces") && !v.IsSet("app.block_resources") {
		v.Set("app.block_resources", v.Get("app.block_resorces"))
		logrus.Warn(`config key "app.block_resorces" is deprecated, use "app.block_resources"`)
	}

	if err := validateRemovedConfigPaths(v); err != nil {
		return err
	}

	// S4-GAP 运维: startup config validation — unknown keys silently fall to
	// defaults, so list them loudly; WEB2API_STRICT_CONFIG=1 makes it fatal.
	if err := validateUnknownConfigKeys(v); err != nil {
		return err
	}

	// Dump Viper values to config struct
	if err := validateEngineProxyTags(v); err != nil {
		return err
	}

	err = v.Unmarshal(&config)
	if err != nil {
		return fmt.Errorf("cannot unmarshall config: %v", err)
	}

	if _, err := core.ParseBlockedResourceTypes(config.App.BlockResources); err != nil {
		return fmt.Errorf("invalid app.block_resources: %w", err)
	}

	config.Proxies, err = core.NormalizeProxiesConfig(config.Proxies)
	if err != nil {
		return fmt.Errorf("invalid proxies config: %w", err)
	}

	return nil
}

func validateEngineProxyTags(v *viper.Viper) error {
	for _, engineName := range []string{"baidu", "bing", "sogou", "so360"} {
		key := engineName + ".proxy"
		if !v.IsSet(key) {
			continue
		}

		raw := v.Get(key)
		tag, ok := raw.(string)
		if !ok {
			return fmt.Errorf("invalid %s.proxy config: proxy must be a string tag", engineName)
		}

		if _, err := core.NormalizeProxyTag(tag); err != nil {
			return fmt.Errorf("invalid %s.proxy config: %w", engineName, err)
		}
	}

	return nil
}

// knownConfigKeys enumerates every config key this build understands
// (S4-GAP 运维: 启动配置校验). Anything outside the set is drift — it falls
// to the built-in default silently, which is exactly the class of typo the
// startup report exists to catch. app.block_resorces stays in the set: the
// dedicated deprecation path above already warns for it.
var knownConfigKeys = map[string]bool{
	"server.host": true, "server.port": true, "server.config_path": true,
	"server.debug": true, "server.verbose": true, "server.quiet": true,
	"server.raw_requests": true, "server.insecure": true,

	"app.timeout": true, "app.browser_path": true, "app.profiles": true,
	// cobra injects --help/--version flags that bindFlags maps into app::*;
	// they are not config drift.
	"app.help": true, "app.version": true,
	// admin-backup / admin-restore / admin-reset CLI flags (not file-config
	// keys; bindFlags maps them into app.* the same way).
	"app.out": true, "app.in": true, "app.backup-current": true,
	"app.full": true, "app.config-out": true, "app.preserve-in": true,
	"app.data-dir": true, "app.password": true, "app.username": true,
	"app.head": true, "app.leave_head": true, "app.leakless": true,
	"app.block_resources": true, "app.block_resorces": true, "app.block_trackers": true,
	"app.debug_endpoints": true, "app.log_format": true, "app.log_level": true,
	"app.save_log": true, "app.log_max_mb": true, "app.log_backups": true,
	"app.log_retention_days": true,
	"app.max_processes":      true, "app.idle_ttl": true,
	"app.max_concurrent_requests": true,

	"proxies.global": true, "proxies.entries": true,
	"proxies.allow_request_proxy_url":  true,
	"proxies.health.failure_threshold": true,
	"proxies.lanes.enabled":            true, "proxies.lanes.max_lanes": true,
	"proxies.lanes.drop_cookies_on_challenge": true,

	"cache.ttl_seconds": true, "cache.max_size": true,
	"cache.index_check_ttl_seconds": true,

	"index_jobs.enabled": true, "index_jobs.dir": true,
	"index_jobs.max_urls": true, "index_jobs.max_queued_urls": true,
	"index_jobs.max_queued_url_bytes": true, "index_jobs.chunk": true,
	"index_jobs.max_unit_retries": true,
	"index_jobs.retention_days":   true,
	"index_jobs.schedule_enabled": true, "index_jobs.schedule_interval": true,
	"index_jobs.pace": true,

	"resilience.max_retries": true, "resilience.allow_endpoint_fallback": true,
	"circuit_breaker.failures": true, "circuit_breaker.recovery_seconds": true,
	"circuit_breaker.successes": true,

	"cors.enabled": true, "cors.allow_origins": true, "cors.allow_methods": true,
	"cors.allow_headers": true, "cors.max_age": true,

	"platform.enabled": true, "platform.data_dir": true,
	"platform.admin_username": true, "platform.admin_password": true,
	"platform.jwt_expire_hours": true, "platform.usage_retention_days": true,

	"stability.engine_cooldown.steps_minutes":       true,
	"stability.engine_cooldown.reset_after_minutes": true,
	"stability.engine_cooldown.per_engine":          true,
	"stability.index_check.max_retries":             true,

	"security.admin_rate_per_minute": true, "security.admin_rate_per_ip": true,
	"security.api_rate_per_minute": true, "security.unauth_rate_per_minute": true,
	"security.data_plane_auth": true, "security.trust_proxy_headers": true,
	"security.trusted_proxies":     true,
	"security.mcp_allowed_origins": true, "security.metrics_token": true,
	"security.login_lockout.fails": true, "security.login_lockout.minutes": true,
	"security.password_policy.min_length": true, "security.password_policy.min_classes": true,
	"security.blacklist": true,

	"bing.search_box": true,
}

func init() {
	// Engine option keys (core.SearchEngineOptions) + the disabled switch are
	// valid under every engine node.
	for _, engine := range []string{"baidu", "bing", "sogou", "so360"} {
		for _, opt := range []string{
			"rate_requests", "rate_seconds", "rate_burst", "selector_timeout",
			"profile", "proxy", "disabled",
			"index_title_probe", "cookie_rotate_every", "homepage_warm_on_rotate",
		} {
			knownConfigKeys[engine+"."+opt] = true
		}
	}
}

// validateUnknownConfigKeys warns about (or, with WEB2API_STRICT_CONFIG=1,
// rejects) config keys this build does not know — they otherwise fall to
// built-in defaults with no feedback.
func validateUnknownConfigKeys(v *viper.Viper) error {
	var unknown []string
	for _, key := range v.AllKeys() {
		if knownConfigKeys[key] {
			continue
		}
		// Per-engine cooldown overrides are an open map: every
		// stability.engine_cooldown.per_engine.<engine>.* key is valid.
		if strings.HasPrefix(key, "stability.engine_cooldown.per_engine.") {
			continue
		}
		// index_jobs.pace.<engine>.{min_seconds,max_seconds} is an open map:
		// callers may pace any engine, not just the default so360.
		if strings.HasPrefix(key, "index_jobs.pace.") {
			continue
		}
		unknown = append(unknown, key)
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	summary := fmt.Sprintf("未知配置键(已按内置默认值处理): %s — 请核对拼写,完整键表见 docs/CONFIGURATION.md", strings.Join(unknown, ", "))
	strict := strings.TrimSpace(os.Getenv("WEB2API_STRICT_CONFIG"))
	if strict == "1" || strings.EqualFold(strict, "true") {
		return fmt.Errorf("WEB2API_STRICT_CONFIG: %s", summary)
	}
	logrus.Warn(summary)
	return nil
}

func validateRemovedConfigPaths(v *viper.Viper) error {
	// Compatibility: the delisted 2captcha solver keys only produce a clear
	// warning. Existing deployments upgrade in place and must keep booting —
	// requiring every operator to hand-edit config.yaml is a breaking change.
	// The keys are ignored; captcha handling stays the built-in gate +
	// dual-channel fallback (no engine ever invoked the solver).
	for _, key := range []string{
		"captcha.solver_enabled", "2captcha.apikey",
		"baidu.captcha", "bing.captcha", "sogou.captcha", "so360.captcha",
	} {
		if v.IsSet(key) {
			logrus.Warnf("config key %q is ignored: the 2captcha solver was removed (no engine ever invoked it); captcha handling is the built-in gate + dual-channel fallback", key)
		}
	}

	legacyKeys := map[string]string{
		"app.proxy":                    "use proxies.global or proxies.entries with per-engine proxy tags instead",
		"proxy_pool":                   "use proxies.entries and proxies.health.failure_threshold instead",
		"proxy_pool.urls":              "use proxies.entries instead",
		"proxy_pool.failure_threshold": "use proxies.health.failure_threshold instead",
		"app.host":                     "move to server.host",
		"app.port":                     "move to server.port",
		"app.debug":                    "move to server.debug",
		"app.verbose":                  "move to server.verbose",
		"app.raw_requests":             "move to server.raw_requests",
		"app.insecure":                 "move to server.insecure",
		"proxies.defaults":             "use proxies.global or per-engine proxy tags instead",
		"proxies.defaults.mode":        "use proxies.global or per-engine proxy tags instead",
		"proxies.defaults.tag":         "use per-engine proxy tags on each engine instead",
		"baidu.proxy.mode":             "use baidu.proxy: <tag> or omit it for direct mode",
		"baidu.proxy.tag":              "use baidu.proxy: <tag>",
		"bing.proxy.mode":              "use bing.proxy: <tag> or omit it for direct mode",
		"bing.proxy.tag":               "use bing.proxy: <tag>",
	}

	for key, hint := range legacyKeys {
		if v.IsSet(key) {
			return fmt.Errorf("config key %q is removed in proxy v2: %s", key, hint)
		}
	}
	return nil
}

func setConfigDefaults(v *viper.Viper) {
	v.SetDefault("server.host", "127.0.0.1")
	v.SetDefault("server.port", 7070)
	v.SetDefault("server.debug", false)
	v.SetDefault("server.verbose", false)
	v.SetDefault("server.quiet", false)
	v.SetDefault("server.raw_requests", false)
	v.SetDefault("server.insecure", false)
	v.SetDefault("app.log_format", "")
	v.SetDefault("app.log_level", "")
	v.SetDefault("app.save_log", true)
	// S4-GAP 日志轮转: serve-mode ./logs.txt size rolling (0 = off).
	v.SetDefault("app.log_max_mb", 10)
	v.SetDefault("app.log_backups", 5)
	v.SetDefault("app.log_retention_days", 30)

	v.SetDefault("app.timeout", 30)
	v.SetDefault("app.browser_path", "")
	v.SetDefault("app.profiles", "")
	v.SetDefault("app.head", false)
	v.SetDefault("app.leave_head", false)
	v.SetDefault("app.leakless", false)
	v.SetDefault("app.block_resources", "")
	v.SetDefault("app.block_trackers", false)
	v.SetDefault("app.debug_endpoints", false)
	v.SetDefault("app.max_processes", 4)
	v.SetDefault("app.idle_ttl", "10m")
	v.SetDefault("app.max_concurrent_requests", 0)

	v.SetDefault("proxies.entries", []interface{}{})
	v.SetDefault("proxies.global", "")
	v.SetDefault("proxies.allow_request_proxy_url", false)
	v.SetDefault("proxies.health.failure_threshold", core.DefaultProxyFailureThreshold)
	v.SetDefault("proxies.lanes.enabled", true)
	v.SetDefault("proxies.lanes.max_lanes", core.DefaultProxyLaneMaxLanes)
	v.SetDefault("proxies.lanes.drop_cookies_on_challenge", true)

	v.SetDefault("cache.ttl_seconds", 300)
	v.SetDefault("cache.max_size", 1000)
	// S4-GAP 性能项(a): index/check 响应缓存,默认 0 = off(保持每次真实打引擎).
	v.SetDefault("cache.index_check_ttl_seconds", 0)
	// Keep stage2 defaults stable even when config file is absent.
	v.SetDefault("resilience.max_retries", 3)
	v.SetDefault("resilience.allow_endpoint_fallback", false)
	v.SetDefault("circuit_breaker.failures", 5)
	v.SetDefault("circuit_breaker.recovery_seconds", 60)
	v.SetDefault("circuit_breaker.successes", 2)
	v.SetDefault("cors.enabled", true)
	v.SetDefault("cors.allow_origins", "*")
	v.SetDefault("cors.allow_methods", "GET, POST, OPTIONS")
	v.SetDefault("cors.allow_headers", core.DefaultCORSAllowHeaders)
	v.SetDefault("cors.max_age", 86400)
	// Platform (收录查询平台) defaults mirror platform.DefaultPlatformConfig.
	v.SetDefault("platform.enabled", true)
	v.SetDefault("platform.data_dir", "./data")
	v.SetDefault("platform.admin_username", "admin")
	v.SetDefault("platform.admin_password", "admin123")
	v.SetDefault("platform.jwt_expire_hours", 24)
	v.SetDefault("platform.usage_retention_days", 30)
	// Stability (契约 A: 引擎冷却状态机) defaults mirror core.DefaultStabilityConfig.
	v.SetDefault("stability.engine_cooldown.steps_minutes", []int{10, 30, 120})
	v.SetDefault("stability.engine_cooldown.reset_after_minutes", 240)
	// 百度实测: 单次验证码停 ~2 分钟 + 清 Cookie 即可恢复，首档 10 分钟把吞吐打崩；
	// 其余引擎沿用 10/30/120 的惩罚性默认。
	v.SetDefault("stability.engine_cooldown.per_engine", map[string]interface{}{
		"baidu": map[string]interface{}{"steps_minutes": []int{2, 10, 30}},
	})
	v.SetDefault("stability.index_check.max_retries", 1)
	// 批量收录任务: 一次可提交整张表，服务端按引擎节奏排队跑完。
	v.SetDefault("index_jobs.enabled", true)
	v.SetDefault("index_jobs.dir", "")
	v.SetDefault("index_jobs.max_urls", 5000)
	v.SetDefault("index_jobs.max_queued_urls", 20000)
	v.SetDefault("index_jobs.max_queued_url_bytes", 33554432)
	v.SetDefault("index_jobs.chunk", 1)
	v.SetDefault("index_jobs.max_unit_retries", 6)
	v.SetDefault("index_jobs.retention_days", 0)
	v.SetDefault("index_jobs.schedule_enabled", false)
	v.SetDefault("index_jobs.schedule_interval", "1h")
	v.SetDefault("index_jobs.pace", map[string]any{})
	// 收录查询的节奏与判定策略（见 docs/CONFIGURATION.md）：
	// 标题探测消除 URL 短语漏判，Cookie 每 8 次轮换把验证码触发压到 ~1/130。
	v.SetDefault("baidu.index_title_probe", true)
	v.SetDefault("baidu.cookie_rotate_every", 8)
	v.SetDefault("baidu.homepage_warm_on_rotate", true)
	// Sogou is stricter than Baidu: rotate the session after every navigation
	// and warm the homepage so a cold client does not enter antispider.
	v.SetDefault("sogou.cookie_rotate_every", 1)
	v.SetDefault("sogou.homepage_warm_on_rotate", true)
	// 360/必应已有实测安全节奏，会话轮换保留为可配置项但默认关闭；
	// 出口 IP 被标记时可按需设为 8/true。
	v.SetDefault("so360.cookie_rotate_every", 0)
	v.SetDefault("so360.homepage_warm_on_rotate", false)
	v.SetDefault("bing.cookie_rotate_every", 0)
	v.SetDefault("bing.homepage_warm_on_rotate", false)
	// Security (契约 B + S4) defaults mirror platform helpers, except the
	// serve command deliberately requires auth on the dedicated data plane.
	v.SetDefault("security.admin_rate_per_minute", 60)
	v.SetDefault("security.admin_rate_per_ip", 30)
	v.SetDefault("security.api_rate_per_minute", 120)
	v.SetDefault("security.unauth_rate_per_minute", 30)
	// 出厂安全姿态: 数据面(/{engine}/search、/stats/*)默认要求 X-API-Key。
	// 曾经这里是 false, 与 config.yaml 的注释(「默认翻转: true」)和文档相反 ——
	// 用最小配置或 `web2api serve` 裸启的部署会把检索端点匿名开放。既有部署若
	// 依赖匿名访问, 需显式设置 security.data_plane_auth: false。
	v.SetDefault("security.data_plane_auth", true)
	v.SetDefault("security.trust_proxy_headers", false)
	v.SetDefault("security.trusted_proxies", []string{"127.0.0.1/32", "::1/128"})
	v.SetDefault("security.mcp_allowed_origins", []string{})
	v.SetDefault("security.metrics_token", "")
	v.SetDefault("security.login_lockout.fails", 5)
	v.SetDefault("security.login_lockout.minutes", 15)
	v.SetDefault("security.password_policy.min_length", 8)
	v.SetDefault("security.password_policy.min_classes", 0)
	v.SetDefault("security.blacklist", []string{})
	for _, s := range engineSpecs() {
		// A default makes WEB2API_<ENGINE>_DISABLED bindable without a config entry.
		v.SetDefault(s.name+".disabled", false)
	}
	v.SetDefault("bing.search_box", true)
}

func init() {
	RootCmd.PersistentFlags().IntVarP(&config.Server.Port, "port", "p", 7070, "Port number to run server")
	RootCmd.PersistentFlags().StringVarP(&config.Server.Host, "host", "a", "127.0.0.1", "Host address to run server")
	RootCmd.PersistentFlags().IntVarP(&config.App.Timeout, "timeout", "t", 30, "Timeout to fail request")
	RootCmd.PersistentFlags().StringVarP(&config.Server.ConfigPath, "config", "c", "", "Configuration file path")
	RootCmd.PersistentFlags().StringVarP(&config.App.BrowserPath, "browser-path", "", "", "Custom browser binary path (Chrome/Chromium/Edge/Brave..)")
	RootCmd.PersistentFlags().StringVar(&config.App.ProfilesJSON, "profiles", "", "Path to browser profile catalog JSON")
	RootCmd.PersistentFlags().BoolVarP(&config.Server.IsVerbose, "verbose", "v", false, "Use verbose output")
	RootCmd.PersistentFlags().BoolVarP(&config.Server.IsDebug, "debug", "d", false, "Use debug output. Disable headless browser")
	RootCmd.PersistentFlags().BoolVarP(&config.Server.IsQuiet, "quiet", "q", false, "Suppress info logs on stderr (default for CLI commands)")
	RootCmd.PersistentFlags().BoolVarP(&config.App.IsBrowserHead, "head", "", false, "Enable browser UI")
	RootCmd.PersistentFlags().BoolVarP(&config.App.IsLeakless, "leakless", "l", false, "Use leakless mode to ensure browser instances are closed after search")
	RootCmd.PersistentFlags().BoolVarP(&config.Server.IsRawRequests, "raw", "r", false, "Disable browser usage, use HTTP requests")
	RootCmd.PersistentFlags().BoolVarP(&config.App.IsLeaveHead, "leave", "", false, "Leave browser and tabs opened after search is made")
	RootCmd.PersistentFlags().StringVarP(&config.Proxies.Global, "proxy", "x", "", "Force a single proxy for all engines (same as proxies.global)")
	RootCmd.PersistentFlags().BoolVar(&config.App.DebugEndpoints, "debug-endpoints", false, "Deprecated: use the local fingerprint-check command")
	RootCmd.PersistentFlags().BoolVarP(&config.Server.Insecure, "insecure", "k", false, "Allow insecure TLS connections")
	RootCmd.PersistentFlags().IntVar(&config.Cache.TTLSeconds, "cache_ttl", 300, "Cache TTL in seconds (0 to disable)")
	RootCmd.PersistentFlags().IntVar(&config.Cache.MaxSize, "cache_max_size", 1000, "Maximum number of cached responses")
	RootCmd.PersistentFlags().IntVar(&config.Resilience.MaxRetries, "max_retries", 3, "Max retry attempts per search engine (0 to disable)")
	RootCmd.PersistentFlags().BoolVar(&config.Resilience.AllowEndpointFallback, "allow_endpoint_fallback", false, "Allow dedicated endpoints to fallback to other engines")
	RootCmd.PersistentFlags().IntVar(&config.CircuitBreaker.Failures, "cb_failures", 5, "Consecutive failures before circuit breaker opens")
	RootCmd.PersistentFlags().IntVar(&config.CircuitBreaker.RecoverySeconds, "cb_recovery", 60, "Seconds before retrying an engine with open circuit")
	RootCmd.PersistentFlags().IntVar(&config.CircuitBreaker.Successes, "cb_successes", 2, "Consecutive successful half-open checks needed to close circuit")
	RootCmd.PersistentFlags().StringVar(&config.App.LogFormat, "log_format", "", "Log format: json or text (default: json in production, text in debug)")
	RootCmd.PersistentFlags().StringVar(&config.App.LogLevel, "log_level", "", "Log level: error, warn, info, debug or trace (default: warn for CLI, info for serve)")
	RootCmd.PersistentFlags().BoolVar(&config.App.SaveLog, "save_log", true, "Also write logs to ./logs.txt (serve mode); false keeps them on stderr only")
}
