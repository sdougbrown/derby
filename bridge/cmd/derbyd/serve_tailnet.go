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
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"golang.org/x/sys/unix"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/logtail"
	"tailscale.com/tsnet"
)

type whoIs interface {
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
}

type refusal string

const (
	refuseLookup  refusal = "whois_failed"
	refuseProfile refusal = "missing_profile"
	refuseTagged  refusal = "tagged_peer"
	refuseLogin   refusal = "wrong_login"
	refuseHost    refusal = "wrong_host"
	refuseOrigin  refusal = "wrong_origin"
)

type TailnetOwner struct {
	peers whoIs
	login string
	host  string
	log   *slog.Logger
}

func (a TailnetOwner) IsOwner(ctx context.Context, r *http.Request) bool {
	if why := a.refusal(ctx, r); why != "" {
		a.log.Warn("tailnet request refused", "reason", why)
		return false
	}
	return true
}

func (a TailnetOwner) refusal(ctx context.Context, r *http.Request) refusal {
	peer, err := a.peers.WhoIs(ctx, r.RemoteAddr)
	if err != nil {
		return refuseLookup
	}
	if peer != nil && peer.Node != nil && peer.Node.IsTagged() {
		return refuseTagged
	}
	// Without the node, the tag check above cannot be enforced.
	if peer == nil || peer.Node == nil || peer.UserProfile == nil || peer.UserProfile.LoginName == "" {
		return refuseProfile
	}
	if peer.UserProfile.LoginName != a.login {
		return refuseLogin
	}
	if r.Host != a.host && r.Host != a.host+":443" {
		return refuseHost
	}
	if origins := r.Header.Values("Origin"); len(origins) != 0 && (len(origins) != 1 || origins[0] != "https://"+a.host) {
		return refuseOrigin
	}
	return ""
}

type tailnetConfig struct {
	hostname, login, keyFile, dir string
	ephemeral, logoutOnClose      bool
	publishEndpoint               bool
}

type tailnetError string

func (e tailnetError) Error() string { return string(e) }

const (
	errOwnerLogin   tailnetError = "tailnet_owner_login_invalid: --owner-login must be a nonempty tailnet login without whitespace"
	errNodeHostname tailnetError = "tailnet_hostname_invalid: --tailnet-hostname must be one lowercase DNS label"
	errNodeDir      tailnetError = "tsnet_state_dir_invalid: --tsnet-state-dir must be an absolute, private (0700) directory outside the state and backup roots"
	errAuthKeyFile  tailnetError = "tailnet_auth_key_file_invalid: --auth-key-file must be an absolute path to a readable, private regular file"
	errAuthKeyMode  tailnetError = "tailnet_auth_key_file_permissions: auth-key file must not allow group or other access"
	errAuthKey      tailnetError = "tailnet_auth_key_invalid: file must contain one Tailscale auth key"
	errNodeStart    tailnetError = "tsnet_start_failed: check node enrollment, auth key, and tailnet connectivity"
	errNodeHTTPS    tailnetError = "tsnet_https_unavailable: enable MagicDNS and HTTPS certificates on the tailnet"
	errNodeListen   tailnetError = "tsnet_listen_failed: could not start private HTTPS on port 443"
	errPeerAPI      tailnetError = "tsnet_peerapi_compiled_in: build derbyd with -tags ts_omit_peerapiserver"
	errNodeCert     tailnetError = "tsnet_cert_unavailable: the node's HTTPS certificate could not be issued"
	errNodeClose    tailnetError = "tsnet_close_failed: could not shut down the tailnet node"
)

var hostnameLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (c tailnetConfig) validate(roots config.RootsConfig) (string, error) {
	if c.login == "" || strings.IndexFunc(c.login, spaceOrControl) >= 0 {
		return "", errOwnerLogin
	}
	if !hostnameLabel.MatchString(c.hostname) {
		return "", errNodeHostname
	}
	if !filepath.IsAbs(c.dir) {
		return "", errNodeDir
	}
	dir, err := resolvePath(c.dir)
	if err != nil {
		return "", errNodeDir
	}
	for _, root := range []string{roots.StateRoot, roots.BackupRoot} {
		if root == "" {
			continue
		}
		resolved, err := resolvePath(root)
		if err != nil || containsPath(resolved, dir) || containsPath(dir, resolved) {
			return "", errNodeDir
		}
	}
	return dir, nil
}

func (c tailnetConfig) prepare(roots config.RootsConfig, logs io.Writer) (func(context.Context) (ingress, error), error) {
	dir, err := c.validate(roots)
	if err != nil {
		return nil, err
	}
	key, err := readAuthKey(c.keyFile)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errNodeDir
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode() != os.ModeDir|0o700 {
		return nil, errNodeDir
	}
	log := slog.New(slog.NewTextHandler(logs, nil))
	return func(ctx context.Context) (ingress, error) {
		// PeerAPI is a second tailnet listener outside the owner check, and
		// Tailscale can only remove it at compile time.
		if buildfeatures.HasPeerAPIServer {
			return ingress{}, errPeerAPI
		}
		lock, err := store.AcquireStateRootLock(dir)
		if err != nil {
			return ingress{}, errNodeDir
		}
		// tsnet otherwise buffers backend messages before its Logf callbacks;
		// registration errors may include credential material.
		logtail.Disable()
		envknob.Setenv("TS_DEBUG_REGISTER", "false")
		node := tsnetNode{&tsnet.Server{
			Dir: dir, Hostname: c.hostname, AuthKey: key, Ephemeral: c.ephemeral,
			ControlURL: ipn.DefaultControlURL,
			UserLogf:   func(string, ...any) {}, Logf: func(string, ...any) {},
		}}
		entry, err := openTailnet(ctx, node, c.login, log, c.logoutOnClose)
		if err != nil {
			return ingress{}, errors.Join(err, lock.Close())
		}
		closeNode := entry.closeNode
		endpoint := filepath.Join(dir, serviceEndpointName)
		if c.publishEndpoint {
			if err := writeManagedFileAtomic(endpoint, []byte(entry.url), 0o600); err != nil {
				return ingress{}, errors.Join(err, entry.Close(), closeNode(), lock.Close())
			}
		}
		entry.closeNode = func() error {
			var removeErr error
			if c.publishEndpoint {
				removeErr = removeManagedFileIfPresent(endpoint, 0o600)
			}
			return errors.Join(removeErr, closeNode(), lock.Close())
		}
		return entry, nil
	}, nil
}

// resolvePath follows links even when the last components do not exist yet.
func resolvePath(path string) (string, error) {
	path = filepath.Clean(path)
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) {
		return resolved, err
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", errNodeDir // refuse dangling links
	}
	parent, err := resolvePath(filepath.Dir(path))
	return filepath.Join(parent, filepath.Base(path)), err
}

func containsPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func spaceOrControl(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

func readAuthKey(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errAuthKeyFile
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", errAuthKeyFile
	}
	f := os.NewFile(uintptr(fd), "Tailscale auth key")
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o400 == 0 {
		return "", errAuthKeyFile
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errAuthKeyMode
	}
	const maxKeyFile = 8 << 10
	contents, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return "", errAuthKeyFile
	}
	key := strings.TrimSpace(string(contents))
	clear(contents)
	const prefix = "tskey-auth-"
	if len(contents) > maxKeyFile || len(key) <= len(prefix) || !strings.HasPrefix(key, prefix) || strings.IndexFunc(key, spaceOrControl) >= 0 {
		return "", errAuthKey
	}
	return key, nil
}

type tailnetNode interface {
	Up(context.Context) (*ipnstate.Status, error)
	ListenTLS(string, string) (net.Listener, error)
	LocalClient() (*local.Client, error)
	// CertPair obtains the node's certificate for domain, issuing one if
	// the node has none yet.
	CertPair(ctx context.Context, domain string) error
	Close() error
}

// tsnetNode adds certificate issuance to a tsnet.Server.
type tsnetNode struct{ *tsnet.Server }

func (n tsnetNode) CertPair(ctx context.Context, domain string) error {
	client, err := n.LocalClient()
	if err != nil {
		return err
	}
	_, _, err = client.CertPair(ctx, domain)
	return err
}

func openTailnet(ctx context.Context, node tailnetNode, login string, log *slog.Logger, logoutOnClose bool) (_ ingress, err error) {
	defer func() {
		if err != nil {
			_ = node.Close()
		}
	}()
	ready, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	status, err := node.Up(ready)
	if err != nil {
		return ingress{}, errNodeStart
	}
	if status.CurrentTailnet == nil || !status.CurrentTailnet.MagicDNSEnabled || len(status.CertDomains) != 1 {
		return ingress{}, errNodeHTTPS
	}
	// This is the assigned cert name, which can differ from the requested hostname.
	host := status.CertDomains[0]
	if !strings.HasSuffix(host, ".ts.net") {
		return ingress{}, errNodeHTTPS
	}
	client, err := node.LocalClient()
	if err != nil {
		return ingress{}, errNodeStart
	}
	// ListenTLS calls Up again without a context. In case the node goes
	// offline between calls, close the started node to unblock that wait.
	stopped := make(chan struct{})
	stop := context.AfterFunc(ready, func() { defer close(stopped); _ = node.Close() })
	ln, err := node.ListenTLS("tcp", ":443")
	if !stop() {
		<-stopped
		if ln != nil {
			_ = ln.Close()
		}
		return ingress{}, errNodeListen
	}
	if err != nil {
		return ingress{}, errNodeListen
	}
	// ListenTLS fetches the certificate lazily, on the first handshake. A new
	// node's first issuance can take minutes, and clients time out meanwhile,
	// so obtain it before the listener is announced as ready.
	issue, cancelIssue := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelIssue()
	if err := node.CertPair(issue, host); err != nil {
		_ = ln.Close()
		return ingress{}, errNodeCert
	}
	closeNode := func() error {
		var logoutErr error
		if logoutOnClose {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			logoutErr = client.Logout(ctx)
		}
		if err := node.Close(); err != nil || logoutErr != nil {
			return errNodeClose
		}
		return nil
	}
	return ingress{Listener: ln, owner: TailnetOwner{peers: client, login: login, host: host, log: log}, web: packagedWeb(), url: "https://" + host, closeNode: closeNode}, nil
}
