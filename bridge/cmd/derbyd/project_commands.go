package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type localCatalog struct {
	service *api.CatalogService
	lock    *store.StateRootLock
}

func openLocalCatalog(cfg config.Config, version string, validateProjects ...bool) (*localCatalog, error) {
	stateRoot := strings.TrimSpace(cfg.Roots.StateRoot)
	if stateRoot == "" {
		return nil, fmt.Errorf("state root is required")
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return nil, err
	}
	if err := store.ValidateRootPath(stateRoot, "state root"); err != nil {
		return nil, err
	}
	lock, err := store.AcquireStateRootLock(stateRoot)
	if err != nil {
		return nil, err
	}
	failed := true
	defer func() {
		if failed {
			_ = lock.Close()
		}
	}()
	marker, err := store.ReadJSON[store.VersionStore](filepath.Join(stateRoot, "version.json"))
	if err == nil && marker.SchemaVersion == store.V2VersionSchema {
		if err := store.PrepareV2Root(stateRoot); err != nil {
			return nil, err
		}
		service, err := openV2Catalog(cfg, version, len(validateProjects) == 0 || validateProjects[0])
		if err != nil {
			return nil, err
		}
		failed = false
		return &localCatalog{service: service, lock: lock}, nil
	}
	report, err := store.InspectPermissions(stateRoot)
	if err != nil {
		return nil, err
	}
	if report.HasChanges() {
		return nil, fmt.Errorf("state root permissions are insecure; run `derbyd repair-permissions --dry-run` then `derbyd repair-permissions --apply`")
	}
	service, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Version: version})
	if err != nil {
		return nil, err
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		return nil, err
	}
	if err := service.ReconcileApprovals(); err != nil {
		return nil, err
	}
	if _, err := ledger.RecoverAudit(stateRoot); err != nil {
		return nil, err
	}
	paths := service.Paths()
	if err := store.ValidateStartupCatalogs(store.StartupCatalogPaths{Version: paths.Version, Backends: paths.Backends, RunPresets: paths.RunPresets, Conversations: paths.Conversations, Work: paths.Work, Projects: paths.Projects, Tasks: paths.Tasks, Automations: paths.Automations, Approvals: paths.Approvals}); err != nil {
		return nil, err
	}
	if len(validateProjects) == 0 || validateProjects[0] {
		if err := service.ValidateProjectState(); err != nil {
			return nil, err
		}
	}
	failed = false
	return &localCatalog{service: service, lock: lock}, nil
}
func (c *localCatalog) Close() {
	if c != nil && c.lock != nil {
		_ = c.lock.Close()
	}
}

func runProjects(cfg config.Config, version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printProjectUsage(stderr)
		return 2
	}
	validateProjects := args[0] != "add" && args[0] != "remove"
	local, err := openLocalCatalog(cfg, version, validateProjects)
	if err != nil {
		fmt.Fprintf(stderr, "open project catalog: %v\n", err)
		return 1
	}
	defer local.Close()
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("derbyd projects add", flag.ContinueOnError)
		fs.SetOutput(stderr)
		name := fs.String("name", "", "display name")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 2 {
			fmt.Fprintln(stderr, "usage: derbyd projects add [--name NAME] <slug> <path>")
			return 2
		}
		record, err := local.service.RegisterProject(fs.Arg(0), fs.Arg(1), *name)
		if err != nil {
			fmt.Fprintf(stderr, "add project: %v\n", err)
			return 1
		}
		return writeJSON(stdout, record)
	case "list":
		if len(args) != 1 {
			printProjectUsage(stderr)
			return 2
		}
		records, err := local.service.RegisteredProjects()
		if err != nil {
			fmt.Fprintf(stderr, "list projects: %v\n", err)
			return 1
		}
		return writeJSON(stdout, map[string]any{"schema_version": "derby.project-list.v1", "items": records})
	case "remove":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: derbyd projects remove <slug>")
			return 2
		}
		record, err := local.service.RemoveRegisteredProject(args[1])
		if err != nil {
			fmt.Fprintf(stderr, "remove project: %v\n", err)
			return 1
		}
		return writeJSON(stdout, record)
	default:
		printProjectUsage(stderr)
		return 2
	}
}

func runLedger(cfg config.Config, version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printLedgerUsage(stderr)
		return 2
	}
	if len(args) == 2 && args[1] == "--template" {
		switch args[0] {
		case "status":
			return writeJSON(stdout, api.ProjectStatusTemplate())
		case "append":
			return writeJSON(stdout, api.LedgerAppendTemplate())
		}
	}
	validateProjects := args[0] != "reindex"
	local, err := openLocalCatalog(cfg, version, validateProjects)
	if err != nil {
		fmt.Fprintf(stderr, "open ledger: %v\n", err)
		return 1
	}
	defer local.Close()
	switch args[0] {
	case "status":
		fs := flag.NewFlagSet("derbyd ledger status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		file := fs.String("file", "", "status input JSON")
		template := fs.Bool("template", false, "print a versioned template")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *template {
			if *file != "" || fs.NArg() != 0 {
				return 2
			}
			return writeJSON(stdout, api.ProjectStatusTemplate())
		}
		if *file == "" || fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: derbyd ledger status --file INPUT.json <slug>")
			return 2
		}
		input, err := api.LoadProjectStatusInput(*file)
		if err != nil {
			fmt.Fprintf(stderr, "load status input: %v\n", err)
			return 1
		}
		status, err := local.service.SetProjectStatus(fs.Arg(0), input)
		if err != nil {
			fmt.Fprintf(stderr, "set status: %v\n", err)
			return 1
		}
		return writeJSON(stdout, status)
	case "append":
		fs := flag.NewFlagSet("derbyd ledger append", flag.ContinueOnError)
		fs.SetOutput(stderr)
		file := fs.String("file", "", "ledger input JSON")
		template := fs.Bool("template", false, "print a versioned template")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *template {
			if *file != "" || fs.NArg() != 0 {
				return 2
			}
			return writeJSON(stdout, api.LedgerAppendTemplate())
		}
		if *file == "" || fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: derbyd ledger append --file INPUT.json <slug>")
			return 2
		}
		input, err := api.LoadLedgerAppendInput(*file)
		if err != nil {
			fmt.Fprintf(stderr, "load ledger input: %v\n", err)
			return 1
		}
		entry, err := local.service.AppendProjectLedger(fs.Arg(0), input)
		if err != nil {
			fmt.Fprintf(stderr, "append ledger: %v\n", err)
			return 1
		}
		return writeJSON(stdout, entry)
	case "reindex":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: derbyd ledger reindex <slug>")
			return 2
		}
		if err := local.service.ReindexProjectLedger(args[1]); err != nil {
			fmt.Fprintf(stderr, "reindex ledger: %v\n", err)
			return 1
		}
		return writeJSON(stdout, map[string]any{"project_id": args[1], "reindexed": true})
	default:
		printLedgerUsage(stderr)
		return 2
	}
}

func runTasks(cfg config.Config, version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printTaskUsage(stderr)
		return 2
	}
	if len(args) == 2 && args[0] == "put" && args[1] == "--template" {
		return writeJSON(stdout, api.TaskTemplate())
	}
	local, err := openLocalCatalog(cfg, version)
	if err != nil {
		fmt.Fprintf(stderr, "open tasks: %v\n", err)
		return 1
	}
	defer local.Close()
	switch args[0] {
	case "put":
		fs := flag.NewFlagSet("derbyd tasks put", flag.ContinueOnError)
		fs.SetOutput(stderr)
		file := fs.String("file", "", "task input JSON")
		template := fs.Bool("template", false, "print a versioned template")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *template {
			if *file != "" || fs.NArg() != 0 {
				return 2
			}
			return writeJSON(stdout, api.TaskTemplate())
		}
		if *file == "" || fs.NArg() != 0 {
			fmt.Fprintln(stderr, "usage: derbyd tasks put --file INPUT.json")
			return 2
		}
		input, err := api.LoadTaskInput(*file)
		if err != nil {
			fmt.Fprintf(stderr, "load task input: %v\n", err)
			return 1
		}
		task, err := local.service.PutTask(input)
		if err != nil {
			fmt.Fprintf(stderr, "put task: %v\n", err)
			return 1
		}
		return writeJSON(stdout, task)
	case "list":
		if len(args) != 1 {
			printTaskUsage(stderr)
			return 2
		}
		tasks, err := local.service.Tasks()
		if err != nil {
			fmt.Fprintf(stderr, "list tasks: %v\n", err)
			return 1
		}
		return writeJSON(stdout, map[string]any{"schema_version": "derby.task-list.v1", "items": tasks})
	case "remove":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: derbyd tasks remove <task-id>")
			return 2
		}
		task, err := local.service.RemoveTask(args[1])
		if err != nil {
			fmt.Fprintf(stderr, "remove task: %v\n", err)
			return 1
		}
		return writeJSON(stdout, task)
	default:
		printTaskUsage(stderr)
		return 2
	}
}
func printProjectUsage(w io.Writer) { fmt.Fprintln(w, "usage: derbyd projects <add|list|remove> ...") }
func printLedgerUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd ledger <status|append|reindex> ...")
}
func printTaskUsage(w io.Writer) { fmt.Fprintln(w, "usage: derbyd tasks <put|list|remove> ...") }
