package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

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

func runToken(ctx context.Context, cfg config.Config, version, home string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	return runTokenWithRunner(ctx, cfg, version, home, args, stdout, stderr, lookupEnv, execCommandRunner{})
}

func runTokenWithRunner(ctx context.Context, cfg config.Config, version, home string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool), runner commandRunner) int {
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
		if lookupEnv == nil {
			lookupEnv = os.LookupEnv
		}
		spec, err = resolveServiceRuntimeSpec(spec, lookupEnv)
		if err != nil {
			fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
			return 1
		}
		definition, renderErr := renderServiceDefinition(spec)
		if renderErr != nil {
			fmt.Fprintf(stderr, "render service definition: %v\n", renderErr)
			return 1
		}
		if err := rejectDefinitionDrift(spec, definition, true); err != nil {
			fmt.Fprintf(stderr, "token %s: %v\n", operation, err)
			return 1
		}
		serve, serveErr := inspectServe(ctx, runner, spec)
		if serveErr != nil || !serve.Configured || !serve.ForwardIdentitySafe {
			if serveErr == nil {
				serveErr = fmt.Errorf("tailscale serve drift detected: %s", serve.Detail)
			}
			fmt.Fprintf(stderr, "token %s: %v\n", operation, serveErr)
			return 1
		}
	}
	wasInstalled, stopErr := stopManagedService(ctx, runner, spec)
	reactivate := func() error {
		if !wasInstalled {
			return nil
		}
		if err := activateManagedService(ctx, runner, spec); err != nil {
			return err
		}
		if err := waitForLocalService(ctx, runner, spec, true); err != nil {
			return err
		}
		serve, err := inspectServe(ctx, runner, spec)
		if err != nil {
			return err
		}
		if !serve.Configured || !serve.ForwardIdentitySafe {
			return fmt.Errorf("tailscale serve drift detected after restart: %s", serve.Detail)
		}
		return nil
	}
	if stopErr != nil {
		fmt.Fprintf(stderr, "stop service for token %s: %v\n", operation, errors.Join(stopErr, reactivate()))
		return 1
	}
	if wasInstalled {
		if err := waitForLocalService(ctx, runner, spec, false); err != nil {
			fmt.Fprintf(stderr, "stop service for token %s: %v\n", operation, errors.Join(err, reactivate()))
			return 1
		}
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
		if stopErr == nil {
			stopErr = waitForLocalService(ctx, runner, spec, false)
		}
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
		Endpoint:      "https://" + strings.TrimSuffix(cfg.Network.TailnetHostname, "."),
	}
	if operation == "rotate" {
		result.Token = token
		result.Instruction = "Enroll this token into each iOS device Keychain now; Derby will never print it again."
	} else {
		result.Instruction = "The immediately previous owner token is active again; re-enroll devices that no longer hold it."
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
	service, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Version: version})
	if err != nil {
		return fail(err)
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		return fail(err)
	}
	return service, lock, nil
}
