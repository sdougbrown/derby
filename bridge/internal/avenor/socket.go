// Package avenor reads Avenor's local supervisor control sockets and hub API
// for Derby's orchestration surfaces.
package avenor

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// SupervisorSocket returns the control socket of the supervisor serving one
// native host conversation. The derivation mirrors avenor
// internal/supervisor/lifecycle.go:85-94 (ConversationSocket).
func SupervisorSocket(dir, host, sessionID string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + sessionID))
	return filepath.Join(dir, "avenor-conv-"+hex.EncodeToString(sum[:10])+".sock")
}

// DefaultSocketsDir returns the default Avenor supervisor sockets directory.
func DefaultSocketsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".avenor", "sockets")
}
