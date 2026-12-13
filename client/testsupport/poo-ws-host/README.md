# Poo WebSocket test host

This loopback-only fixture wraps poo's `wire/websocket` transport. Never ship or package this binary: its HTTP controls are unauthenticated, and `X-Test-Owner` is not an identity mechanism.

The Rust integration test builds the host with Go, starts it with a lifetime limit and a disposable SQLite root, and reaps the recorded child PID. Run it from `client/`:

```sh
DERBY_REQUIRE_GO=1 cargo test --locked -p derby-link --test poo_ws -- --nocapture
```

The host prints its chosen address to stdout once the listener is ready. `/ws` returns HTTP 403 on a missing or wrong `X-Test-Owner` (default `fixture`, configurable via `--require-header X-Test-Owner:<value>`). poo's `RequestAuthenticator` makes that check before the upgrade, the way derbyd admits a tailnet `WhoIs` owner; every admitted connection shares one hub.

Use `POST /hold` to hold the next fake model request, `GET /held` to wait for the request to reach the gate and the primary client to answer a server ping, `POST /release` to release the request, and `POST /drop?id=N` to drop an upgraded socket by its one-based connection number. `GET /status` reports the gate, upgrade counts, observed attach cursors, and prompt counts. The socket tap only observes the test client's unfragmented requests and pongs; poo handles the WebSocket and wire protocol.
