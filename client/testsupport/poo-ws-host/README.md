# Poo WebSocket test host

This loopback-only fixture is a stand-in for [poo #594](https://github.com/sdougbrown/poo/issues/594). Replace its WebSocket bridge with the upstream transport once #594 merges. Never ship or package this binary: its HTTP controls are unauthenticated, and `X-Test-Owner` is not an identity mechanism.

The Rust integration test builds the host with Go, starts it with a lifetime limit and a disposable SQLite root, and reaps the recorded child PID. Run it from `client/`:

```sh
DERBY_REQUIRE_GO=1 cargo test --locked -p derby-link --test poo_ws -- --nocapture
```

The host prints its chosen address to stdout once the listener is ready. `--require-header X-Test-Owner:<value>` returns HTTP 403 on a missing or wrong value. The `/ws` route connects each WebSocket to `wire.Serve` on a shared hub. Use `POST /hold` to hold the next fake model request, `GET /held` to wait for that request to reach the gate, `POST /release` to release it, and `POST /drop?id=N` to drop an upgrade by its one-based connection number. `GET /status` reports the gate, upgrade counts, observed attach cursors, and prompt counts.
