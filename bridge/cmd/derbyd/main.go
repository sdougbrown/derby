package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"tailscale.com/feature/buildfeatures"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "avenor-exec" {
		if err := avenorExec(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := os.Setenv("PATH", platform.AugmentPath(os.Getenv("PATH"), os.Getenv("HOME"))); err != nil {
		fmt.Fprintf(os.Stderr, "set PATH: %v\n", err)
	}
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
	version := fs.String("version", "dev", "version string for the server build")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	remaining := fs.Args()
	if len(remaining) == 0 {
		printUsage(stderr)
		return 2
	}
	if len(remaining) == 1 && remaining[0] == "version" {
		return writeJSON(stdout, map[string]bool{"has_peer_api_server": buildfeatures.HasPeerAPIServer})
	}
	localServe := len(remaining) > 0 && remaining[0] == "serve" && usesLocalSocket(remaining[1:])
	cfgPath := *configPath
	if cfgPath == "" && localServe {
		cfgPath = config.LocalConfigPath(*home, lookupEnv)
	}
	var cfg config.Config
	var err error
	if localServe {
		cfg, err = config.LoadLocal(cfgPath, *home, lookupEnv)
	} else {
		cfg, err = config.Load(cfgPath, *home, lookupEnv)
	}
	if err != nil {
		fmt.Fprintf(stderr, "load config: %v\n", err)
		return 1
	}
	switch remaining[0] {
	case "serve":
		return runServe(ctx, cfg, *version, remaining[1:], stdout, stderr, lookupEnv)
	case "projects":
		return runProjects(cfg, remaining[1:], stdout, stderr)
	case "ledger":
		return runLedger(cfg, remaining[1:], stdout, stderr)
	case "tasks":
		return runTasks(cfg, remaining[1:], stdout, stderr)
	case "service":
		return runService(ctx, cfg, *home, remaining[1:], stdout, stderr, execCommandRunner{})
	case "token":
		return runToken(ctx, cfg, *home, remaining[1:], stdout, stderr, execCommandRunner{})
	case "repair-permissions":
		return runRepairPermissions(cfg, remaining[1:], stdout, stderr)
	default:
		printUsage(stderr)
		return 2
	}
}

func runServe(ctx context.Context, cfg config.Config, version string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	fs := flag.NewFlagSet("derbyd serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	settings := fs.String("poo-settings", "", "override poo settings discovery")
	local := fs.String("local-socket", "", "absolute path to an owner-only Unix socket instead of tsnet")
	node := tailnetConfig{publishEndpoint: cfg.Service != nil}
	fs.StringVar(&node.hostname, "tailnet-hostname", "", "single-label hostname for this tsnet node")
	fs.StringVar(&node.login, "owner-login", "", "exact tailnet login allowed to use this instance")
	fs.StringVar(&node.keyFile, "auth-key-file", "", "absolute path to a private Tailscale auth-key file")
	fs.StringVar(&node.dir, "tsnet-state-dir", "", "absolute path to private tsnet state outside Derby backups")
	setupFixture := serveFixtureFlags(fs, cfg)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	opts := serveOptions{settingsPath: *settings, idleTimeout: 30 * time.Second, lookupEnv: lookupEnv}
	var localMode, otherIngress bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "local-socket":
			localMode = true
		case "poo-settings":
		default:
			otherIngress = true
		}
	})
	opts.localMode = localMode
	if localMode {
		if otherIngress || fs.NArg() != 0 {
			fmt.Fprintln(stderr, "serve: local_socket_conflict: --local-socket allows only --poo-settings")
			return 2
		}
		entry, err := openLocal(*local, cfg.Roots.StateRoot, version, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "serve: %v\n", err)
			return 1
		}
		defer entry.Close() // also covers failure before serveV2 takes the listener
		opts.listen = func(context.Context) (ingress, error) { return entry, nil }
	}
	ctx, cleanup, err := setupFixture(ctx, &opts, &node)
	if err != nil {
		fmt.Fprintf(stderr, "serve fixture: %v\n", err)
		return 1
	}
	defer cleanup()
	if opts.listen == nil {
		opts.listen, err = node.prepare(cfg.Roots, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "serve: %v\n", err)
			return 1
		}
	}
	if err := serveV2(ctx, cfg, version, opts, stdout); err != nil {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 1
	}
	return 0
}

func runRepairPermissions(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("derbyd repair-permissions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "inspect permission drift without mutating state")
	apply := fs.Bool("apply", false, "create a verified snapshot and repair managed state permissions")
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
	report, err := store.RepairPermissions(store.PermissionRepairOptions{StateRoot: cfg.Roots.StateRoot, BackupRoot: cfg.Roots.BackupRoot})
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
	fmt.Fprintln(w, "usage: derbyd [--home DIR] [--config FILE] [--version VERSION] <version|serve|projects|ledger|tasks|service|token|repair-permissions> ...")
}

// usesLocalSocket reports whether serve args select --local-socket before the
// flag package stops at "--".
func usesLocalSocket(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if name == "local-socket" || strings.HasPrefix(name, "local-socket=") {
			return true
		}
	}
	return false
}

func defaultHome(lookupEnv func(string) (string, bool)) string {
	if home, ok := lookupEnv("HOME"); ok {
		return home
	}
	return ""
}
