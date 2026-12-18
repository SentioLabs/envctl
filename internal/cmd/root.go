// Package cmd implements the CLI commands for envctl.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"sync"
	"syscall"

	"github.com/sentiolabs/envctl/internal/cache"
	"github.com/sentiolabs/envctl/internal/config"
	"github.com/sentiolabs/envctl/internal/env"
	"github.com/sentiolabs/envctl/internal/runner"
	"github.com/sentiolabs/envctl/internal/secrets"
	"github.com/spf13/cobra"
)

var (
	// Persistent flags
	configFile string
	appName    string
	envName    string
	verbose    bool
	noCache    bool
	refresh    bool
	includeAll bool // Include all keys from primary secret (override config)

	rootCmd = &cobra.Command{
		Use:   "envctl",
		Short: "Secrets CLI for local development",
		Long: `envctl enables developers to use secrets backends (AWS Secrets Manager,
1Password) as the single source of truth for application secrets during
local development.

It provides a simple way to inject secrets into process environments or
generate .env files for Docker Compose workflows.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
)

// newSecretsClient is the factory used to create backend clients. Tests replace it.
var newSecretsClient = secrets.NewClient

func init() {
	rootCmd.PersistentFlags().StringVarP(&configFile, "config", "c", "", "config file path (default: .envctl.yaml)")
	rootCmd.PersistentFlags().StringVarP(&appName, "app", "a", "", "application name (default: from config)")
	rootCmd.PersistentFlags().StringVarP(&envName, "env", "e", "", "environment name (default: from config)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")
	rootCmd.PersistentFlags().BoolVar(&noCache, "no-cache", false, "bypass secret cache")
	rootCmd.PersistentFlags().BoolVar(&refresh, "refresh", false, "force refresh secrets and update cache")
	rootCmd.PersistentFlags().BoolVar(
		&includeAll, "include-all", false, "include all keys from primary secret (override config)",
	)

	// Register custom completions
	_ = rootCmd.RegisterFlagCompletionFunc("app", completeApplicationNames)
	_ = rootCmd.RegisterFlagCompletionFunc("env", completeEnvironmentNames)
}

// Execute runs the root command and exits with the resulting code. A
// *runner.ExitError from envctl run is turned into the child's exit code
// only here, after every deferred cleanup in the command has already run.
func Execute() {
	os.Exit(executeRoot())
}

// executeRoot runs the root command under a context that cancels on SIGINT or
// SIGTERM and maps the command error to a process exit code. Commands that
// read cmd.Context() get a live Done channel, so exec.Cmd inside them (the
// install pipeline behind self update) starts its cancellation watcher.
// envctl run keeps its own signal trap and hands the runner an uncancelled
// context, so a forwarded signal never becomes a SIGKILL.
//
//nolint:revive // CLI output to stderr always succeeds
func executeRoot() int {
	ctx, stop := signalContext()
	defer stop()

	err := rootCmd.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[*runner.ExitError](err); ok {
		return exitErr.Code
	}
	fmt.Fprintln(os.Stderr, "Error:", err)
	return 1
}

const (
	// signalExitBase is the shell convention for a process killed by a
	// signal: 128 plus the signal number.
	signalExitBase = 128
	// pendingSignals buffers the signal that cancels the context and the one
	// that forces the exit.
	pendingSignals = 2
)

// rootSignals is the channel signalContext armed, guarded because the
// command goroutine releases it while the handler goroutine reads it.
var (
	rootSignalsMu sync.Mutex
	rootSignals   chan os.Signal
)

// signalContext returns a context cancelled by the first SIGINT or SIGTERM.
// A second signal exits the process with 128 plus the signal number, the
// same status a shell reports for a process killed by that signal.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, pendingSignals)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	rootSignalsMu.Lock()
	rootSignals = sigs
	rootSignalsMu.Unlock()
	go func() {
		<-sigs
		cancel()
		s := <-sigs
		if n, ok := s.(syscall.Signal); ok {
			os.Exit(signalExitBase + int(n))
		}
		os.Exit(1)
	}()
	return ctx, func() { signal.Stop(sigs); cancel() }
}

// releaseRootSignals stops the root handler so the force exit in
// signalContext can never fire. A command that forwards signals to a child
// and waits for it calls this, because an os.Exit from the handler goroutine
// would skip that command's deferred cleanup. Calling it before anything is
// armed, or more than once, does nothing.
func releaseRootSignals() {
	rootSignalsMu.Lock()
	defer rootSignalsMu.Unlock()
	if rootSignals == nil {
		return
	}
	signal.Stop(rootSignals)
	rootSignals = nil
}

// heldRunSignals catches the signals envctl run forwards for the rest of the
// process. holdRunSignals arms it once.
var (
	heldRunSignalsOnce sync.Once
	heldRunSignals     chan os.Signal
)

// holdRunSignals keeps SIGINT, SIGTERM and SIGHUP caught until the process
// exits. envctl run removes its own trap when it returns, and a signal that
// arrived before os.Exit would then kill envctl and replace the child's exit
// code. Nothing reads the channel, so held signals are dropped. A caught
// signal reverts to the default in exec'd children, which signal.Ignore
// would not do.
func holdRunSignals() {
	heldRunSignalsOnce.Do(func() {
		heldRunSignals = make(chan os.Signal, 1)
		signal.Notify(heldRunSignals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	})
}

// commandContext returns the context cobra attached to cmd. It falls back to
// context.Background() because the tests call the RunE functions directly
// with commands that never went through Execute.
func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// verboseLog prints a message if verbose mode is enabled.
//
//nolint:revive // CLI output to stderr always succeeds
func verboseLog(format string, args ...any) {
	if verbose {
		fmt.Fprintf(os.Stderr, "[envctl] "+format+"\n", args...)
	}
}

// createSecretsClient creates a secrets client based on the configured backend.
func createSecretsClient(
	ctx context.Context, cfg *config.Config, envConfig *config.Environment,
) (secrets.Client, error) {
	var cacheManager *cache.Manager

	backend := cfg.ResolveBackend(envConfig)

	// Set up cache if enabled (and not bypassed)
	// Note: cache only applies to AWS backend currently
	if cfg.CacheEnabled() && !noCache && backend != config.Backend1Pass {
		cacheOpts := cache.Options{
			Enabled: true,
			TTL:     cfg.CacheTTL(),
			Backend: cache.BackendType(cfg.CacheBackend()),
		}
		// Use defaults if not set
		if cacheOpts.TTL == 0 {
			cacheOpts.TTL = cache.DefaultTTL
		}
		if cacheOpts.Backend == "" {
			cacheOpts.Backend = cache.BackendAuto
		}

		var err error
		cacheManager, err = cache.NewManager(cacheOpts)
		if err != nil {
			// Cache initialization failed, continue without cache
			verboseLog("Cache initialization failed: %v", err)
		} else if cacheManager.IsEnabled() {
			verboseLog("Using cache backend: %s", cacheManager.BackendName())
		}
	}

	verboseLog("Using secrets backend: %s", backend)

	if backend == config.BackendAWS {
		awsCfg := cfg.ResolveAWSConfig(envConfig)
		if awsCfg.Profile != "" {
			verboseLog("Using AWS profile: %s", awsCfg.Profile)
		}
	}

	return newSecretsClient(ctx, secrets.Options{
		Config:  cfg,
		Env:     envConfig,
		Cache:   cacheManager,
		NoCache: noCache,
		Refresh: refresh,
	})
}

// completeApplicationNames provides completion for application names from config.
func completeApplicationNames(
	cmd *cobra.Command,
	args []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	cfg := loadConfigForCompletion()
	if cfg == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	apps := make([]string, 0, len(cfg.Applications))
	for name := range cfg.Applications {
		apps = append(apps, name)
	}
	sort.Strings(apps)

	return apps, cobra.ShellCompDirectiveNoFileComp
}

// completeEnvironmentNames provides completion for environment names from config.
func completeEnvironmentNames(
	cmd *cobra.Command,
	args []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	cfg := loadConfigForCompletion()
	if cfg == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	envs := make([]string, 0)

	// Get environment names based on configuration mode
	switch {
	case cfg.HasApplications() && appName != "":
		// App specified - get envs from that app
		if app, ok := cfg.Applications[appName]; ok {
			for name := range app.Environments {
				envs = append(envs, name)
			}
		}
	case cfg.HasApplications():
		// Collect all unique env names from all applications
		envSet := make(map[string]struct{})
		for _, app := range cfg.Applications {
			for name := range app.Environments {
				envSet[name] = struct{}{}
			}
		}
		for name := range envSet {
			envs = append(envs, name)
		}
	default:
		// Legacy mode - use global environments
		for name := range cfg.Environments {
			envs = append(envs, name)
		}
	}

	sort.Strings(envs)
	return envs, cobra.ShellCompDirectiveNoFileComp
}

// loadConfigForCompletion loads the config file for shell completion.
func loadConfigForCompletion() *config.Config {
	configPath := configFile
	if configPath == "" {
		var err error
		configPath, err = config.FindConfig()
		if err != nil {
			return nil
		}
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return nil
	}
	return cfg
}

// resolveConfigPath returns the --config value or the nearest .envctl.yaml.
func resolveConfigPath() (string, error) {
	if configFile != "" {
		return configFile, nil
	}
	return config.FindConfig()
}

// resolveEnvironmentConfig resolves the environment config based on mode.
// Returns the environment config and, if in application mode, the application config.
func resolveEnvironmentConfig(cfg *config.Config) (*config.Environment, *config.Application, error) {
	return resolveEnvironmentConfigFor(cfg, appName)
}

// resolveEnvironmentConfigFor is resolveEnvironmentConfig for a named
// application instead of the --app flag. Legacy configs ignore application.
func resolveEnvironmentConfigFor(
	cfg *config.Config, application string,
) (*config.Environment, *config.Application, error) {
	if cfg.HasApplications() {
		env, app, err := cfg.GetApplicationEnvironment(application, envName)
		if err != nil {
			return nil, nil, err
		}
		return env, app, nil
	}
	// Legacy mode
	env, err := cfg.GetEnvironment(envName)
	if err != nil {
		return nil, nil, err
	}
	return env, nil, nil
}

// getIncludeAllOverride returns a pointer to the includeAll flag if it was explicitly set,
// or nil if the user didn't specify the flag (to use config default).
func getIncludeAllOverride(cmd *cobra.Command) *bool {
	if cmd.Flags().Changed("include-all") {
		return &includeAll
	}
	return nil
}

// buildOutput is what loadAndBuildFiles produces. Close files to remove the
// ephemeral run directory once the consuming process has exited.
type buildOutput struct {
	entries []env.Entry
	cfg     *config.Config
	files   *materialized
}

// loadAndBuildFiles loads config, creates a secrets client, resolves entries
// and file sinks, writes the sinks according to mode, and merges their path
// variables into the entries. Path variables land after mappings and never
// displace --set overrides.
func loadAndBuildFiles(
	ctx context.Context,
	cmd *cobra.Command,
	overrides map[string]string,
	mode sinkMode,
) (*buildOutput, error) {
	configPath, cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return buildApp(ctx, cmd, appBuild{
		cfg: cfg, configPath: configPath, application: appName, overrides: overrides, mode: mode,
	})
}

// loadConfig finds and parses the config the --config flag names.
func loadConfig() (string, *config.Config, error) {
	configPath, err := resolveConfigPath()
	if err != nil {
		return "", nil, err
	}
	verboseLog("Using config: %s", configPath)

	cfg, err := config.Load(configPath)
	if err != nil {
		return "", nil, err
	}
	return configPath, cfg, nil
}

// appBuild is one application's build inside an already loaded config.
type appBuild struct {
	cfg         *config.Config
	configPath  string
	application string
	overrides   map[string]string
	mode        sinkMode
	// memo is shared by every application built in one invocation. Nil
	// leaves every read going to the backend.
	memo *secrets.Memo
}

// buildApp resolves one application's entries and file sinks, writes the
// sinks according to mode, and merges their path variables into the entries.
func buildApp(ctx context.Context, cmd *cobra.Command, in appBuild) (*buildOutput, error) {
	cfg, configPath := in.cfg, in.configPath
	envConfig, app, err := resolveEnvironmentConfigFor(cfg, in.application)
	if err != nil {
		return nil, err
	}

	selectedEnv := envName
	if selectedEnv == "" {
		selectedEnv = cfg.DefaultEnvironment
	}
	verboseLog("Using environment: %s (secret: %s)", selectedEnv, envConfig.Secret())

	client, err := createSecretsClient(ctx, cfg, envConfig)
	if err != nil {
		return nil, err
	}
	client = in.memo.Wrap(client, secrets.Scope(cfg, envConfig))

	builder := env.NewBuilder(client, cfg, in.application, envName).
		WithIncludeAll(getIncludeAllOverride(cmd)).
		WithOptions(env.BuilderOptions{NoCache: noCache, Refresh: refresh, Memo: in.memo})

	result, err := builder.BuildWithFiles(ctx, in.overrides)
	if err != nil {
		return nil, err
	}

	files, err := materializeFiles(result.Files, cfg.ResolveFilesDirAs(app), filepath.Dir(configPath), in.mode)
	if err != nil {
		return nil, err
	}

	entries := mergeEntries(result.Entries, files.entries)
	verboseLog("Loaded %d environment variables", len(entries))

	return &buildOutput{entries: entries, cfg: cfg, files: files}, nil
}

// loadAndBuild keeps the historical signature for commands that print to
// stdout (env, export, get). Persistent sinks are written and their path
// variables included. Ephemeral sinks are skipped with a stderr warning
// because there is no process lifetime to bind them to.
func loadAndBuild(
	ctx context.Context,
	cmd *cobra.Command,
	overrides map[string]string,
) ([]env.Entry, *config.Config, error) {
	out, err := loadAndBuildFiles(ctx, cmd, overrides, sinkModePersistentOnly)
	if err != nil {
		return nil, nil, err
	}
	return out.entries, out.cfg, nil
}
