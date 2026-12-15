//go:build derby_live_service

package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"

	"github.com/sdougbrown/derby/bridge/internal/config"
)

// The first stop hands the ephemeral identity to the rollback process.
func init() {
	serveFixtureFlags = func(*flag.FlagSet, config.Config) func(context.Context, *serveOptions, *tailnetConfig) (context.Context, func(), error) {
		return func(ctx context.Context, _ *serveOptions, node *tailnetConfig) (context.Context, func(), error) {
			node.ephemeral = true
			_, err := os.Stat(filepath.Join(node.dir, "logout-on-close"))
			node.logoutOnClose = err == nil
			return ctx, func() {}, nil
		}
	}
}
