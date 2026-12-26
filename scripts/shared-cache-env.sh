#!/usr/bin/env bash
# Resolve shared build caches to the primary git checkout so worktrees reuse
# Cargo's target directory, Go caches, SwiftShader, and pinned CLI tools.
# Source from any Derby script or shell: `source scripts/shared-cache-env.sh`.

_derby_script_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd -P)"
_derby_repo_root="$(cd "$_derby_script_dir/.." && pwd -P)"
_derby_cache_root="$_derby_repo_root"
if _derby_common_git="$(git -C "$_derby_repo_root" rev-parse --git-common-dir 2>/dev/null)"; then
  if [[ "$_derby_common_git" != /* ]]; then
    _derby_common_git="$_derby_repo_root/$_derby_common_git"
  fi
  if _derby_common_git="$(cd "$_derby_common_git" 2>/dev/null && pwd -P)"; then
    if [[ "$(basename "$_derby_common_git")" == ".git" ]]; then
      _derby_cache_root="$(dirname "$_derby_common_git")"
    fi
  fi
fi

export DERBY_CACHE_ROOT="${DERBY_CACHE_ROOT:-$_derby_cache_root}"
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$DERBY_CACHE_ROOT/client/target}"
export GOCACHE="${GOCACHE:-$DERBY_CACHE_ROOT/.gocache}"
export GOMODCACHE="${GOMODCACHE:-$DERBY_CACHE_ROOT/.gomodcache}"
export DERBY_SHARED_CACHE_DIR="${DERBY_SHARED_CACHE_DIR:-$DERBY_CACHE_ROOT/.cache}"
export DERBY_TOOLS_DIR="${DERBY_TOOLS_DIR:-$DERBY_CACHE_ROOT/client/.tools}"

unset _derby_script_dir _derby_repo_root _derby_cache_root _derby_common_git
