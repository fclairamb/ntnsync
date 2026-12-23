// Package cmd provides the CLI commands for notion-sync.
package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/v2"
	"github.com/urfave/cli/v3"

	"github.com/fclairamb/ntnsync/internal/apperrors"
	"github.com/fclairamb/ntnsync/internal/notion"
	"github.com/fclairamb/ntnsync/internal/queue"
	"github.com/fclairamb/ntnsync/internal/store"
	"github.com/fclairamb/ntnsync/internal/sync"
	"github.com/fclairamb/ntnsync/internal/version"
	"github.com/fclairamb/ntnsync/internal/webhook"
)

const (
	// Default ports.
	defaultWebhookPort = 8080

	// flagFolder is the shared flag name for folder filtering.
	flagFolder = "folder"
	// flagDryRun is the shared flag name for dry-run mode.
	flagDryRun = "dry-run"

	// flagCompact is the reindex flag that migrates the registry index to its
	// sharded layout.
	flagCompact = "compact"

	// cmdNameReindex is the reindex subcommand name, also used when reporting
	// that a backend cannot serve it.
	cmdNameReindex = "reindex"
	// cmdNameStatus is the status subcommand name.
	cmdNameStatus = "status"
)

var (
	// konfig is the global koanf instance.
	konfig = koanf.New(".")
)

// verboseFlag is the shared verbose flag for all commands.
var verboseFlag = &cli.BoolFlag{
	Name:  "verbose",
	Usage: "Enable verbose logging",
}

// LogFormat represents the log output format.
type LogFormat string

const (
	// LogFormatText is the human-readable text format (default).
	LogFormatText LogFormat = "text"
	// LogFormatJSON is the JSON-formatted structured logs.
	LogFormatJSON LogFormat = "json"
)

// getLogFormat returns the configured log format from NTN_LOG_FORMAT environment variable.
func getLogFormat() LogFormat {
	val := strings.ToLower(os.Getenv("NTN_LOG_FORMAT"))
	switch val {
	case "json":
		return LogFormatJSON
	case "text", "":
		return LogFormatText
	default:
		// Invalid format - will warn after logger is set up
		return LogFormatText
	}
}

// setupLogging configures the global logger based on the verbose flag and NTN_LOG_FORMAT.
func setupLogging(cmd *cli.Command) {
	level := slog.LevelInfo
	if cmd.Bool("verbose") {
		level = slog.LevelDebug
	}

	format := getLogFormat()
	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler
	switch format {
	case LogFormatJSON:
		handler = slog.NewJSONHandler(os.Stderr, opts)
	case LogFormatText:
		handler = slog.NewTextHandler(os.Stderr, opts)
	}

	slog.SetDefault(slog.New(handler))

	// Warn about invalid format after logger is set up
	envVal := strings.ToLower(os.Getenv("NTN_LOG_FORMAT"))
	if envVal != "" && envVal != "text" && envVal != "json" {
		slog.Warn("Invalid NTN_LOG_FORMAT value, using text format", "value", envVal)
	}

	if level == slog.LevelDebug {
		slog.Debug("Verbose logging enabled")
	}

	// Display storage mode
	cfg := store.LoadRemoteConfigFromEnv()
	mode := cfg.EffectiveStorageMode()
	storePath := resolveStorePath(cmd)
	switch mode {
	case store.StorageModeGitHub:
		slog.Info("storage mode", "mode", "github", "url", cfg.URL, "branch", cfg.Branch)
	case store.StorageModeRemote:
		slog.Info("storage mode", "mode", "remote", "url", cfg.URL, "dir", storePath)
	case store.StorageModeLocal, store.StorageModeAuto:
		slog.Info("storage mode", "mode", "local", "dir", storePath)
	}
}

// NewApp creates the CLI application.
func NewApp() *cli.Command {
	return &cli.Command{
		Name:    "notion-sync",
		Usage:   "Synchronize Notion content to a git repository using folder-based organization",
		Version: version.Version,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "token",
				Usage:   "Notion API token",
				Sources: cli.EnvVars("NOTION_TOKEN"),
			},
			&cli.StringFlag{
				Name:    "store-path",
				Usage:   "Path to the git repository",
				Aliases: []string{"s"},
				Value:   "notion",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, _ *cli.Command) (context.Context, error) {
			// Load environment variables with NTN_ prefix
			if err := konfig.Load(env.Provider(".", env.Opt{
				Prefix: "NTN_",
			}), nil); err != nil {
				return ctx, fmt.Errorf("load env: %w", err)
			}

			return ctx, nil
		},
		Commands: []*cli.Command{
			getCommand(),
			scanCommand(),
			pullCommand(),
			syncCommand(),
			listCommand(),
			statusCommand(),
			cleanupCommand(),
			reindexCommand(),
			remoteCommand(),
			serveCommand(),
		},
	}
}

// getCommand creates the get subcommand.
func getCommand() *cli.Command {
	return &cli.Command{
		Name:      "get",
		Usage:     "Fetch a single page and place it in the hierarchy based on its parents",
		ArgsUsage: "<page_id_or_url>",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    flagFolder,
				Aliases: []string{"f"},
				Usage:   "Folder name (optional, auto-detected from parent chain)",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			// Get page ID or URL from args
			if cmd.Args().Len() < 1 {
				return apperrors.ErrPageIDRequired
			}

			pageInput := cmd.Args().Get(0)
			folder := cmd.String(flagFolder)

			// Parse page ID from URL or raw ID
			pageID, err := notion.ParsePageIDOrURL(pageInput)
			if err != nil {
				return fmt.Errorf("invalid page ID or URL: %w", err)
			}

			// Setup client and store
			client, store, err := setupClientAndStore(cmd)
			if err != nil {
				return err
			}

			// Create crawler
			crawler := sync.NewCrawler(client, store, sync.WithCrawlerLogger(slog.Default()))

			// Get the page
			if err := crawler.GetPage(ctx, pageID, folder); err != nil {
				return fmt.Errorf("get page: %w", err)
			}

			slog.InfoContext(ctx, "page retrieved successfully", "page_id", pageID)

			return nil
		},
	}
}

// scanCommand creates the scan subcommand.
func scanCommand() *cli.Command {
	return &cli.Command{
		Name:      "scan",
		Usage:     "Re-scan a page to discover and queue all child pages",
		ArgsUsage: "<page_id_or_url>",
		Flags: []cli.Flag{
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			// Get page ID or URL from args
			if cmd.Args().Len() < 1 {
				return apperrors.ErrPageIDRequired
			}

			pageInput := cmd.Args().Get(0)

			// Parse page ID from URL or raw ID
			pageID, err := notion.ParsePageIDOrURL(pageInput)
			if err != nil {
				return fmt.Errorf("invalid page ID or URL: %w", err)
			}

			// Setup client and store
			client, store, err := setupClientAndStore(cmd)
			if err != nil {
				return err
			}

			// Create crawler
			crawler := sync.NewCrawler(client, store, sync.WithCrawlerLogger(slog.Default()))

			// Scan the page
			if err := crawler.ScanPage(ctx, pageID); err != nil {
				return fmt.Errorf("scan page: %w", err)
			}

			displayScanComplete()
			return nil
		},
	}
}

// pullCommand creates the pull subcommand.
func pullCommand() *cli.Command {
	return &cli.Command{
		Name:  "pull",
		Usage: "Fetch all pages changed since last pull and queue them for sync",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    flagFolder,
				Aliases: []string{"f"},
				Usage:   "Only pull changes for pages in specified folder",
			},
			&cli.DurationFlag{
				Name:    "since",
				Aliases: []string{"s"},
				Usage:   "Duration override (e.g., 24h, 7d) - overrides stored timestamp",
			},
			&cli.IntFlag{
				Name:    "max-pages",
				Aliases: []string{"n"},
				Usage:   "Maximum number of pages to queue (0 = unlimited)",
			},
			&cli.BoolFlag{
				Name:  "all",
				Usage: "Include pages not yet tracked (discover new pages)",
			},
			&cli.BoolFlag{
				Name:  flagDryRun,
				Usage: "Preview changes without modifying anything",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			folder := cmd.String(flagFolder)
			since := cmd.Duration("since")
			maxPages := cmd.Int("max-pages")
			all := cmd.Bool("all")
			dryRun := cmd.Bool(flagDryRun)
			verbose := cmd.Bool("verbose")

			// Setup client and store
			client, store, err := setupClientAndStore(cmd)
			if err != nil {
				return err
			}

			// Create crawler
			crawler := sync.NewCrawler(client, store, sync.WithCrawlerLogger(slog.Default()))

			// Reconcile root.md
			if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
				return fmt.Errorf("reconcile root.md: %w", reconcileErr)
			}

			// Execute pull
			result, err := crawler.Pull(ctx, sync.PullOptions{
				Folder:   folder,
				Since:    since,
				MaxPages: maxPages,
				All:      all,
				DryRun:   dryRun,
				Verbose:  verbose,
			})
			if err != nil {
				return fmt.Errorf("pull: %w", err)
			}

			// Display results
			displayPullResults(result, all, dryRun)

			return nil
		},
	}
}

// syncCommand creates the sync subcommand.
//
//nolint:funlen // CLI command with many flags
func syncCommand() *cli.Command {
	return &cli.Command{
		Name:  "sync",
		Usage: "Process the queue and sync all pages recursively",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    flagFolder,
				Aliases: []string{"f"},
				Usage:   "Only sync pages in specified folder",
			},
			&cli.IntFlag{
				Name:    "max-pages",
				Aliases: []string{"n"},
				Usage:   "Maximum number of pages to fetch (0 = unlimited)",
				Value:   0,
			},
			&cli.IntFlag{
				Name:    "max-files",
				Aliases: []string{"w"},
				Usage:   "Maximum number of markdown files to write (0 = unlimited)",
				Value:   0,
			},
			&cli.DurationFlag{
				Name:    "max-time",
				Aliases: []string{"t", "stop-after"},
				Usage:   "Maximum time to spend syncing (e.g., 30s, 2m, 1h) (0 = unlimited)",
				Value:   0,
			},
			&cli.IntFlag{
				Name:    "max-queue-files",
				Aliases: []string{"q"},
				Usage:   "Maximum number of queue files to process (0 = unlimited)",
				Value:   0,
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			folder := cmd.String(flagFolder)
			maxPages := cmd.Int("max-pages")
			maxFiles := cmd.Int("max-files")
			maxTime := cmd.Duration("max-time")
			maxQueueFiles := cmd.Int("max-queue-files")

			// Setup client and store
			client, storeInst, err := setupClientAndStore(cmd)
			if err != nil {
				return err
			}

			// Get remote config for commit/push settings
			remoteConfig := storeRemoteConfig(storeInst)

			// Pull from remote before processing (if remote is configured)
			if err = storePull(ctx, storeInst); err != nil {
				return fmt.Errorf("pull from remote: %w", err)
			}

			// Create crawler
			crawler := sync.NewCrawler(client, storeInst, sync.WithCrawlerLogger(slog.Default()))

			// Reconcile root.md
			if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
				return fmt.Errorf("reconcile root.md: %w", reconcileErr)
			}

			// Process queue with limits and periodic commit support
			commitPeriod := remoteConfig.GetCommitPeriod()
			if commitPeriod > 0 {
				// Use periodic commit callback
				tracker := newCommitTracker(commitPeriod)
				err = crawler.ProcessQueueWithCallback(ctx, folder, maxPages, maxFiles, maxQueueFiles, maxTime,
					func() error {
						if tracker.shouldCommit() {
							if commitErr := commitAndPush(ctx, crawler, storeInst, remoteConfig, "periodic sync"); commitErr != nil {
								return commitErr
							}
							tracker.markCommitted()
						}
						return nil
					})
			} else {
				err = crawler.ProcessQueue(ctx, folder, maxPages, maxFiles, maxQueueFiles, maxTime)
			}
			if err != nil {
				return fmt.Errorf("process queue: %w", err)
			}

			// Final commit if enabled (via NTN_COMMIT or NTN_COMMIT_PERIOD)
			if remoteConfig.IsCommitEnabled() {
				if commitErr := commitAndPush(ctx, crawler, storeInst, remoteConfig, "sync complete"); commitErr != nil {
					return commitErr
				}
			}

			slog.InfoContext(ctx, "sync complete")
			return nil
		},
	}
}

// listCommand creates the list subcommand.
func listCommand() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List all folders and their pages",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    flagFolder,
				Aliases: []string{"f"},
				Usage:   "Only list pages in specified folder",
			},
			&cli.BoolFlag{
				Name:    "tree",
				Aliases: []string{"t"},
				Usage:   "Display as tree structure",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			folder := cmd.String(flagFolder)
			tree := cmd.Bool("tree")

			// Setup store (no client needed for listing)
			storeInst, _, err := createStore(cmd)
			if err != nil {
				return err
			}

			if tree {
				if treeErr := ensureWholeTreeSupported(storeInst, "list --tree"); treeErr != nil {
					return treeErr
				}
			}

			// Create crawler (no client needed for list)
			crawler := sync.NewCrawler(nil, storeInst, sync.WithCrawlerLogger(slog.Default()))

			// Reconcile root.md
			if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
				return fmt.Errorf("reconcile root.md: %w", reconcileErr)
			}

			// Get page list
			folders, err := crawler.ListPages(ctx, folder, tree)
			if err != nil {
				return fmt.Errorf("list pages: %w", err)
			}

			if len(folders) == 0 {
				displayNoFoldersMessage()
				return nil
			}

			displayPageList(folders, tree)
			return nil
		},
	}
}

// statusCommand creates the status subcommand.
func statusCommand() *cli.Command {
	return &cli.Command{
		Name:  cmdNameStatus,
		Usage: "Show sync status and queue information",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    flagFolder,
				Aliases: []string{"f"},
				Usage:   "Only show status for specified folder",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			folder := cmd.String(flagFolder)

			// Setup store (no client needed for status)
			storeInst, _, err := createStore(cmd)
			if err != nil {
				return err
			}

			// Create crawler (no client needed for status)
			crawler := sync.NewCrawler(nil, storeInst, sync.WithCrawlerLogger(slog.Default()))

			// Reconcile root.md
			if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
				return fmt.Errorf("reconcile root.md: %w", reconcileErr)
			}

			// Get status
			status, err := crawler.GetStatus(ctx, folder)
			if err != nil {
				return fmt.Errorf("get status: %w", err)
			}

			// Display status
			if folder != "" {
				displayFolderStatus(folder, status)
			} else {
				displayOverallStatus(status)
			}

			return nil
		},
	}
}

// reindexCommand creates the reindex subcommand.
func reindexCommand() *cli.Command {
	return &cli.Command{
		Name:  cmdNameReindex,
		Usage: "Rebuild registry from markdown files",
		Flags: []cli.Flag{
			verboseFlag,
			&cli.BoolFlag{
				Name:  flagDryRun,
				Usage: "Show what would be done without making changes",
			},
			&cli.BoolFlag{
				Name:  flagCompact,
				Usage: "Migrate the legacy per-page registry files into the sharded index",
			},
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			storeInst, _, err := createStore(cmd)
			if err != nil {
				return err
			}

			if err := ensureWholeTreeSupported(storeInst, cmdNameReindex); err != nil {
				return err
			}

			crawler := sync.NewCrawler(nil, storeInst, sync.WithCrawlerLogger(slog.Default()))
			dryRun := cmd.Bool(flagDryRun)

			if cmd.Bool(flagCompact) {
				if err := crawler.Compact(ctx, dryRun); err != nil {
					return fmt.Errorf("reindex --compact: %w", err)
				}

				return nil
			}

			if err := crawler.Reindex(ctx, dryRun); err != nil {
				return fmt.Errorf("reindex: %w", err)
			}

			return nil
		},
	}
}

// cleanupCommand creates the cleanup subcommand.
func cleanupCommand() *cli.Command {
	return &cli.Command{
		Name:  "cleanup",
		Usage: "Delete orphaned pages not tracing to root.md",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  flagDryRun,
				Usage: "Preview only, don't delete anything",
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			dryRun := cmd.Bool(flagDryRun)

			// Setup store (no client needed for cleanup)
			storeInst, remoteConfig, err := createStore(cmd)
			if err != nil {
				return err
			}

			if unsupportedErr := ensureWholeTreeSupported(storeInst, "cleanup"); unsupportedErr != nil {
				return unsupportedErr
			}

			// Create crawler (no client needed for cleanup)
			crawler := sync.NewCrawler(nil, storeInst, sync.WithCrawlerLogger(slog.Default()))

			// Reconcile root.md first
			if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
				return fmt.Errorf("reconcile root.md: %w", reconcileErr)
			}

			// Run cleanup
			result, err := crawler.Cleanup(ctx, dryRun)
			if err != nil {
				return fmt.Errorf("cleanup: %w", err)
			}

			// Display results
			displayCleanupResults(result, dryRun)

			// Commit if enabled and not dry-run
			if !dryRun && remoteConfig.IsCommitEnabled() && result.DeletedFiles > 0 {
				if err := commitAndPush(ctx, crawler, storeInst, remoteConfig, "cleanup orphaned pages"); err != nil {
					return err
				}
			}

			return nil
		},
	}
}

// remoteCommand creates the remote subcommand.
func remoteCommand() *cli.Command {
	return &cli.Command{
		Name:  "remote",
		Usage: "Manage remote git repository",
		Commands: []*cli.Command{
			{
				Name:  "show",
				Usage: "Show current remote configuration from environment variables",
				Flags: []cli.Flag{
					verboseFlag,
				},
				Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
					setupLogging(cmd)
					return ctx, nil
				},
				Action: func(_ context.Context, _ *cli.Command) error {
					cfg := store.LoadRemoteConfigFromEnv()
					displayRemoteConfig(cfg)
					return nil
				},
			},
			{
				Name:  "test",
				Usage: "Test connection to remote repository",
				Flags: []cli.Flag{
					verboseFlag,
				},
				Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
					setupLogging(cmd)
					return ctx, nil
				},
				Action: func(ctx context.Context, _ *cli.Command) error {
					cfg := store.LoadRemoteConfigFromEnv()

					if !cfg.IsEnabled() {
						return apperrors.ErrRemoteNotConfiguredSetURL
					}

					return displayConnectionTest(ctx, cfg)
				},
			},
		},
	}
}

// serveCommand creates the serve subcommand for the webhook server.
//
//nolint:funlen // CLI command with many flags
func serveCommand() *cli.Command {
	return &cli.Command{
		Name:  "serve",
		Usage: "Start the webhook server to receive Notion events",
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:    "port",
				Aliases: []string{"p"},
				Usage:   "HTTP port to listen on",
				Value:   defaultWebhookPort,
				Sources: cli.EnvVars("NTN_WEBHOOK_PORT"),
			},
			&cli.StringFlag{
				Name:    "secret",
				Usage:   "Webhook secret for signature verification (optional, skips verification if not set)",
				Sources: cli.EnvVars("NTN_WEBHOOK_SECRET"),
			},
			&cli.StringFlag{
				Name:    "path",
				Usage:   "Webhook endpoint path",
				Value:   "/webhooks/notion",
				Sources: cli.EnvVars("NTN_WEBHOOK_PATH"),
			},
			&cli.BoolFlag{
				Name:    "auto-sync",
				Usage:   "Automatically sync after queuing webhook events",
				Value:   true,
				Sources: cli.EnvVars("NTN_WEBHOOK_AUTO_SYNC"),
			},
			&cli.DurationFlag{
				Name:    "sync-delay",
				Usage:   "Delay before processing queue after webhook (debounce)",
				Value:   0,
				Sources: cli.EnvVars("NTN_WEBHOOK_SYNC_DELAY"),
			},
			&cli.BoolFlag{
				Name:    "pprof",
				Usage:   "Expose net/http/pprof profiling endpoints under /debug/pprof",
				Value:   false,
				Sources: cli.EnvVars("NTN_PPROF"),
			},
			verboseFlag,
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			setupLogging(cmd)
			return ctx, nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			secret := cmd.String("secret")
			if secret == "" {
				slog.WarnContext(ctx, "webhook secret not configured - signature verification disabled"+
					" (set --secret or NTN_WEBHOOK_SECRET)")
			}

			// Setup store (webhook server needs it for queue management)
			storeInst, remoteConfig, err := createStore(cmd)
			if err != nil {
				return err
			}

			// Create queue manager
			queueMgr := queue.NewManager(storeInst, slog.Default())

			// Create webhook config
			cfg := &webhook.ServerConfig{
				Port:      cmd.Int("port"),
				Path:      cmd.String("path"),
				Secret:    secret,
				AutoSync:  cmd.Bool("auto-sync"),
				SyncDelay: cmd.Duration("sync-delay"),
				Pprof:     cmd.Bool("pprof"),
			}

			// Create sync worker if NOTION_TOKEN is available
			var syncWorker *webhook.SyncWorker
			token := cmd.String("token")
			if token == "" {
				token = os.Getenv("NOTION_TOKEN")
			}

			if token != "" && cfg.AutoSync {
				client := notion.NewClient(token)
				crawler := sync.NewCrawler(client, storeInst, sync.WithCrawlerLogger(slog.Default()))

				// Reconcile root.md at startup
				if reconcileErr := crawler.ReconcileRootMd(ctx); reconcileErr != nil {
					return fmt.Errorf("reconcile root.md: %w", reconcileErr)
				}

				opts := []webhook.SyncWorkerOption{}
				if cfg.SyncDelay > 0 {
					opts = append(opts, webhook.WithSyncDelay(cfg.SyncDelay))
				}

				syncWorker = webhook.NewSyncWorker(crawler, storeInst, remoteConfig, slog.Default(), opts...)
				slog.InfoContext(ctx, "auto-sync enabled", "sync_delay", cfg.SyncDelay)
			} else if cfg.AutoSync {
				slog.WarnContext(ctx, "auto-sync disabled: NOTION_TOKEN not configured")
			}

			// Create and start server
			server := webhook.NewServer(cfg, queueMgr, storeInst, slog.Default(), syncWorker, remoteConfig)

			slog.InfoContext(ctx, "starting webhook server",
				"port", cfg.Port,
				"path", cfg.Path,
				"auto_sync", cfg.AutoSync,
				"sync_delay", cfg.SyncDelay,
				"version", version.Version)

			return server.Start(ctx)
		},
	}
}

// storeRemoteConfig returns the remote config of any store that implements
// store.RemoteStore. Every backend does; a nil result means a store type that
// has no remote configuration at all.
func storeRemoteConfig(storeInst store.Store) *store.RemoteConfig {
	remote, ok := storeInst.(store.RemoteStore)
	if !ok {
		return nil
	}
	return remote.RemoteConfig()
}

// storePull pulls from remote if the store supports it.
func storePull(ctx context.Context, storeInst store.Store) error {
	remote, ok := storeInst.(store.RemoteStore)
	if !ok || !remote.IsRemoteEnabled() {
		return nil
	}
	return remote.Pull(ctx)
}

// ensureWholeTreeSupported fails fast for commands that need to walk the whole
// repository on a backend that cannot do it (NTN_STORAGE=github).
func ensureWholeTreeSupported(storeInst store.Store, command string) error {
	checker, ok := storeInst.(store.WholeTreeChecker)
	if !ok {
		return nil
	}
	return checker.CheckWholeTreeSupported(command)
}

// resolveStorePath returns the store path from NTN_DIR env var or --store-path flag.
func resolveStorePath(cmd *cli.Command) string {
	// NTN_DIR env var takes precedence
	if ntnDir := os.Getenv("NTN_DIR"); ntnDir != "" {
		return ntnDir
	}

	storePath := cmd.String("store-path")
	if storePath == "" {
		storePath = "notion"
	}
	return storePath
}

// createStore creates a store from command flags.
// If NTN_QUEUE_BRANCH is set, returns a SplitStore that routes the queue
// (.notion-sync/queue) to a separate branch while content, .notion-sync/ids
// and .notion-sync/state.json stay on the main branch. Otherwise, returns a
// plain LocalStore.
func createStore(cmd *cli.Command) (store.Store, *store.RemoteConfig, error) {
	storePath := resolveStorePath(cmd)
	remoteConfig := store.LoadRemoteConfigFromEnv()

	if remoteConfig.IsGitHubAPI() {
		storeInst, err := createGitHubStore(remoteConfig)
		if err != nil {
			return nil, nil, err
		}
		return storeInst, remoteConfig, nil
	}

	contentStore, err := store.NewLocalStore(storePath, store.WithRemoteConfig(remoteConfig))
	if err != nil {
		return nil, nil, fmt.Errorf("create store: %w", err)
	}

	if remoteConfig.HasQueueBranch() {
		// Keep the queue clone outside the content working tree so the content
		// repo never sees (and never commits) the nested queue checkout.
		queuePath := filepath.Clean(storePath) + "-queue"

		queueRemoteConfig := &store.RemoteConfig{
			Storage:      remoteConfig.Storage,
			URL:          remoteConfig.URL,
			Password:     remoteConfig.Password,
			Branch:       remoteConfig.QueueBranch,
			User:         remoteConfig.User,
			Email:        remoteConfig.Email,
			Commit:       remoteConfig.Commit,
			CommitPeriod: remoteConfig.CommitPeriod,
			Push:         remoteConfig.Push,
			Depth:        remoteConfig.Depth,

			CompactThreshold: remoteConfig.CompactThreshold,
		}

		queueStore, err := store.NewLocalStore(queuePath,
			store.WithRemoteConfig(queueRemoteConfig),
			store.WithCreateBranchIfMissing(),
			store.WithLogger(slog.Default()))
		if err != nil {
			return nil, nil, fmt.Errorf("create queue store: %w", err)
		}

		slog.Info("queue branch enabled",
			"branch", remoteConfig.QueueBranch,
			"path", queuePath)

		return store.NewSplitStore(contentStore, queueStore), remoteConfig, nil
	}

	return contentStore, remoteConfig, nil
}

// createGitHubStore builds the API-backed store for NTN_STORAGE=github.
// No clone, no working tree: the store path is not used at all.
func createGitHubStore(remoteConfig *store.RemoteConfig) (store.Store, error) {
	contentStore, err := store.NewGitHubStore(remoteConfig,
		store.WithGitHubStoreLogger(slog.Default()))
	if err != nil {
		return nil, fmt.Errorf("create github store: %w", err)
	}

	slog.Info("github api storage enabled",
		"url", remoteConfig.URL, "branch", contentStore.Branch())

	if !remoteConfig.HasQueueBranch() {
		return contentStore, nil
	}

	queueStore, err := store.NewGitHubStore(remoteConfig,
		store.WithGitHubBranch(remoteConfig.QueueBranch),
		store.WithGitHubStoreLogger(slog.Default()))
	if err != nil {
		return nil, fmt.Errorf("create github queue store: %w", err)
	}

	slog.Info("queue branch enabled", "branch", remoteConfig.QueueBranch)

	return store.NewSplitStore(contentStore, queueStore), nil
}

// setupClientAndStore creates the Notion client and store from command flags.
func setupClientAndStore(cmd *cli.Command) (*notion.Client, store.Store, error) {
	token := cmd.String("token")
	if token == "" {
		token = os.Getenv("NOTION_TOKEN")
	}
	if token == "" {
		return nil, nil, apperrors.ErrNotionTokenRequired
	}

	storeInst, _, err := createStore(cmd)
	if err != nil {
		return nil, nil, err
	}

	client := notion.NewClient(token)
	return client, storeInst, nil
}
