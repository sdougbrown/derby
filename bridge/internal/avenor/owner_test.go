package avenor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
)

func rewriteOwnerRecord(t *testing.T, socketPath string, mutate func(map[string]any)) {
	t.Helper()
	path := OwnerRecordPath(socketPath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read owner record: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode owner record: %v", err)
	}
	mutate(document)
	data, err = json.Marshal(document)
	if err != nil {
		t.Fatalf("encode owner record: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write owner record: %v", err)
	}
}

func TestOwnerDialExposesCapability(t *testing.T) {
	ctx := context.Background()
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	fs := avenortest.NewAt(t, socketPath)

	control, err := DialOwner(ctx, socketPath)
	if err != nil {
		t.Fatalf("DialOwner: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	if got, want := control.CapabilityID(), fs.CapabilityID(); got != want {
		t.Fatalf("CapabilityID = %q, want %q", got, want)
	}
	if calls := fs.AuthCalls(); calls != 1 {
		t.Fatalf("authenticate_owner calls = %d, want 1", calls)
	}
}

func TestOwnerRecordRejectsWrongMode(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	avenortest.NewAt(t, socketPath)
	if err := os.Chmod(OwnerRecordPath(socketPath), 0o644); err != nil {
		t.Fatalf("chmod owner record: %v", err)
	}

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
}

func TestOwnerRecordRejectsWrongSocket(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	avenortest.NewAt(t, socketPath)
	rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
		record["socket"] = socketPath + ".somewhere-else"
	})

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
}

func TestOwnerRecordRejectsSwappedSocket(t *testing.T) {
	dir := shortSocketsDir(t)
	socketPath := filepath.Join(dir, "owner.sock")
	swappedPath := filepath.Join(dir, "swapped.sock")
	avenortest.NewAt(t, socketPath)
	swapped := avenortest.NewAt(t, swappedPath)

	previous := beforeOwnerAttachDial
	beforeOwnerAttachDial = func() {
		if err := os.Remove(socketPath); err != nil {
			t.Errorf("remove original socket: %v", err)
			return
		}
		if err := os.Rename(swappedPath, socketPath); err != nil {
			t.Errorf("swap socket into place: %v", err)
		}
	}
	t.Cleanup(func() { beforeOwnerAttachDial = previous })

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
	if calls := swapped.AuthCalls(); calls != 0 {
		t.Fatalf("swapped socket received %d authenticate_owner calls, want 0", calls)
	}
}

func TestOwnerAuthWrongSecret(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	fs := avenortest.NewAt(t, socketPath)
	rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
		record["secret"] = "wrong-secret"
	})

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrOwnerUnauthenticated) {
		t.Fatalf("DialOwner error = %v, want ErrOwnerUnauthenticated", err)
	}
	var authErr *OwnerAuthError
	if !errors.As(err, &authErr) || authErr.Code != CodeOwnerUnauthenticated {
		t.Fatalf("DialOwner error = %#v, want OwnerAuthError code %d", err, CodeOwnerUnauthenticated)
	}
	if calls := fs.AuthCalls(); calls != 1 {
		t.Fatalf("authenticate_owner calls = %d, want 1", calls)
	}
}
