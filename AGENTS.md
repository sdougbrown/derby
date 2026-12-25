# Derby agent instructions

## Shared build caches across worktrees

Each Rust build under `client/` writes 30–40 GB to `target/`. Creating one target directory per git worktree can fill the disk.

Derby's repo scripts source `scripts/shared-cache-env.sh`, which resolves `CARGO_TARGET_DIR`, `GOCACHE`, `GOMODCACHE`, `DERBY_SHARED_CACHE_DIR`, and `DERBY_TOOLS_DIR` to the primary git checkout (honoring any explicit environment override).

Before running raw `cargo` or `go` commands in a git worktree (for example under `~/Code/_wt/`), source the helper first:

```bash
source scripts/shared-cache-env.sh
```

- Because Cargo locks `CARGO_TARGET_DIR` during compilation, parallel builds across worktrees serialize or contend. Run Cargo builds sequentially when sharing a target directory.
- Before removing a worktree, verify it contains no orphaned `client/target/`, `.gocache/`, `.gomodcache/`, or `.cache/` directories.

## Common verification commands

- **Contracts and wire types:** After editing `contracts/derby/derby-addendum-v1.schema.json`, run `./scripts/regen-derby-wire.sh` and verify with `./scripts/regen-derby-wire.sh --check` and `cargo test --manifest-path client/Cargo.toml -p derby-wire`.
- **Go checks:** Run `./scripts/gofmt-check.sh`, `./scripts/go-vet.sh`, and `umask 0022 && ./scripts/go-test-race.sh`.
- **Rust checks:** Run `source scripts/shared-cache-env.sh`, then `cargo test --manifest-path client/Cargo.toml --workspace` and `cargo check --manifest-path client/Cargo.toml -p derby-ui --target wasm32-unknown-unknown`. After visually inspecting UI changes, re-bless SwiftShader goldens with `DERBY_BLESS=1 cargo test --manifest-path client/Cargo.toml -p derby-ui --test goldens`.
