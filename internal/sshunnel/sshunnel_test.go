package sshunnel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestConfigEnabledAndValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		enabled bool
		wantErr bool
	}{
		{name: "zero config disabled", cfg: Config{}},
		{name: "blank host disabled", cfg: Config{Host: "   "}},
		{name: "missing user", cfg: Config{Host: "db.example.com", Password: "pw"}, enabled: true, wantErr: true},
		{name: "missing auth", cfg: Config{Host: "db.example.com", User: "alice"}, enabled: true, wantErr: true},
		{name: "invalid port", cfg: Config{Host: "db.example.com", Port: "70000", User: "alice", Password: "pw"}, enabled: true, wantErr: true},
		{name: "non numeric port", cfg: Config{Host: "db.example.com", Port: "ssh", User: "alice", Password: "pw"}, enabled: true, wantErr: true},
		{name: "password auth", cfg: Config{Host: "db.example.com", Port: "2222", User: "alice", Password: "pw"}, enabled: true},
		{name: "key auth", cfg: Config{Host: "db.example.com", User: "alice", KeyPath: "/tmp/key"}, enabled: true},
		{name: "trimmed host enabled", cfg: Config{Host: " db.example.com ", User: "alice", Password: "pw"}, enabled: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.Enabled(); got != tc.enabled {
				t.Fatalf("Enabled() = %v, want %v", got, tc.enabled)
			}
			err := tc.cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("Validate() = nil, want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

func TestStartValidationErrors(t *testing.T) {
	base := Config{Host: "127.0.0.1", User: "alice", Password: "pw"}

	if _, err := Start(context.Background(), Config{}, "127.0.0.1", "3306"); err == nil {
		t.Fatal("Start with disabled config: want error")
	}
	if _, err := Start(context.Background(), base, "", "3306"); err == nil {
		t.Fatal("Start with blank remote host: want error")
	}
	for _, port := range []string{"", "0", "65536", "abc"} {
		if _, err := Start(context.Background(), base, "127.0.0.1", port); err == nil {
			t.Fatalf("Start with remote port %q: want error", port)
		}
	}

	missingKey := base
	missingKey.Password = ""
	missingKey.KeyPath = filepath.Join(t.TempDir(), "missing-key")
	if _, err := Start(context.Background(), missingKey, "127.0.0.1", "3306"); err == nil {
		t.Fatal("Start with missing private key: want error")
	}
}

func TestTunnelPasswordForwarding(t *testing.T) {
	echoHost, echoPort := startEchoServer(t)
	_, hostKey := newEd25519Signer(t)

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() == "alice" && string(password) == "secret" {
				return nil, nil
			}
			return nil, errors.New("invalid credentials")
		},
	}
	serverConfig.AddHostKey(hostKey)
	sshPort := startTestSSHServer(t, serverConfig)

	cfg := Config{
		Host:            "127.0.0.1",
		Port:            sshPort,
		User:            "alice",
		Password:        "secret",
		KnownHostsPath:  filepath.Join(t.TempDir(), "unused-known-hosts"),
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
		Timeout:         5 * time.Second,
	}
	tunnel, err := Start(context.Background(), cfg, echoHost, echoPort)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	if tunnel.Host() != "127.0.0.1" {
		t.Fatalf("Host() = %q, want 127.0.0.1", tunnel.Host())
	}
	port, err := strconv.Atoi(tunnel.Port())
	if err != nil || port <= 0 || port > 65535 {
		t.Fatalf("Port() = %q, want valid decimal port", tunnel.Port())
	}
	if tunnel.Addr() != net.JoinHostPort(tunnel.Host(), tunnel.Port()) {
		t.Fatalf("Addr() = %q, want JoinHostPort(Host, Port)", tunnel.Addr())
	}

	conn, err := net.DialTimeout("tcp", tunnel.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}

	payload := []byte("hello through the tunnel")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write through tunnel: %v", err)
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		if err := tcpConn.CloseWrite(); err != nil {
			t.Fatalf("CloseWrite: %v", err)
		}
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read through tunnel: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("roundtrip = %q, want %q", got, payload)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close local conn: %v", err)
	}

	if err := tunnel.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := tunnel.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if conn, err := net.DialTimeout("tcp", tunnel.Addr(), time.Second); err == nil {
		conn.Close()
		t.Fatal("dialing tunnel Addr after Close succeeded, want failure")
	}
}

func TestTunnelPublicKeyAuth(t *testing.T) {
	echoHost, echoPort := startEchoServer(t)
	_, hostKey := newEd25519Signer(t)
	clientPriv, clientSigner := newEd25519Signer(t)

	serverConfig := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() == "alice" && bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unexpected public key")
		},
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return nil, errors.New("password auth disabled")
		},
	}
	serverConfig.AddHostKey(hostKey)
	sshPort := startTestSSHServer(t, serverConfig)

	keyDir := t.TempDir()
	plainKeyPath := filepath.Join(keyDir, "id_ed25519")
	writePrivateKey(t, plainKeyPath, clientPriv, "")
	encryptedKeyPath := filepath.Join(keyDir, "id_ed25519_enc")
	const passphrase = "key-passphrase"
	writePrivateKey(t, encryptedKeyPath, clientPriv, passphrase)

	tests := []struct {
		name     string
		keyPath  string
		password string
	}{
		{name: "plain key", keyPath: plainKeyPath},
		{name: "encrypted key", keyPath: encryptedKeyPath, password: passphrase},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				Host:            "127.0.0.1",
				Port:            sshPort,
				User:            "alice",
				Password:        tc.password,
				KeyPath:         tc.keyPath,
				HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
				Timeout:         5 * time.Second,
			}
			tunnel, err := Start(context.Background(), cfg, echoHost, echoPort)
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}

			conn, err := net.DialTimeout("tcp", tunnel.Addr(), 5*time.Second)
			if err != nil {
				tunnel.Close()
				t.Fatalf("dial tunnel: %v", err)
			}
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				conn.Close()
				tunnel.Close()
				t.Fatalf("set deadline: %v", err)
			}
			if _, err := conn.Write([]byte("ping")); err != nil {
				conn.Close()
				tunnel.Close()
				t.Fatalf("write: %v", err)
			}
			buf := make([]byte, 4)
			if _, err := io.ReadFull(conn, buf); err != nil {
				conn.Close()
				tunnel.Close()
				t.Fatalf("read: %v", err)
			}
			if string(buf) != "ping" {
				conn.Close()
				tunnel.Close()
				t.Fatalf("echo = %q, want ping", buf)
			}
			conn.Close()
			if err := tunnel.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}
		})
	}
}

func TestTunnelKnownHostsVerification(t *testing.T) {
	echoHost, echoPort := startEchoServer(t)
	_, hostKey := newEd25519Signer(t)
	_, otherKey := newEd25519Signer(t)

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() == "alice" && string(password) == "secret" {
				return nil, nil
			}
			return nil, errors.New("invalid credentials")
		},
	}
	serverConfig.AddHostKey(hostKey)
	sshPort := startTestSSHServer(t, serverConfig)

	base := Config{
		Host:     "127.0.0.1",
		Port:     sshPort,
		User:     "alice",
		Password: "secret",
		Timeout:  5 * time.Second,
	}

	knownHostsLine := func(key ssh.Signer) string {
		return fmt.Sprintf("[%s]:%s %s", "127.0.0.1", sshPort, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key.PublicKey()))))
	}

	t.Run("valid known_hosts", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(path, []byte(knownHostsLine(hostKey)+"\n"), 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		cfg := base
		cfg.KnownHostsPath = path
		tunnel, err := Start(context.Background(), cfg, echoHost, echoPort)
		if err != nil {
			t.Fatalf("Start() with matching known_hosts error = %v", err)
		}
		if err := tunnel.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	})

	t.Run("missing known_hosts", func(t *testing.T) {
		cfg := base
		cfg.KnownHostsPath = filepath.Join(t.TempDir(), "missing_known_hosts")
		_, err := Start(context.Background(), cfg, echoHost, echoPort)
		if err == nil {
			t.Fatal("Start() with missing known_hosts succeeded, want error")
		}
		assertHostKeyError(t, err)
	})

	t.Run("empty known_hosts", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		cfg := base
		cfg.KnownHostsPath = path
		_, err := Start(context.Background(), cfg, echoHost, echoPort)
		if err == nil {
			t.Fatal("Start() with empty known_hosts succeeded, want error")
		}
		assertHostKeyError(t, err)
	})

	t.Run("mismatched known_hosts", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(path, []byte(knownHostsLine(otherKey)+"\n"), 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		cfg := base
		cfg.KnownHostsPath = path
		_, err := Start(context.Background(), cfg, echoHost, echoPort)
		if err == nil {
			t.Fatal("Start() with mismatched known_hosts succeeded, want error")
		}
		assertHostKeyError(t, err)
	})
}

func assertHostKeyError(t *testing.T, err error) {
	t.Helper()
	msg := err.Error()
	if !strings.Contains(msg, "ssh-keyscan") {
		t.Fatalf("error %q does not suggest ssh-keyscan", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "host key") && !strings.Contains(strings.ToLower(msg), "known_hosts") {
		t.Fatalf("error %q does not explain host key verification", msg)
	}
}

func newEd25519Signer(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("create ssh signer: %v", err)
	}
	return priv, signer
}

func writePrivateKey(t *testing.T, path string, key ed25519.PrivateKey, passphrase string) {
	t.Helper()
	var (
		block *pem.Block
		err   error
	)
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(key, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write private key: %v", err)
	}
}

func startEchoServer(t *testing.T) (host, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo server: %v", err)
	}
	host, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		ln.Close()
		t.Fatalf("split echo address: %v", err)
	}

	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		conns      = make(map[net.Conn]struct{})
		acceptDone = make(chan struct{})
	)
	go func() {
		defer close(acceptDone)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[conn] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, conn)
					mu.Unlock()
					conn.Close()
				}()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()

	t.Cleanup(func() {
		ln.Close()
		<-acceptDone
		mu.Lock()
		active := make([]net.Conn, 0, len(conns))
		for conn := range conns {
			active = append(active, conn)
		}
		mu.Unlock()
		for _, conn := range active {
			conn.Close()
		}
		wg.Wait()
	})
	return host, port
}

func startTestSSHServer(t *testing.T, serverConfig *ssh.ServerConfig) (port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh server: %v", err)
	}
	_, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		ln.Close()
		t.Fatalf("split ssh address: %v", err)
	}

	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		conns      = make(map[*ssh.ServerConn]struct{})
		acceptDone = make(chan struct{})
	)
	go func() {
		defer close(acceptDone)
		for {
			rawConn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(rawConn net.Conn) {
				defer wg.Done()
				serverConn, chans, reqs, err := ssh.NewServerConn(rawConn, serverConfig)
				if err != nil {
					rawConn.Close()
					return
				}
				mu.Lock()
				conns[serverConn] = struct{}{}
				mu.Unlock()

				var channelWG sync.WaitGroup
				defer func() {
					serverConn.Close()
					mu.Lock()
					delete(conns, serverConn)
					mu.Unlock()
					channelWG.Wait()
				}()

				go ssh.DiscardRequests(reqs)
				for newChannel := range chans {
					channelWG.Add(1)
					go func(newChannel ssh.NewChannel) {
						defer channelWG.Done()
						handleDirectTCPIP(newChannel)
					}(newChannel)
				}
			}(rawConn)
		}
	}()

	t.Cleanup(func() {
		ln.Close()
		<-acceptDone
		mu.Lock()
		active := make([]*ssh.ServerConn, 0, len(conns))
		for conn := range conns {
			active = append(active, conn)
		}
		mu.Unlock()
		for _, conn := range active {
			conn.Close()
		}
		wg.Wait()
	})
	return port
}

func handleDirectTCPIP(newChannel ssh.NewChannel) {
	if newChannel.ChannelType() != "direct-tcpip" {
		_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel type")
		return
	}
	var payload struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
		_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())
		return
	}

	target, err := net.Dial("tcp", net.JoinHostPort(payload.Host, strconv.FormatUint(uint64(payload.Port), 10)))
	if err != nil {
		_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	channel, channelReqs, err := newChannel.Accept()
	if err != nil {
		target.Close()
		return
	}
	go ssh.DiscardRequests(channelReqs)
	defer func() {
		channel.Close()
		target.Close()
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(target, channel)
		if cw, ok := target.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(channel, target)
		_ = channel.CloseWrite()
	}()
	wg.Wait()
}
