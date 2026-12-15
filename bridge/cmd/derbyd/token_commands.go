package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const tokenOperationSchema = "derby.token-operation.v1"

type tokenOperationResult struct {
	SchemaVersion string `json:"schema_version"`
	Operation     string `json:"operation"`
	Generation    int    `json:"generation"`
	Token         string `json:"token,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
	Instruction   string `json:"instruction"`
}

func runToken(ctx context.Context, cfg config.Config, version, home string, args []string, stdout, stderr io.Writer, runner commandRunner) int {
	if len(args) != 1 || (args[0] != "rotate" && args[0] != "rollback") {
		fmt.Fprintln(stderr, "usage: derbyd token <rotate|rollback>")
		return 2
	}
	operation := args[0]
	if operation == "rotate" && !isTerminalOutput(stdout) {
		fmt.Fprintln(stderr, "token rotate refuses to print a plaintext owner token to non-terminal stdout")
		return 1
	}
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
		return 1
	}
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		fmt.Fprintf(stderr, "inspect service for token %s: %v\n", operation, err)
		return 1
	}
	if installed {
		definition, renderErr := renderServiceDefinition(spec)
		if renderErr != nil {
			fmt.Fprintf(stderr, "render service definition: %v\n", renderErr)
			return 1
		}
		if err := rejectDefinitionDrift(spec, definition, true); err != nil {
			fmt.Fprintf(stderr, "token %s: %v\n", operation, err)
			return 1
		}
	}
	wasInstalled, stopErr := stopManagedService(ctx, runner, spec)
	endpoint := ""
	reactivate := func() error {
		if !wasInstalled {
			return nil
		}
		result, err := activateAndCheck(ctx, runner, spec)
		if err == nil {
			endpoint = result.Checks.Endpoint
		}
		return err
	}
	if stopErr != nil {
		fmt.Fprintf(stderr, "stop service for token %s: %v\n", operation, errors.Join(stopErr, reactivate()))
		return 1
	}
	service, lock, err := openCredentialService(cfg, version)
	if err != nil {
		startErr := reactivate()
		fmt.Fprintf(stderr, "token %s: %v\n", operation, errors.Join(err, startErr))
		return 1
	}
	var token string
	var generation int
	if operation == "rotate" {
		token, generation, err = service.RotateOwnerCredential()
	} else {
		generation, err = service.RollbackOwnerCredential()
	}
	closeErr := lock.Close()
	if err != nil {
		startErr := reactivate()
		fmt.Fprintf(stderr, "token %s: %v\n", operation, errors.Join(err, closeErr, startErr))
		return 1
	}
	if closeErr != nil {
		fmt.Fprintf(stderr, "warning: token %s committed but closing the credential lock reported: %v\n", operation, closeErr)
	}
	if restartErr := reactivate(); restartErr != nil {
		_, stopErr := stopManagedService(ctx, runner, spec)
		rollbackService, rollbackLock, openErr := openCredentialService(cfg, version)
		var rollbackErr error
		if openErr == nil {
			_, rollbackErr = rollbackService.RollbackOwnerCredential()
			rollbackErr = errors.Join(rollbackErr, rollbackLock.Close())
		} else {
			rollbackErr = openErr
		}
		var restoreStartErr error
		if rollbackErr == nil {
			restoreStartErr = reactivate()
		}
		if rollbackErr != nil {
			fmt.Fprintf(stderr, "token %s restart failed and credential rollback failed: %v\n", operation, errors.Join(closeErr, restartErr, stopErr, rollbackErr))
		} else {
			fmt.Fprintf(stderr, "token %s restart failed; credential rollback completed: %v\n", operation, errors.Join(closeErr, restartErr, stopErr, restoreStartErr))
		}
		return 1
	}
	result := tokenOperationResult{
		SchemaVersion: tokenOperationSchema,
		Operation:     operation,
		Generation:    generation,
		Endpoint:      endpoint,
	}
	if operation == "rotate" {
		result.Token = token
		result.Instruction = "Store this local maintenance token now; Derby will never print it again."
	} else {
		result.Instruction = "The immediately previous local maintenance token is active again."
	}
	return writeJSON(stdout, result)
}

type terminalOutputMarker interface {
	derbyTerminalOutput()
}

func isTerminalOutput(output io.Writer) bool {
	if _, ok := output.(terminalOutputMarker); ok {
		return true
	}
	file, ok := output.(*os.File)
	return ok && isTerminalFile(file)
}

func openCredentialService(cfg config.Config, version string) (*api.CatalogService, *store.StateRootLock, error) {
	lock, err := store.AcquireStateRootLock(cfg.Roots.StateRoot)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*api.CatalogService, *store.StateRootLock, error) {
		_ = lock.Close()
		return nil, nil, err
	}
	report, err := store.InspectPermissions(cfg.Roots.StateRoot)
	if err != nil {
		return fail(err)
	}
	if report.HasChanges() {
		return fail(fmt.Errorf("state root permissions are insecure; run repair-permissions before rotating credentials"))
	}
	if err := store.PrepareV2Root(cfg.Roots.StateRoot); err != nil {
		return fail(err)
	}
	service, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Version: version})
	if err != nil {
		return fail(err)
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		return fail(err)
	}
	return service, lock, nil
}
