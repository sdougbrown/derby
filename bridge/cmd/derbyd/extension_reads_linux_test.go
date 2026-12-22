//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCatalogSourceDoesNotOpenOutsideFile(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	ext := derbyExtension{catalog: seedReadCatalog(t, readFixtureConfig(t, root), root)}
	outside := filepath.Join(filepath.Dir(root), "private.txt")
	writeReadFixture(t, filepath.Dir(root), "private.txt", "outside")
	mustReadFixture(t, os.Symlink(outside, filepath.Join(root, "link.txt")))
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	mustReadFixture(t, err)
	t.Cleanup(func() { mustReadFixture(t, unix.Close(fd)) })
	_, err = unix.InotifyAddWatch(fd, outside, unix.IN_OPEN|unix.IN_ACCESS)
	mustReadFixture(t, err)
	for _, path := range []string{outside, "../private.txt", "link.txt", ""} {
		params := map[string]string{"project_id": "derby", "mode": "literal", "query": "outside"}
		if path != "" {
			params["path"] = path
		}
		raw, _ := json.Marshal(params)
		_, rpcErr := ext.Dispatch("derby/source.search", raw, nil)
		if path == "" && rpcErr != nil || path != "" && (rpcErr == nil || rpcDataCode(rpcErr.Data) != "path_not_allowed") {
			t.Fatalf("search %q: %v", path, rpcErr)
		}
	}
	for _, path := range []string{outside, "../private.txt", "link.txt"} {
		raw, _ := json.Marshal(map[string]string{"project_id": "derby", "path": path})
		_, rpcErr := ext.Dispatch("derby/source.read", raw, nil)
		if rpcErr == nil || rpcDataCode(rpcErr.Data) != "path_not_allowed" {
			t.Fatalf("read %q: %v", path, rpcErr)
		}
	}
	var events [4096]byte
	if n, err := unix.Read(fd, events[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("outside file was opened or read: events=%d error=%v", n, err)
	}
}
