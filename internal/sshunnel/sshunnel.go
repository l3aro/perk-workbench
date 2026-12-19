// Package sshunnel provides a loopback TCP forwarder that tunnels
// connections to a remote host through an SSH server.
package sshunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	defaultPort    = "22"
	defaultTimeout = 10 * time.Second
)

// Config configures an SSH tunnel.
type Config struct {
	Host            string
	Port            string // blank => "22"
	User            string
	Password        string
	KeyPath         string        // private key file; "~" expansion supported
	KnownHostsPath  string        // blank => ~/.ssh/known_hosts
	Timeout         time.Duration // blank/<=0 => 10s
	HostKeyCallback ssh.HostKeyCallback
}

// Enabled reports whether an SSH host is configured.
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.Host) != ""
}

// Validate checks the SSH configuration that applies when the tunnel is enabled.
func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if strings.TrimSpace(c.User) == "" {
		return errors.New("ssh tunnel: user is required")
	}
	if port := strings.TrimSpace(c.Port); port != "" {
		if err := validatePort(port); err != nil {
			return fmt.Errorf("ssh tunnel: invalid port %q: %w", c.Port, err)
		}
	}
	if c.Password == "" && strings.TrimSpace(c.KeyPath) == "" {
		return errors.New("ssh tunnel: password or private key path is required")
	}
	return nil
}

// Tunnel is an established loopback TCP forwarder over an SSH connection.
type Tunnel struct {
	listener   net.Listener
	client     *ssh.Client
	remoteAddr string

	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	closed   bool
	closeErr error

	acceptDone chan struct{}
	handlers   sync.WaitGroup
	closeOnce  sync.Once
}

// Start establishes an SSH connection and starts forwarding local loopback
// connections to remoteHost:remotePort.
func Start(ctx context.Context, cfg Config, remoteHost, remotePort string) (*Tunnel, error) {
	if !cfg.Enabled() {
		return nil, errors.New("ssh tunnel: host is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	remoteHost = strings.TrimSpace(remoteHost)
	if remoteHost == "" {
		return nil, errors.New("ssh tunnel: remote host is required")
	}
	remotePort = strings.TrimSpace(remotePort)
	if err := validatePort(remotePort); err != nil {
		return nil, fmt.Errorf("ssh tunnel: invalid remote port %q: %w", remotePort, err)
	}

	host := strings.TrimSpace(cfg.Host)
	user := strings.TrimSpace(cfg.User)
	port := strings.TrimSpace(cfg.Port)
	if port == "" {
		port = defaultPort
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	authMethods, err := buildAuthMethods(cfg)
	if err != nil {
		return nil, err
	}
	hostKeyCallback, err := buildHostKeyCallback(cfg, host, port)
	if err != nil {
		return nil, err
	}

	sshConfig := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}

	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: timeout}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ssh tunnel: dial %s: %w", addr, err)
	}

	// Bound the handshake by the dial timeout.
	if err := rawConn.SetDeadline(time.Now().Add(timeout)); err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("ssh tunnel: set handshake deadline: %w", err)
	}

	cancelWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			rawConn.Close()
		case <-cancelWatch:
		}
	}()

	sshConn, chans, reqs, handshakeErr := ssh.NewClientConn(rawConn, addr, sshConfig)
	close(cancelWatch)
	<-watchDone
	if handshakeErr != nil {
		rawConn.Close()
		// A cancellation during the handshake is reported through ctx as well;
		// either way Start fails and cleans up.
		return nil, fmt.Errorf("ssh tunnel: handshake with %s: %w", addr, handshakeErr)
	}
	if err := ctx.Err(); err != nil {
		sshConn.Close()
		return nil, fmt.Errorf("ssh tunnel: %w", err)
	}
	if err := rawConn.SetDeadline(time.Time{}); err != nil {
		sshConn.Close()
		return nil, fmt.Errorf("ssh tunnel: clear handshake deadline: %w", err)
	}

	client := ssh.NewClient(sshConn, chans, reqs)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("ssh tunnel: listen on loopback: %w", err)
	}

	t := &Tunnel{
		listener:   listener,
		client:     client,
		remoteAddr: net.JoinHostPort(remoteHost, remotePort),
		conns:      make(map[net.Conn]struct{}),
		acceptDone: make(chan struct{}),
	}
	go t.acceptLoop()
	return t, nil
}

// Host returns the loopback host the tunnel listens on.
func (t *Tunnel) Host() string {
	return "127.0.0.1"
}

// Port returns the decimal port the tunnel listens on.
func (t *Tunnel) Port() string {
	_, port, err := net.SplitHostPort(t.listener.Addr().String())
	if err != nil {
		return ""
	}
	return port
}

// Addr returns the loopback address of the tunnel.
func (t *Tunnel) Addr() string {
	return net.JoinHostPort(t.Host(), t.Port())
}

// Close closes the listener, active forwarded connections and the SSH client.
// It is safe to call concurrently and more than once.
func (t *Tunnel) Close() error {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()

		var errs []error
		if err := t.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}

		t.mu.Lock()
		conns := make([]net.Conn, 0, len(t.conns))
		for conn := range t.conns {
			conns = append(conns, conn)
		}
		t.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}

		if err := t.client.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}

		<-t.acceptDone
		t.handlers.Wait()
		t.closeErr = errors.Join(errs...)
	})
	return t.closeErr
}

func (t *Tunnel) acceptLoop() {
	defer close(t.acceptDone)
	for {
		conn, err := t.listener.Accept()
		if err != nil {
			if t.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Temporary() {
				continue
			}
			return
		}

		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			_ = conn.Close()
			return
		}
		t.handlers.Add(1)
		t.mu.Unlock()

		go func() {
			defer t.handlers.Done()
			t.serve(conn)
		}()
	}
}

func (t *Tunnel) serve(local net.Conn) {
	remote, err := t.client.Dial("tcp", t.remoteAddr)
	if err != nil {
		_ = local.Close()
		return
	}

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = local.Close()
		_ = remote.Close()
		return
	}
	t.conns[local] = struct{}{}
	t.conns[remote] = struct{}{}
	t.mu.Unlock()

	defer func() {
		t.mu.Lock()
		delete(t.conns, local)
		delete(t.conns, remote)
		t.mu.Unlock()
		_ = local.Close()
		_ = remote.Close()
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(remote, local)
		closeWrite(remote)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(local, remote)
		closeWrite(local)
	}()
	wg.Wait()
}

func (t *Tunnel) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func buildAuthMethods(cfg Config) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod

	if keyPath := strings.TrimSpace(cfg.KeyPath); keyPath != "" {
		path, err := expandHome(keyPath)
		if err != nil {
			return nil, fmt.Errorf("ssh tunnel: resolve private key path: %w", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("ssh tunnel: read private key %s: %w", path, err)
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				if cfg.Password == "" {
					return nil, fmt.Errorf("ssh tunnel: private key %s is encrypted and no password was provided", path)
				}
				signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(cfg.Password))
			}
			if err != nil {
				return nil, fmt.Errorf("ssh tunnel: parse private key %s: %w", path, err)
			}
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if cfg.Password != "" {
		methods = append(methods, ssh.Password(cfg.Password))
	}
	if len(methods) == 0 {
		return nil, errors.New("ssh tunnel: password or private key path is required")
	}
	return methods, nil
}

func buildHostKeyCallback(cfg Config, host, port string) (ssh.HostKeyCallback, error) {
	if cfg.HostKeyCallback != nil {
		return cfg.HostKeyCallback, nil
	}

	knownHostsPath := strings.TrimSpace(cfg.KnownHostsPath)
	if knownHostsPath == "" {
		knownHostsPath = filepath.Join("~", ".ssh", "known_hosts")
	}
	path, err := expandHome(knownHostsPath)
	if err != nil {
		return nil, fmt.Errorf("ssh tunnel: resolve known_hosts path: %w", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, unknownHostKeyError(host, port, path,
				fmt.Errorf("known_hosts file %s does not exist", path))
		}
		return nil, fmt.Errorf("ssh tunnel: inspect known_hosts file %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, unknownHostKeyError(host, port, path,
			fmt.Errorf("known_hosts path %s is a directory", path))
	}
	if info.Size() == 0 {
		return nil, unknownHostKeyError(host, port, path,
			fmt.Errorf("known_hosts file %s is empty", path))
	}

	callback, err := knownhosts.New(path)
	if err != nil {
		return nil, unknownHostKeyError(host, port, path,
			fmt.Errorf("read known_hosts file %s: %w", path, err))
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := callback(hostname, remote, key); err != nil {
			return unknownHostKeyError(host, port, path, err)
		}
		return nil
	}, nil
}

func unknownHostKeyError(host, port, path string, cause error) error {
	return fmt.Errorf(
		"ssh tunnel: cannot verify host key for %s: %v; add the host key with `ssh-keyscan -p %s %s >> %s`",
		net.JoinHostPort(host, port), cause, port, host, path,
	)
}

func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("must be a number from 1 to 65535")
	}
	return nil
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
