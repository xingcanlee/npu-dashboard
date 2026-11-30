package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/sshkey"
)

func writeTestKey(t *testing.T, path string) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sshkey.ProtectPrivateFile(path); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func startPoolTestSSHServer(t *testing.T, accepted ssh.PublicKey) (string, *atomic.Int32, func()) {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			if string(pub.Marshal()) == string(accepted.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unauthorized key")
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var accepts atomic.Int32
	var connsMu sync.Mutex
	var activeConns []*ssh.ServerConn

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					_ = raw.Close()
					return
				}
				connsMu.Lock()
				activeConns = append(activeConns, sconn)
				connsMu.Unlock()
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					go func() {
						defer channel.Close()
						for req := range requests {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							var payload struct{ Command string }
							if ssh.Unmarshal(req.Payload, &payload) != nil {
								return
							}
							_ = req.Reply(true, nil)
							if payload.Command == "printf 'NPU_CONSOLE_AUTH_OK\\n'" {
								_, _ = channel.Write([]byte("NPU_CONSOLE_AUTH_OK\n"))
							} else {
								_, _ = channel.Write([]byte("OK:" + payload.Command + "\n"))
							}
							_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}()
				}
			}()
		}
	}()

	dropAll := func() {
		connsMu.Lock()
		list := append([]*ssh.ServerConn(nil), activeConns...)
		activeConns = nil
		connsMu.Unlock()
		for _, sc := range list {
			_ = sc.Close()
		}
	}
	return ln.Addr().String(), &accepts, dropAll
}

func TestPoolReusesConnectionAndReconnectsWhenDropped(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	signer := writeTestKey(t, keyPath)
	addr, accepts, dropAll := startPoolTestSSHServer(t, signer.PublicKey())
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)

	dev := model.Device{
		ID:       "dev-1",
		Name:     "node-1",
		Host:     host,
		Port:     port,
		Username: "ops",
		KeyPath:  keyPath,
		Enabled:  true,
	}

	pool := NewPool(time.Minute)
	defer pool.Close()

	// 1. Two sequential probe cycles should reuse a single TCP/SSH connection.
	for i := 0; i < 2; i++ {
		cli, err := pool.ConnectDevice(context.Background(), dev)
		if err != nil {
			t.Fatalf("ConnectDevice #%d failed: %v", i+1, err)
		}
		out, _, err := cli.Run(context.Background(), "ping", 5*time.Second)
		_ = cli.Close()
		if err != nil || strings.TrimSpace(out) != "OK:ping" {
			t.Fatalf("Run #%d failed: out=%q err=%v", i+1, out, err)
		}
	}
	if got := accepts.Load(); got != 1 {
		t.Fatalf("expected 1 SSH handshake for reused pool connection, got %d", got)
	}

	// 2. Drop the server-side connection; next Run on reused client must transparently reconnect.
	dropAll()
	time.Sleep(30 * time.Millisecond)

	cli, err := pool.ConnectDevice(context.Background(), dev)
	if err != nil {
		t.Fatalf("ConnectDevice after drop failed: %v", err)
	}
	out, _, err := cli.Run(context.Background(), "after-drop", 5*time.Second)
	_ = cli.Close()
	if err != nil || strings.TrimSpace(out) != "OK:after-drop" {
		t.Fatalf("Run after drop failed: out=%q err=%v", out, err)
	}
	if got := accepts.Load(); got != 2 {
		t.Fatalf("expected 2 SSH handshakes after reconnect, got %d", got)
	}

	// 3. EvictDevice forces a new connection next time.
	pool.EvictDevice(dev.ID)
	cli2, err := pool.ConnectDevice(context.Background(), dev)
	if err != nil {
		t.Fatalf("ConnectDevice after evict failed: %v", err)
	}
	_ = cli2.Close()
	if got := accepts.Load(); got != 3 {
		t.Fatalf("expected 3 SSH handshakes after EvictDevice, got %d", got)
	}
}

func TestVerifyKeysConnectionTriesBatchInSingleHandshake(t *testing.T) {
	dir := t.TempDir()
	wrong1 := filepath.Join(dir, "id_wrong1")
	writeTestKey(t, wrong1)
	good := filepath.Join(dir, "id_good")
	signer := writeTestKey(t, good)
	wrong2 := filepath.Join(dir, "id_wrong2")
	writeTestKey(t, wrong2)

	addr, accepts, _ := startPoolTestSSHServer(t, signer.PublicKey())
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)

	dev := model.Device{
		ID:       "dev-multi",
		Name:     "node-multi",
		Host:     host,
		Port:     port,
		Username: "ops",
		Enabled:  true,
	}

	res, picked, err := VerifyKeysConnection(context.Background(), dev, []string{wrong1, good, wrong2}, "")
	if err != nil {
		t.Fatalf("VerifyKeysConnection failed: %v", err)
	}
	if picked != good {
		t.Fatalf("picked key = %q, want %q", picked, good)
	}
	if res.Fingerprint == "" {
		t.Fatal("expected non-empty host key fingerprint")
	}
	if got := accepts.Load(); got != 1 {
		t.Fatalf("expected 1 SSH handshake for batch of 3 keys, got %d", got)
	}
}
