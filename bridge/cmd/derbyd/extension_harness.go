package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/harness"
)

const (
	harnessModelsMethod       = "derby/harness.models"
	harnessUsageMethod        = "derby/harness.usage"
	harnessCatalogCallTimeout = 12 * time.Second
)

type harnessCatalogSurface struct {
	prober  *harness.CatalogProber
	options harness.CatalogOptions
}

func newHarnessCatalogSurface(extraEnv map[string]string) *harnessCatalogSurface {
	return &harnessCatalogSurface{
		prober:  harness.NewCatalogProber(),
		options: harness.CatalogOptions{ExtraEnv: extraEnv},
	}
}

type harnessCatalogParams struct {
	Harness *string `json:"harness"`
	Refresh bool    `json:"refresh"`
}

func decodeHarnessCatalogParams(raw json.RawMessage) (harnessCatalogParams, *rpcError) {
	var params harnessCatalogParams
	if err := decodeParams(raw, &params); err != nil {
		return params, paramsError(err)
	}
	if params.Harness == nil {
		return params, rpcErrorf(codeInvalidParams, dataInvalidParams, "harness is required")
	}
	return params, nil
}

func checkHarnessCatalogHarness(name, feature string) *rpcError {
	switch name {
	case harness.HarnessAgy:
		return nil
	case harness.HarnessPoo:
		return rpcErrorf(codeServerError, "unsupported", "harness %q does not report %s", name, feature)
	default:
		return rpcErrorf(codeInvalidParams, dataInvalidParams, "harness must be %q or %q", harness.HarnessPoo, harness.HarnessAgy)
	}
}

func dispatchHarnessModels(ctx context.Context, surface *harnessCatalogSurface, raw json.RawMessage) (any, *rpcError) {
	params, perr := decodeHarnessCatalogParams(raw)
	if perr != nil {
		return nil, perr
	}
	if perr := checkHarnessCatalogHarness(*params.Harness, "models"); perr != nil {
		return nil, perr
	}
	if surface == nil || surface.prober == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "harness catalog is unavailable")
	}
	options := surface.options
	options.Refresh = params.Refresh
	return surface.prober.ProbeModels(ctx, options), nil
}

func dispatchHarnessUsage(ctx context.Context, surface *harnessCatalogSurface, raw json.RawMessage) (any, *rpcError) {
	params, perr := decodeHarnessCatalogParams(raw)
	if perr != nil {
		return nil, perr
	}
	if perr := checkHarnessCatalogHarness(*params.Harness, "usage"); perr != nil {
		return nil, perr
	}
	if surface == nil || surface.prober == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "harness catalog is unavailable")
	}
	options := surface.options
	options.Refresh = params.Refresh
	return surface.prober.ProbeUsage(ctx, options), nil
}

// harnessReady reports whether the node has both the harness binary and the
// Avenor supervisor the engine drives.
func (d derbyExtension) harnessReady() bool {
	if d.harnessAvailable != nil {
		return d.harnessAvailable()
	}
	if _, err := exec.LookPath("agy"); err != nil {
		return false
	}
	if _, err := exec.LookPath("avenor"); err != nil {
		return false
	}
	return true
}
