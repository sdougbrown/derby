package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

type localError string

func (e localError) Error() string { return string(e) }

const (
	errLocalPath   localError = "local_socket_path_invalid: use an absolute socket path without links or dot components"
	errLocalDir    localError = "local_socket_parent_invalid: need an existing private (0700) directory owned by this user"
	errLocalUnsafe localError = "local_socket_unsafe: expected a private socket owned by this user"
	errLocalActive localError = "local_socket_active: a listener is already running"
	errLocalProbe  localError = "local_socket_probe_failed: could not verify a stale socket"
	errLocalListen localError = "local_socket_listen_failed: could not create a private listener"
)

type localListener struct {
	net.Listener
	close func() error
}

func (l localListener) Close() error { return l.close() }

func owned(info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func openLocal(path string, logs io.Writer) (_ ingress, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.IndexFunc(path, unicode.IsControl) >= 0 || strings.ContainsAny(path, "?#") {
		return ingress{}, errLocalPath
	}
	dir, name := filepath.Dir(path), filepath.Base(path)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return ingress{}, errLocalDir
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ingress{}, errLocalDir
	}
	defer func() {
		if err != nil {
			_ = root.Close()
		}
	}()
	info, err := root.Stat(".")
	if err != nil || info.Mode() != os.ModeDir|0o700 || !owned(info) {
		return ingress{}, errLocalDir
	}
	// Serialize probe through listen: a second startup must not mistake a
	// freshly bound socket for a stale one during chmod.
	lock, err := root.Open(".")
	if err != nil {
		return ingress{}, errLocalDir
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ingress{}, errLocalProbe
	}
	if err := clearStale(root, path, name); err != nil {
		return ingress{}, err
	}
	// net.ListenUnix listens before chmod and unlinks by name on close.
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return ingress{}, errLocalListen
	}
	unix.CloseOnExec(fd)
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	if unix.Bind(fd, &unix.SockaddrUnix{Name: path}) != nil {
		return ingress{}, errLocalListen
	}
	bound, err := root.Lstat(name)
	if err != nil || bound.Mode().Type() != os.ModeSocket || !owned(bound) {
		return ingress{}, errLocalUnsafe
	}
	remove := func() error {
		current, err := root.Lstat(name)
		if os.IsNotExist(err) || (err == nil && !os.SameFile(bound, current)) {
			return nil
		}
		if err != nil {
			return err
		}
		return root.Remove(name)
	}
	defer func() {
		if err != nil {
			_ = remove()
		}
	}()
	if root.Chmod(name, 0o600) != nil || unix.Listen(fd, unix.SOMAXCONN) != nil {
		return ingress{}, errLocalListen
	}
	ln, err := net.FileListener(file)
	if err != nil {
		return ingress{}, errLocalListen
	}
	return ingress{
		Listener: localListener{ln, sync.OnceValue(func() error {
			return errors.Join(remove(), ln.Close(), root.Close())
		})},
		owner:       localOwner{peerUID: peerUID, log: slog.New(slog.NewTextHandler(logs, nil))},
		connContext: localContext,
		url:         "unix:" + path,
		closeNode:   func() error { return nil },
	}, nil
}

func clearStale(root *os.Root, path, name string) error {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || info.Mode().Type() != os.ModeSocket || !owned(info) || info.Mode().Perm()&0o077 != 0 {
		return errLocalUnsafe
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
		return errLocalActive
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return errLocalProbe
	}
	if current, err := root.Lstat(name); err != nil || !os.SameFile(info, current) || root.Remove(name) != nil {
		return errLocalProbe
	}
	return nil
}

type localConnKey struct{}

func localContext(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, localConnKey{}, conn)
}

type localOwner struct {
	peerUID func(int) (uint32, error)
	log     *slog.Logger
}

func (a localOwner) IsOwner(ctx context.Context, r *http.Request) bool {
	if why := a.refusal(ctx, r); why != "" {
		a.log.Warn("local request refused", "reason", why)
		return false
	}
	return true
}

func (a localOwner) refusal(ctx context.Context, r *http.Request) refusal {
	const failed refusal = "peer_credentials_failed"
	conn, _ := ctx.Value(localConnKey{}).(*net.UnixConn)
	if conn == nil {
		return failed
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return failed
	}
	var uid uint32
	if controlErr := raw.Control(func(fd uintptr) { uid, err = a.peerUID(int(fd)) }); controlErr != nil || err != nil {
		return failed
	}
	if uid != uint32(os.Geteuid()) {
		return "wrong_uid"
	}
	if r.Host != "localhost" {
		return refuseHost
	}
	if len(r.Header.Values("Origin")) != 0 {
		return refuseOrigin
	}
	return ""
}
