package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestRunRemoteAbortsHangingNewSessionOnTimeout(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	srvCfg := &ssh.ServerConfig{NoClientAuth: true}
	srvCfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	testDone := make(chan struct{})
	defer close(testDone)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, chans, reqs, err := ssh.NewServerConn(conn, srvCfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for newCh := range chans {
			// Deliberately hang without calling Accept() or Reject() so client.NewSession() blocks.
			_ = newCh
			select {
			case <-time.After(5 * time.Second):
			case <-testDone:
			}
			return
		}
	}()

	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "root",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	start := time.Now()
	_, _, runErr := RunRemote(context.Background(), client, "echo hi", 150*time.Millisecond)
	elapsed := time.Since(start)
	if runErr == nil || ErrorKind(runErr) != "timeout" {
		t.Fatalf("expected timeout error, got %v (kind=%s)", runErr, ErrorKind(runErr))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("RunRemote hung too long: %v", elapsed)
	}
	<-serverDone
}
