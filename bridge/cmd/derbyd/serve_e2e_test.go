//go:build derby_e2e

package main

import (
	"net/http/httptest"
	"testing"
)

func TestLoopbackTestOwnerCheckUsesActualPeer(t *testing.T) {
	auth := loopbackTestOwnerCheck{value: "local-owner"}
	r := httptest.NewRequest("GET", "http://localhost/ws", nil)
	r.Header.Set("X-Test-Owner", "local-owner")
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	if auth.IsOwner(t.Context(), r) {
		t.Fatal("accepted a non-loopback peer on a forged forwarding header")
	}
	r.RemoteAddr = "127.0.0.1:1234"
	if !auth.IsOwner(t.Context(), r) {
		t.Fatal("refused configured loopback test owner")
	}
	r.Header.Del("X-Test-Owner")
	if auth.IsOwner(t.Context(), r) {
		t.Fatal("accepted missing header")
	}
}
