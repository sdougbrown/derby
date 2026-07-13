// Package avenor implements the Avenor adapter that consumes structured
// NDJSON events and manages JSON-RPC control socket communication.
//
// Derby talks ONLY to Avenor structured/control surfaces:
//   - NDJSON event streams via --on-event flag
//   - Control-socket JSON-RPC 2.0 via UNIX socket
//
// No terminal scraping. No parsing of human-oriented CLI text. Host-neutral.
package avenor
