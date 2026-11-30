// Package probe orchestrates one device inspection: a single SSH session
// collects the system, NPU, container and disk facts, and this package
// splits them into sections and turns them into a model.DeviceStatus.
package probe

import (
	"strings"
)

// probeCommand is the one script a probe runs. Its sections, marked with
// @@tags, cover hostname and OS facts, the SoC files, the DMI product
// names, npu-smi info, the board info, npu-smi's own latency, docker ps,
// df, and the end marker.
const probeCommand = `export LANG=C; export LC_ALL=C
echo '@@M'
echo "HOST=$(hostname 2>/dev/null)"
echo "OS=$(grep '^PRETTY_NAME=' /etc/os-release 2>/dev/null | cut -d= -f2- | tr -d '\"')"
echo "KERNEL=$(uname -r 2>/dev/null)"
echo "UPTIME=$(cut -d' ' -f1 /proc/uptime 2>/dev/null)"
echo "LOAD=$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
echo "CPUS=$(nproc 2>/dev/null)"
echo "MEM=$(free -m 2>/dev/null | awk 'NR==2{print $2, $3, $4, $5, $6, $7}')"
echo '@@S'
cat /etc/vaws/host-info.json 2>/dev/null
grep -hE 'VAWS_NPU_SOC|SOC_VERSION' /etc/profile.d/vaws-ascend-env.sh 2>/dev/null
echo '@@P'
cat /sys/class/dmi/id/product_name 2>/dev/null
cat /sys/class/dmi/id/board_name 2>/dev/null
echo '@@N'
_nsmi=$(command -v npu-smi 2>/dev/null)
[ -x "$_nsmi" ] || _nsmi=/usr/local/bin/npu-smi
[ -x "$_nsmi" ] || _nsmi=/usr/local/sbin/npu-smi
_t0=0
_t1=0
_nsmi_out=""
if [ -x "$_nsmi" ]; then
  _t0=$(date +%s%N 2>/dev/null || echo 0)
  _nsmi_out=$("$_nsmi" info 2>&1)
  _t1=$(date +%s%N 2>/dev/null || echo 0)
  printf '%s\n' "$_nsmi_out"
else
  echo "npu-smi not found"
fi
echo '@@C'
if [ -x "$_nsmi" ]; then "$_nsmi" info -t board -i 0 -c 0 2>/dev/null | head -12; fi
echo '@@T'
if [ "${_t1:-0}" -gt "${_t0:-0}" 2>/dev/null; then echo $(( (_t1-_t0)/1000000 )); fi
echo '@@D'
docker ps -a --no-trunc --format '{{.ID}}#{{.Names}}#{{.Status}}#{{.Image}}#' 2>/dev/null
echo '@@F'
df -hP 2>&1
echo '@@G'
if [ -n "$_nsmi_out" ]; then
  _pids=$(printf '%s\n' "$_nsmi_out" | awk -F'|' 'NF>=5 {c1=$2; gsub(/^[ \t\r]+|[ \t\r]+$/, "", c1); c2=$3; gsub(/^[ \t\r]+|[ \t\r]+$/, "", c2); if (c2 ~ /^[0-9]+$/ && (c1 ~ /^[0-9]+$/ || c1 ~ /^[0-9]+[ \t]+[0-9]+$/)) print c2}' | sort -u | head -n 200)
  for _p in $_pids; do
    echo "PIDREC|$_p|$(cat /proc/$_p/comm 2>/dev/null)|$(cat /proc/$_p/cgroup 2>/dev/null | tr '\n' ' ')"
  done
fi
echo '@@E'
`

// extraContainersCommand lists the containers of the private docker
// sockets and of containerd, whose processes the first listing does not
// know about.
const extraContainersCommand = `for _s in /tmp/*/docker.sock /run/*/docker.sock; do
  [ -S "$_s" ] || continue
  [ "$_s" = /run/docker.sock ] && continue
  DOCKER_HOST=unix://$_s docker ps -a --no-trunc --format '{{.ID}}#{{.Names}}#{{.Status}}#{{.Image}}#'"$_s" 2>/dev/null
done
echo '@@CRICTL'
crictl ps --no-trunc -o json 2>/dev/null | head -c 600000
`

// SplitProbeSections splits the probe output at its @@tags into a map of
// the sections it knows; @@E ends the record and everything after it is
// ignored.
func SplitProbeSections(text string) map[string]string {
	out := map[string]string{
		"M": "", "S": "", "P": "", "N": "", "C": "", "T": "", "D": "", "F": "", "G": "",
	}
	current := ""
	var builder strings.Builder
	flush := func() {
		if current != "" {
			out[current] = strings.TrimSpace(builder.String())
			builder.Reset()
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) == 3 && strings.HasPrefix(trimmed, "@@") {
			tag := trimmed[2:]
			if tag == "E" {
				flush()
				current = ""
				continue
			}
			if _, ok := out[tag]; ok {
				flush()
				current = tag
				continue
			}
		}
		if current != "" {
			builder.WriteString(line)
			builder.WriteByte('\n')
		}
	}
	flush()
	return out
}

func nonEmptyLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if value := strings.TrimSpace(line); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func firstLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		return text[:idx]
	}
	return text
}

func uniqueStrings(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
