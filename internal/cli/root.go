// Package cli builds the worktree-cleanup command tree.
//
// Managed by go-conventions (references/cli.md owns the cobra and viper
// contract, references/logging.md the logger). Configuration precedence is
// flags, then WORKTREE_CLEANUP_* environment variables, then the config file,
// then defaults, and every value is read back through viper.
package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/jhoblitt/worktree-cleanup/internal/cleanup"
	"github.com/jhoblitt/worktree-cleanup/internal/version"
)

// Run executes the command tree against args and returns the first error.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := newRootCmd(stdin, stdout, stderr, wire)
	cmd.SetArgs(args)
	return cmd.ExecuteContext(ctx)
}

// newRootCmd builds the command. wire supplies the engine's collaborators;
// it is called only once a run has found its repositories.
func newRootCmd(stdin io.Reader, stdout, stderr io.Writer, wire func() deps) *cobra.Command {
	v := viper.New()
	cmd := &cobra.Command{
		Use:   "worktree-cleanup [flags] [repo ...]",
		Short: "Remove git worktrees whose GitHub PR or GitLab MR is merged or closed",
		Long: `Remove git worktrees whose GitHub PR or GitLab MR is merged or closed.

Scans the linked worktrees of each repository named as an argument or, with
none named, of each repository found by --root, which defaults to the
current directory, and prints one row per worktree saying what was done and
why. Without --prune nothing is changed.`,
		Args:          cobra.ArbitraryArgs,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return configure(cmd, v, stderr)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := readSettings(v)
			if err != nil {
				return err
			}
			return run(cmd.Context(), s, args, wire, cmd.OutOrStdout())
		},
	}
	cmd.SetIn(stdin)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)

	pf := cmd.PersistentFlags()
	pf.String("config", "", "config file to read after flags and environment")
	pf.String("log-level", "info", "log level: debug, info, warn, or error (WORKTREE_CLEANUP_LOG_LEVEL)")
	pf.String("log-format", "json", "log format: json or text (WORKTREE_CLEANUP_LOG_FORMAT)")

	f := cmd.Flags()
	f.Bool("prune", false,
		"remove the worktrees found removable; without it nothing is changed (WORKTREE_CLEANUP_PRUNE)")
	f.StringSlice("root", nil,
		"directory that, with each immediate subdirectory, is scanned for repositories when none are named; "+
			"repeatable; the current directory when unset (WORKTREE_CLEANUP_ROOT, space-separated)")
	f.Duration("min-idle", 24*time.Hour,
		"keep a worktree whose git state changed more recently than this (WORKTREE_CLEANUP_MIN_IDLE)")
	f.StringSlice("disposable", cleanup.DefaultDisposable,
		"gitignore-style patterns for the ignored files a removable worktree may hold; "+
			"replaces the default list (WORKTREE_CLEANUP_DISPOSABLE, space-separated)")
	f.Int("concurrency", 16,
		"worktrees decided at once, across all repositories (WORKTREE_CLEANUP_CONCURRENCY)")
	f.String("format", formatText, "row format on stdout: text or json (WORKTREE_CLEANUP_FORMAT)")

	return cmd
}

// configure binds the command's flags and the environment into v, reads the
// config file when one is named, and installs the default logger. It runs
// before every command, so a subcommand's own flags are bound as well.
func configure(cmd *cobra.Command, v *viper.Viper, stderr io.Writer) error {
	v.SetEnvPrefix("WORKTREE_CLEANUP")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	v.AutomaticEnv()
	if err := v.BindPFlags(cmd.Flags()); err != nil {
		return fmt.Errorf("binding flags: %w", err)
	}
	if cfg := v.GetString("config"); cfg != "" {
		v.SetConfigFile(cfg)
		if err := v.ReadInConfig(); err != nil {
			return fmt.Errorf("reading config %s: %w", cfg, err)
		}
	}
	return setupLogging(v, stderr)
}

func setupLogging(v *viper.Viper, w io.Writer) error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(v.GetString("log-level"))); err != nil {
		return fmt.Errorf("parsing log level: %w", err)
	}
	opts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	switch format := v.GetString("log-format"); format {
	case "json":
		handler = slog.NewJSONHandler(w, opts)
	case "text":
		handler = slog.NewTextHandler(w, opts)
	default:
		return fmt.Errorf("unknown log format %q", format)
	}
	slog.SetDefault(slog.New(handler))
	return nil
}

// settings are a run's validated configuration.
type settings struct {
	prune       bool
	roots       []string
	minIdle     time.Duration
	disposable  []string
	concurrency int
	format      string
}

// readSettings reads and validates the run's configuration from v.
//
// min-idle and concurrency are parsed from their string form rather than
// through GetDuration and GetInt, which turn a malformed environment or
// config value into zero; a zero min-idle would silently drop the guard for
// worktrees in active use.
func readSettings(v *viper.Viper) (settings, error) {
	minIdle, err := time.ParseDuration(v.GetString("min-idle"))
	if err != nil {
		return settings{}, fmt.Errorf("parsing --min-idle: %w", err)
	}
	if minIdle < 0 {
		return settings{}, fmt.Errorf("--min-idle must not be negative, got %s", minIdle)
	}
	concurrency, err := strconv.Atoi(v.GetString("concurrency"))
	if err != nil {
		return settings{}, fmt.Errorf("parsing --concurrency: %w", err)
	}
	if concurrency < 1 {
		return settings{}, fmt.Errorf("--concurrency must be at least 1, got %d", concurrency)
	}
	format := v.GetString("format")
	if format != formatText && format != formatJSON {
		return settings{}, fmt.Errorf("unknown --format %q: want text or json", format)
	}
	disposable := v.GetStringSlice("disposable")
	if err := cleanup.ValidateDisposable(disposable); err != nil {
		return settings{}, err
	}
	var roots []string
	for _, root := range v.GetStringSlice("root") {
		expanded, err := expandHome(root)
		if err != nil {
			return settings{}, err
		}
		roots = append(roots, expanded)
	}
	return settings{
		prune:       v.GetBool("prune"),
		roots:       roots,
		minIdle:     minIdle,
		disposable:  disposable,
		concurrency: concurrency,
		format:      format,
	}, nil
}

// expandHome replaces a leading "~" or "~/" with the home directory: a root
// from the environment or a config file never passed through a shell. A
// "~user" form is left alone.
func expandHome(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expanding root %s: %w", path, err)
	}
	return filepath.Join(home, rest), nil
}
