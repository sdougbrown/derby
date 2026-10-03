package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.LookupEnv)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	fs := flag.NewFlagSet("derbyd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	home := fs.String("home", defaultHome(lookupEnv), "home directory used to derive Derby roots")
	configPath := fs.String("config", "", "path to Derby config JSON")
	version := fs.String("version", "dev", "version string for health responses")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	remaining := fs.Args()
	if len(remaining) == 0 {
		printUsage(stderr)
		return 2
	}
	cfg, err := config.Load(*configPath, *home, lookupEnv)
	if err != nil {
		fmt.Fprintf(stderr, "load config: %v\n", err)
		return 1
	}
	switch remaining[0] {
	case "serve":
		return runServe(ctx, cfg, *version, remaining[1:], stdout, stderr, lookupEnv)
	case "presets":
		return runPresets(ctx, cfg, *version, remaining[1:], stdout, stderr)
	case "projects":
		return runProjects(cfg, *version, remaining[1:], stdout, stderr)
	case "ledger":
		return runLedger(cfg, *version, remaining[1:], stdout, stderr)
	case "tasks":
		return runTasks(cfg, *version, remaining[1:], stdout, stderr)
	case "service":
		return runService(ctx, cfg, *home, remaining[1:], stdout, stderr, lookupEnv)
	case "token":
		return runToken(ctx, cfg, *version, *home, remaining[1:], stdout, stderr, lookupEnv)
	case "repair-permissions":
		return runRepairPermissions(cfg, remaining[1:], stdout, stderr)
	case "backup":
		return runBackup(cfg, remaining[1:], stdout, stderr)
	case "restore":
		return runRestoreProduction(cfg, remaining[1:], stdout, stderr)
	default:
		printUsage(stderr)
		return 2
	}
}

func runServe(ctx context.Context, cfg config.Config, version string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	fs := flag.NewFlagSet("derbyd serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	token := envOr(lookupEnv, "DERBY_OWNER_TOKEN")
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	avenorBinary, err := requiredExecutable(lookupEnv, "DERBY_AVENOR_BINARY", "avenor")
	if err != nil {
		fmt.Fprintf(stderr, "runtime: %v\n", err)
		return 1
	}
	opencodeBinary, err := requiredExecutable(lookupEnv, "DERBY_OPENCODE_BINARY", "opencode")
	if err != nil {
		fmt.Fprintf(stderr, "runtime: %v\n", err)
		return 1
	}
	runtimeAdapter, err := avenor.NewAdapter(avenor.AdapterOptions{AvenorBinary: avenorBinary, Logger: logger, MaxStdoutBytes: cfg.Limits.Events.MaxStdoutBytes, MaxStderrBytes: cfg.Limits.Events.MaxStderrBytes, MaxRawEventBytes: cfg.Limits.Events.MaxJournalBytes})
	if err != nil {
		fmt.Fprintf(stderr, "runtime: %v\n", err)
		return 1
	}
	var directClient derbyruntime.ChatClient
	baseURL, hasBaseURL := lookupEnv("DERBY_DIRECT_BASE_URL")
	apiKey, hasAPIKey := lookupEnv("DERBY_DIRECT_API_KEY")
	if hasBaseURL && hasAPIKey && baseURL != "" && apiKey != "" {
		defaultModel, _ := lookupEnv("DERBY_DIRECT_MODEL")
		directClient = &derbyruntime.OpenAIChatClient{BaseURL: baseURL, APIKey: apiKey, DefaultModel: defaultModel}
	}
	runtimeAgent := derbyruntime.NewRoutedRuntime(map[runconfig.BackendKind]derbyruntime.AgentRuntime{
		runconfig.BackendPi:           runtimeAdapter,
		runconfig.BackendOpenCodeHTTP: runtimeAdapter,
		runconfig.BackendDirect:       derbyruntime.NewDirectRuntime(directClient),
	})
	server, _, err := api.NewCatalogServer(api.CatalogServerOptions{Config: cfg, Version: version, Token: token, UsePersistedCredential: strings.TrimSpace(token) == "", Logger: logger, Runtime: api.RuntimeOptions{Agent: runtimeAgent}, OpenCodeBinary: opencodeBinary})
	if err != nil {
		fmt.Fprintf(stderr, "bootstrap server: %v\n", err)
		return 1
	}
	listener, err := net.Listen("tcp", cfg.Network.BindAddr)
	if err != nil {
		fmt.Fprintf(stderr, "listen: %v\n", err)
		return 1
	}
	defer listener.Close()
	fmt.Fprintf(stdout, "listening on %s\n", listener.Addr().String())
	if err := server.ServeContext(ctx, listener); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 1
	}
	return 0
}

func runPresets(_ context.Context, cfg config.Config, version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printPresetUsage(stderr)
		return 2
	}
	presetAddFile := ""
	if args[0] == "add" {
		fs := flag.NewFlagSet("derbyd presets add", flag.ContinueOnError)
		fs.SetOutput(stderr)
		file := fs.String("file", "", "preset input JSON path")
		template := fs.Bool("template", false, "print a versioned JSON template and exit")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *template {
			return writeJSON(stdout, api.PresetTemplate())
		}
		if strings.TrimSpace(*file) == "" {
			fmt.Fprintln(stderr, "presets add requires --file or --template")
			return 2
		}
		presetAddFile = *file
	}
	service, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Version: version})
	if err != nil {
		fmt.Fprintf(stderr, "bootstrap presets service: %v\n", err)
		return 1
	}
	stateRoot := strings.TrimSpace(cfg.Roots.StateRoot)
	if stateRoot == "" {
		fmt.Fprintln(stderr, "state root is required")
		return 1
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		fmt.Fprintf(stderr, "validate state root: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		fmt.Fprintf(stderr, "prepare state root: %v\n", err)
		return 1
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		fmt.Fprintf(stderr, "validate state root: %v\n", err)
		return 1
	}
	lock, err := store.AcquireStateRootLock(stateRoot)
	if err != nil {
		fmt.Fprintf(stderr, "acquire state root lock: %v\n", err)
		return 1
	}
	defer lock.Close()
	report, err := store.InspectPermissions(stateRoot)
	if err != nil {
		fmt.Fprintf(stderr, "inspect state root permissions: %v\n", err)
		return 1
	}
	if report.HasChanges() {
		fmt.Fprintln(stderr, "state root permissions are insecure; run `derbyd repair-permissions --dry-run` then `derbyd repair-permissions --apply`")
		return 1
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		fmt.Fprintf(stderr, "recover pending catalog transaction: %v\n", err)
		return 1
	}

	switch args[0] {
	case "add":
		input, err := api.LoadPresetInput(presetAddFile)
		if err != nil {
			fmt.Fprintf(stderr, "load preset input: %v\n", err)
			return 1
		}
		if err := service.AddPreset(input); err != nil {
			fmt.Fprintf(stderr, "add preset: %v\n", err)
			return 1
		}
		return writeJSON(stdout, input)
	case "list":
		items, err := service.ListPresetInputs()
		if err != nil {
			fmt.Fprintf(stderr, "list presets: %v\n", err)
			return 1
		}
		return writeJSON(stdout, map[string]any{"schema_version": "derby.run-preset-list.v1", "items": items})
	case "show":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: derbyd presets show <preset-id>")
			return 2
		}
		item, err := service.ShowPresetInput(args[1])
		if err != nil {
			fmt.Fprintf(stderr, "show preset: %v\n", err)
			return 1
		}
		return writeJSON(stdout, item)
	case "remove":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: derbyd presets remove <preset-id>")
			return 2
		}
		item, err := service.RemovePreset(args[1])
		if err != nil {
			fmt.Fprintf(stderr, "remove preset: %v\n", err)
			return 1
		}
		return writeJSON(stdout, item)
	default:
		printPresetUsage(stderr)
		return 2
	}
}

func runRepairPermissions(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("derbyd repair-permissions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "inspect permission drift without mutating state")
	apply := fs.Bool("apply", false, "create a verified snapshot and repair managed state permissions")
	timeout := fs.Duration("timeout", 30*time.Second, "maximum drain wait before aborting")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dryRun == *apply {
		fmt.Fprintln(stderr, "repair-permissions requires exactly one of --dry-run or --apply")
		return 2
	}
	if *dryRun {
		report, err := store.InspectPermissions(cfg.Roots.StateRoot)
		if err != nil {
			fmt.Fprintf(stderr, "inspect permissions: %v\n", err)
			return 1
		}
		status := writeJSON(stdout, report)
		if status != 0 {
			return status
		}
		if report.HasChanges() {
			return 1
		}
		return 0
	}
	report, err := store.RepairPermissions(store.PermissionRepairOptions{StateRoot: cfg.Roots.StateRoot, BackupRoot: cfg.Roots.BackupRoot, Timeout: *timeout})
	if err != nil {
		fmt.Fprintf(stderr, "repair permissions: %v\n", err)
		return 1
	}
	return writeJSON(stdout, report)
}

func writeJSON(w io.Writer, value any) int {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		fmt.Fprintf(os.Stderr, "encode json: %v\n", err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd [--home DIR] [--config FILE] [--version VERSION] <serve|presets|projects|ledger|tasks|service|token|repair-permissions|backup|restore> ...")
}

func printPresetUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd presets <add|list|show|remove> ...")
}

func defaultHome(lookupEnv func(string) (string, bool)) string {
	if home, ok := lookupEnv("HOME"); ok {
		return home
	}
	return ""
}

func requiredExecutable(lookupEnv func(string) (string, bool), environmentKey, name string) (string, error) {
	if configured := strings.TrimSpace(envOr(lookupEnv, environmentKey)); configured != "" {
		return exec.LookPath(configured)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("required executable %q was not found", name)
	}
	return path, nil
}

func envOr(lookupEnv func(string) (string, bool), key string) string {
	if lookupEnv == nil {
		return ""
	}
	if value, ok := lookupEnv(key); ok {
		return value
	}
	return ""
}
