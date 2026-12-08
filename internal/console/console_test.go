package console

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/remote"
	"npu-dashboard/internal/sshkey"
)

func writeKey(t *testing.T, path string) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sshkey.ProtectPrivateFile(path); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// localSSH only accepts a known key and the read-only authentication
// check. It never receives an upload or a real machine address.
func localSSH(t *testing.T, accepted ssh.PublicKey) (string, ssh.PublicKey, *[]string, *sync.Mutex) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
		if string(pub.Marshal()) == string(accepted.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("wrong key")
	}}
	server.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	commands := []string{}
	mu := &sync.Mutex{}
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(raw, server)
				if err != nil {
					raw.Close()
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						ch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					for request := range requests {
						if request.Type != "exec" {
							request.Reply(false, nil)
							continue
						}
						var payload struct{ Command string }
						if ssh.Unmarshal(request.Payload, &payload) != nil {
							channel.Close()
							break
						}
						mu.Lock()
						commands = append(commands, payload.Command)
						mu.Unlock()
						request.Reply(true, nil)
						if payload.Command == "printf 'NPU_CONSOLE_AUTH_OK\\n'" {
							channel.Write([]byte("NPU_CONSOLE_AUTH_OK\n"))
						}
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						channel.Close()
						break
					}
				}
			}()
		}
	}()
	return listener.Addr().String(), signer.PublicKey(), &commands, mu
}

func TestVerifyFindsPreviouslyAuthorizedLocalKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	wrong := filepath.Join(dir, "id_wrong")
	writeKey(t, wrong)
	correct := filepath.Join(dir, "id_correct")
	accepted := writeKey(t, correct)
	address, _, commands, mu := localSSH(t, accepted.PublicKey())
	host, portText, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(portText)
	store, err := config.NewStore(filepath.Join(home, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(store)
	view, err := c.SaveDevice(model.DeviceInput{Name: "existing-server", Host: host, Port: port, Username: "ops", KeyPath: wrong, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifyDevice(view.Device.ID); err != nil {
		t.Fatal(err)
	}
	device, _ := store.Device(view.Device.ID)
	if !device.KeyInstalled || device.KeyPath != correct {
		t.Fatalf("did not retain authorized key: %+v", device)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*commands) != 1 || (*commands)[0] != "printf 'NPU_CONSOLE_AUTH_OK\\n'" {
		t.Fatalf("verification must not install a key: %q", *commands)
	}
	if events := store.Activity(); len(events) != 1 || strings.Contains(events[0].Message, "追加") {
		t.Fatalf("incorrect installation claim: %+v", events)
	}
}

func TestSaveDeviceFallsBackWhenDefaultKeyWasDeleted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	first, err := sshkey.CreateKey("default_key", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := sshkey.CreateKey("fallback_key", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(filepath.Join(home, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	settings := store.Settings()
	settings.DefaultKeyPath = first.Path
	// SaveSettings validates while the key still exists, then the test removes
	// it to model a key deleted outside the application.
	if _, err := store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first.Path + ".pub"); err != nil {
		t.Fatal(err)
	}
	c := New(store)
	view, err := c.SaveDevice(model.DeviceInput{Host: "192.0.2.10", Username: "ops", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.Device.KeyPath != second.Path {
		t.Fatalf("key path=%q, want fallback %q", view.Device.KeyPath, second.Path)
	}
}

func TestImportedProfileUsesExistingSystemSSHLogin(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH is not installed")
	}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "identity")
	accepted := writeKey(t, keyPath)
	address, hostKey, _, _ := localSSH(t, accepted.PublicKey())
	host, port, _ := net.SplitHostPort(address)
	known := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(known, []byte(knownhosts.Line([]string{address}, hostKey)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	data := "Host already-configured\n HostName " + host + "\n Port " + port + "\n User ops\n IdentitiesOnly yes\n IdentityFile \"" + filepath.ToSlash(keyPath) + "\"\n UserKnownHostsFile \"" + filepath.ToSlash(known) + "\"\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sshkey.ProtectPrivateFile(path); err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(filepath.Join(dir, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(store)
	hosts, err := c.DiscoverSSHHosts(path)
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts=%+v err=%v", hosts, err)
	}
	view, err := c.SaveDevice(model.DeviceInput{Name: "imported", SSHProfile: hosts[0].Profile, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifyDevice(view.Device.ID); err != nil {
		t.Fatal(err)
	}
	device, _ := store.Device(view.Device.ID)
	if !device.KeyInstalled || device.KeyPath != "" || device.SSHProfile.ConfigPath != path {
		t.Fatalf("profile not retained: %+v", device)
	}
	hosts, err = c.DiscoverSSHHosts(path)
	if err != nil || !hosts[0].Existing {
		t.Fatalf("duplicate was not recognized: %+v %v", hosts, err)
	}
	// The same transport remains usable by later read-only probes.
	client, err := remote.ConnectDevice(context.Background(), device)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	out, _, err := client.Run(context.Background(), "printf 'NPU_CONSOLE_AUTH_OK\\n'", 5*time.Second)
	if err != nil || strings.TrimSpace(out) != "NPU_CONSOLE_AUTH_OK" {
		t.Fatalf("later probe transport failed: %q %v", out, err)
	}
	if err := os.WriteFile(known, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.VerifyProfile(context.Background(), device); err == nil {
		t.Fatal("imported profile accepted an untrusted host key")
	}
}

func localMultiKeySSH(t *testing.T, accepted ssh.PublicKey) string {
	t.Helper()
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaSigner, err := ssh.NewSignerFromKey(rsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edSigner, err := ssh.NewSignerFromKey(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
		if string(pub.Marshal()) == string(accepted.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("wrong key")
	}}
	server.AddHostKey(rsaSigner)
	server.AddHostKey(edSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(raw, server)
				if err != nil {
					raw.Close()
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						ch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						return
					}
					for request := range requests {
						if request.Type != "exec" {
							request.Reply(false, nil)
							continue
						}
						var payload struct{ Command string }
						if ssh.Unmarshal(request.Payload, &payload) != nil {
							channel.Close()
							break
						}
						request.Reply(true, nil)
						if payload.Command == "printf 'NPU_CONSOLE_AUTH_OK\\n'" {
							channel.Write([]byte("NPU_CONSOLE_AUTH_OK\n"))
						}
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						channel.Close()
						break
					}
				}
			}()
		}
	}()
	return listener.Addr().String()
}

func TestVerifySyncsSystemKnownHostsAndResetRemovesIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(sshDir, "id_ed25519")
	accepted := writeKey(t, keyPath)
	address := localMultiKeySSH(t, accepted.PublicKey())
	host, portText, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(portText)

	store, err := config.NewStore(filepath.Join(home, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := New(store)
	view, err := c.SaveDevice(model.DeviceInput{
		Name:     "sync-host",
		Host:     host,
		Port:     port,
		Username: "ops",
		KeyPath:  keyPath,
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifyDevice(view.Device.ID); err != nil {
		t.Fatal(err)
	}

	knownPath := filepath.Join(sshDir, "known_hosts")
	raw, err := os.ReadFile(knownPath)
	if err != nil {
		t.Fatalf("expected %s to be created: %v", knownPath, err)
	}
	if !strings.Contains(string(raw), knownhosts.Normalize(address)) {
		t.Fatalf("known_hosts missing %s:\n%s", knownhosts.Normalize(address), string(raw))
	}

	if sshBin, err := exec.LookPath("ssh"); err == nil {
		runDirectSSH := func() ([]byte, error) {
			args := []string{
				"-T", "-n",
				"-o", "BatchMode=yes",
				"-o", "StrictHostKeyChecking=yes",
				"-o", "GlobalKnownHostsFile=none",
				"-o", "IdentitiesOnly=yes",
				"-i", keyPath,
				"-p", portText,
			}
			// Windows OpenSSH resolves ~/.ssh/known_hosts via the OS user profile API
			// rather than USERPROFILE/HOME, so point it at the test known_hosts file on Windows.
			if runtime.GOOS == "windows" {
				cfgPath := filepath.Join(home, "ssh_config")
				cfgBody := "UserKnownHostsFile \"" + filepath.ToSlash(knownPath) + "\"\n"
				if wErr := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); wErr != nil {
					t.Fatal(wErr)
				}
				args = append([]string{"-F", cfgPath}, args...)
			}
			args = append(args, "ops@"+host, "printf 'NPU_CONSOLE_AUTH_OK\\n'")
			return exec.Command(sshBin, args...).CombinedOutput()
		}

		out, err := runDirectSSH()
		if err != nil {
			t.Fatalf("direct ssh with synced known_hosts failed: %v\nout=%s", err, string(out))
		}
		if strings.TrimSpace(string(out)) != "NPU_CONSOLE_AUTH_OK" {
			t.Fatalf("unexpected ssh output: %q", string(out))
		}

		if _, err := c.ResetHostFingerprint(view.Device.ID); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(knownPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(after), knownhosts.Normalize(address)) {
			t.Fatalf("expected ResetHostFingerprint to remove %s from known_hosts:\n%s", knownhosts.Normalize(address), string(after))
		}
		if out, err := runDirectSSH(); err == nil {
			t.Fatalf("expected ssh to fail after ResetHostFingerprint, got out=%q", string(out))
		}
		return
	}

	if _, err := c.ResetHostFingerprint(view.Device.ID); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(knownPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), knownhosts.Normalize(address)) {
		t.Fatalf("expected ResetHostFingerprint to remove %s from known_hosts:\n%s", knownhosts.Normalize(address), string(after))
	}
}
