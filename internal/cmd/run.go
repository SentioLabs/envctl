// Package cmd implements the CLI commands for envctl.
// This file contains the run command for executing processes with injected secrets.
package cmd

import (
	"context"
	"fmt"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sentiolabs/envctl/internal/env"
	"github.com/sentiolabs/envctl/internal/runner"
	"github.com/spf13/cobra"
)

// keyValueParts is the expected number of parts when splitting KEY=VALUE strings.
const keyValueParts = 2

var (
	setFlags []string

	runCmd = &cobra.Command{
		Use:   "run [flags] -- command [args...]",
		Short: "Run a command with secrets injected as environment variables",
		Long: `Run executes a command with secrets from your configured backend injected
into its environment. This is the primary workflow for local development.

Secrets are fetched from your backend, merged with the current environment
(secrets take precedence), and the command is executed with the merged environment.

Sources with a file: block are written to a per-run directory (mode 0700,
files 0600 by default) and their paths exported through path_as. The
directory is removed when the command exits.

Example:
  envctl run -- go run ./cmd/server
  envctl run -- npm start
  envctl run -e staging -- make dev
  envctl run --set DEBUG=true -- ./app`,
		Args:               cobra.MinimumNArgs(1),
		RunE:               runRun,
		DisableFlagParsing: false,
	}
)

// init registers the run command with the root command.
func init() {
	runCmd.Flags().StringArrayVar(&setFlags, "set", nil, "Set or override an environment variable (KEY=VALUE)")
	rootCmd.AddCommand(runCmd)
}

// runRun executes a command with secrets injected into its environment.
// File sinks are written before the child starts and the ephemeral run
// directory is removed when runRun returns, on success, failure, or a
// forwarded signal. A non-zero child exit surfaces as *runner.ExitError,
// which Execute turns into the process exit code after this cleanup. A
// signal trap covers secret fetch and file materialization too, so a
// Ctrl-C before the child starts still runs the deferred cleanup.
func runRun(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Trap termination signals for the whole command so a Ctrl-C during
	// secret fetch or file materialization returns through the normal error
	// path and deferred cleanup runs. The runner forwards signals to the
	// child once it starts; it receives its own uncancelled context so a
	// forwarded signal never becomes a SIGKILL via exec.CommandContext.
	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	// Run forwards signals to the child and waits for it, so the root force
	// exit on a second Ctrl-C would skip the cleanup below and leave the run
	// directory, with its secret files, on disk. Release the root handler
	// only now that this command's own trap is registered, so no signal falls
	// back to the default disposition in between.
	holdRunSignals()
	releaseRootSignals()

	overrides := parseOverrides(setFlags)

	out, err := loadAndBuildFiles(sigCtx, cmd, overrides, sinkModeRun)
	if err != nil {
		return err
	}
	defer out.files.Close()

	if err := sigCtx.Err(); err != nil {
		return fmt.Errorf("interrupted before command start: %w", err)
	}

	r := runner.NewRunner(env.ToMap(out.entries))
	return r.Run(ctx, args)
}

// parseOverrides parses KEY=VALUE strings into a map.
func parseOverrides(flags []string) map[string]string {
	overrides := make(map[string]string)
	for _, flag := range flags {
		parts := strings.SplitN(flag, "=", keyValueParts)
		if len(parts) == keyValueParts {
			overrides[parts[0]] = parts[1]
		}
	}
	return overrides
}
