package openssh

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/sshkey"
)

func TestDiscoverResolvesAliasesIncludesAndDefaults(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH is not installed")
	}
	dir := t.TempDir()
	included := filepath.Join(dir, "hosts with spaces.conf")
	if err := os.WriteFile(included, []byte("Host included-node\n HostName 192.0.2.31\n User researcher\n Port 2202\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	content := "Include \"" + filepath.ToSlash(included) + "\" # import aliases\n" +
		"Host training training-alt\n HostName 192.0.2.10\n User ops\n" +
		"Host *.lab !disabled.lab\n User ignored\n" +
		"Host *\n Port 2222\n User fallback\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, included} {
		if err := sshkey.ProtectPrivateFile(file); err != nil {
			t.Fatal(err)
		}
	}
	hosts, err := Discover(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 3 {
		t.Fatalf("hosts=%+v", hosts)
	}
	for _, host := range hosts {
		if host.Error != "" {
			t.Fatal(host.Error)
		}
		if host.Profile.Alias == "included-node" {
			if host.Username != "researcher" || host.Port != 2202 || host.Host != "192.0.2.31" {
				t.Fatalf("include=%+v", host)
			}
		} else if host.Username != "ops" || host.Port != 2222 || host.Host != "192.0.2.10" {
			t.Fatalf("resolved=%+v", host)
		}
	}
}

func TestAliasEnumerationHandlesCyclesAndPatterns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Include config\nHost = node-one node-two *.lab !ignored\n"), 0600); err != nil {
		t.Fatal(err)
	}
	aliases, err := readAliases(path, dir, dir, map[string]bool{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(aliases, ",") != "node-one,node-two" {
		t.Fatalf("aliases=%q", aliases)
	}
}

func TestAliasEnumerationResolvesRelativeIncludesFromEachConfig(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(nested, "leaf.conf")
	if err := os.WriteFile(leaf, []byte("Host nested-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child.conf")
	if err := os.WriteFile(child, []byte("Include nested/leaf.conf\nHost child-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Include child.conf\nHost root-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliases, err := readAliases(path, dir, dir, map[string]bool{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(aliases, ",") != "nested-node,child-node,root-node" {
		t.Fatalf("aliases=%q", aliases)
	}
}

func TestAliasEnumerationResolvesRelativeIncludesAgainstBaseDir(t *testing.T) {
	base := t.TempDir()
	// OpenSSH resolves relative Include patterns against ~/.ssh (base), even when
	// the Include directive appears inside a subdirectory file or custom -F file.
	fromBase := filepath.Join(base, "from-base.conf")
	if err := os.WriteFile(fromBase, []byte("Host base-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(base, "conf.d")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	subCfg := filepath.Join(sub, "sub.conf")
	if err := os.WriteFile(subCfg, []byte("Include from-base.conf\nHost sub-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	customCfg := filepath.Join(t.TempDir(), "custom_ssh_config")
	if err := os.WriteFile(customCfg, []byte("Include conf.d/*.conf\nHost root-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliases, err := readAliases(customCfg, base, base, map[string]bool{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(aliases, ",") != "base-node,sub-node,root-node" {
		t.Fatalf("aliases=%q, want base-node,sub-node,root-node", aliases)
	}
}

func TestProfileRejectsOptionLikeAlias(t *testing.T) {
	if err := ValidateProfile(model.SSHProfile{Alias: "-oProxyCommand=bad", ConfigPath: filepath.Join(t.TempDir(), "config")}); err == nil {
		t.Fatal("accepted an option as an SSH destination")
	}
}

func TestDiscoverResolvesManyAliasesConcurrently(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH is not installed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	var sb strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&sb, "Host node-%02d\n HostName 192.0.2.%d\n User ops\n Port %d\n", i, i, 2200+i)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sshkey.ProtectPrivateFile(path); err != nil {
		t.Fatal(err)
	}
	hosts, err := Discover(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 12 {
		t.Fatalf("hosts len = %d, want 12", len(hosts))
	}
	for i, h := range hosts {
		wantAlias := fmt.Sprintf("node-%02d", i+1)
		if h.Error != "" || h.Profile.Alias != wantAlias || h.Port != 2201+i {
			t.Fatalf("host[%d] = %+v, want alias %s port %d", i, h, wantAlias, 2201+i)
		}
	}
}
