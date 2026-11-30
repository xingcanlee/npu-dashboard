package probe

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/npu"
	"npu-dashboard/internal/remote"
)

var (
	npuNameRE   = regexp.MustCompile(`(?i)NPU Name\s*:\s*([A-Za-z0-9_]+)`)
	boardIDRE   = regexp.MustCompile(`(?i)Board ID\s*:\s*(0x[0-9A-Fa-f]+)`)
	cgroupCIDRE = regexp.MustCompile(`[0-9a-f]{64}`)
)

// ProbeDevice collects everything one inspection of a device can gather
// and returns it as a status, offline with the classified error when
// anything on the way failed.
func ProbeDevice(ctx context.Context, device model.Device) model.DeviceStatus {
	start := time.Now()
	status := model.DeviceStatus{
		ID: device.ID, Name: device.Name, Host: device.Host, Username: device.Username,
		Group: device.Group, Enabled: device.Enabled, State: "checking",
		CheckedAt:  model.Now(),
		Cards:      []model.CardStatus{},
		Chips:      []model.ChipStatus{},
		Processes:  []model.NpuProcess{},
		Containers: []model.ContainerInfo{},
		Disks:      []model.DiskInfo{},
	}
	client, err := remote.ConnectDevice(ctx, device)
	if err != nil {
		return offlineStatus(status, start, err)
	}
	defer client.Close()

	stdout, stderr, err := client.Run(ctx, probeCommand, 32*time.Second)
	if err != nil {
		return offlineStatus(status, start, err)
	}
	if !strings.Contains(stdout, "@@E") {
		message := remote.TrimForUI(stderr)
		if message == "" {
			message = "设备未返回完整巡检数据"
		}
		return offlineStatus(status, start, remote.NewError("remote", message, nil))
	}
	status.LatencyMS = time.Since(start).Milliseconds()

	sections := SplitProbeSections(stdout)
	parseMeta(&status, sections["M"])
	status.Soc = npu.ParseSoc(sections["S"])
	productLines := nonEmptyLines(sections["P"])
	if len(productLines) > 0 {
		status.HostProduct = productLines[0]
	}
	version, chips, processes := npu.ParseNpuSmi(sections["N"])
	status.NpuVersion = version
	status.Chips = chips
	status.Processes = processes
	if strings.Contains(strings.ToLower(sections["N"]), "npu-smi not found") ||
		strings.Contains(strings.ToLower(sections["N"]), "command not found") {
		status.Warnings = append(status.Warnings, "未找到 npu-smi，无法读取 NPU 状态")
	}

	board := sections["C"]
	if match := npuNameRE.FindStringSubmatch(board); len(match) > 1 {
		status.NpuName = match[1]
	}
	if match := boardIDRE.FindStringSubmatch(board); len(match) > 1 {
		status.BoardID = match[1]
	}
	status.NpuChip, status.NpuTflops, _ = npu.InferChipInfo(status.Soc, status.HostProduct, chips, status.NpuName, status.BoardID)
	if status.NpuName == "" && status.NpuChip != "" {
		status.NpuName = status.NpuChip
	}
	status.NpuSeries = npu.DetectSeries(status.NpuName, status.Soc, device.Name)
	if value := strings.TrimSpace(firstLine(sections["T"])); value != "" {
		status.NpuLatencyMS = int64(npu.Atoi(value))
	}

	status.Containers = npu.ParseDocker(sections["D"])
	status.Disks = npu.ParseDisks(sections["F"])
	if len(status.Processes) > 0 {
		status.Containers = enrichContainers(ctx, client, status.Processes, status.Containers)
		status.Processes = mapProcessOwners(ctx, client, status.Processes, status.Containers)
	}
	status.Cards = npu.BuildCards(status.Chips, status.Processes, nil)
	status.CardTotal = len(status.Cards)
	for _, card := range status.Cards {
		if card.Busy {
			status.CardBusy++
		} else {
			status.CardIdle++
		}
		if card.Mine {
			status.MineCards++
		}
		if card.OtherBusy {
			status.OtherBusy++
		}
		if npu.HealthRank(card.Health) >= 2 {
			status.Warnings = append(status.Warnings, fmt.Sprintf("NPU %d 状态为 %s", card.Index, card.Health))
		}
	}
	if len(status.Cards) == 0 {
		status.Problem = "没有解析到 NPU 卡片"
		status.Warnings = append(status.Warnings, status.Problem)
	}
	if status.NpuLatencyMS > 20000 {
		status.Problem = fmt.Sprintf("npu-smi 响应 %d 秒，超过 20 秒", status.NpuLatencyMS/1000)
		status.Warnings = append(status.Warnings, status.Problem)
	}
	for _, disk := range status.Disks {
		if disk.Percent >= 90 {
			status.Warnings = append(status.Warnings, fmt.Sprintf("%s 使用率 %d%%", disk.Mount, disk.Percent))
			break
		}
	}
	status.Warnings = uniqueStrings(status.Warnings)
	status.State = "online"
	if len(status.Warnings) > 0 {
		status.State = "warning"
	}
	status.Online = true
	return status
}

func offlineStatus(status model.DeviceStatus, start time.Time, err error) model.DeviceStatus {
	status.Online = false
	status.State = "offline"
	status.Error = remote.FriendlyError(err)
	status.ErrorKind = remote.ErrorKind(err)
	status.LatencyMS = time.Since(start).Milliseconds()
	status.CheckedAt = model.Now()
	return status
}

func parseMeta(status *model.DeviceStatus, text string) {
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "HOST":
			status.Hostname = value
		case "OS":
			status.OS = value
		case "KERNEL":
			status.Kernel = value
		case "UPTIME":
			status.Uptime = npu.HumanUptime(value)
		case "LOAD":
			status.Load1, status.Load5, status.Load15 = npu.ParseLoad(value)
		case "CPUS":
			status.CPUCount = npu.Atoi(value)
		case "MEM":
			status.MemTotalMB, status.MemUsedMB = npu.ParseMemory("Mem: " + value)
		}
	}
}

// enrichContainers adds the containers the plain docker ps could not see,
// when the processes on the NPU belong to container IDs it does not know.
func enrichContainers(ctx context.Context, client remote.Client, processes []model.NpuProcess, known []model.ContainerInfo) []model.ContainerInfo {
	byID := map[string]model.ContainerInfo{}
	for _, container := range known {
		byID[container.ID] = container
	}
	pids := []string{}
	for _, process := range processes {
		pids = append(pids, strconv.Itoa(process.PID))
		if len(pids) >= 200 {
			break
		}
	}
	command := buildCgroupCommand(pids)
	stdout, _, err := client.Run(ctx, command, 12*time.Second)
	if err != nil {
		return known
	}
	missing := []string{}
	for _, cid := range cgroupIDs(stdout) {
		if _, ok := byID[cid]; !ok {
			missing = append(missing, cid)
		}
	}
	if len(missing) == 0 {
		return known
	}
	extraOut, _, err := client.Run(ctx, extraContainersCommand, 15*time.Second)
	if err != nil {
		return known
	}
	parts := strings.SplitN(extraOut, "@@CRICTL", 2)
	extra := npu.ParseDocker(parts[0])
	if len(parts) > 1 {
		extra = append(extra, npu.ParseCrictl(parts[1])...)
	}
	wanted := map[string]bool{}
	for _, cid := range missing {
		wanted[cid] = true
	}
	added := map[string]bool{}
	for _, container := range extra {
		if wanted[container.ID] && !added[container.ID] {
			known = append(known, container)
			added[container.ID] = true
		}
	}
	return known
}

func buildCgroupCommand(pids []string) string {
	return "for p in " + strings.Join(pids, " ") + "; do " +
		"echo \"PIDREC|$p|$(cat /proc/$p/comm 2>/dev/null)|$(cat /proc/$p/cgroup 2>/dev/null | tr '\\n' ' ')\"; done"
}

func cgroupIDs(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "PIDREC|") {
			continue
		}
		cid := cgroupCIDRE.FindString(line)
		if cid != "" && !seen[cid] {
			seen[cid] = true
			out = append(out, cid)
		}
	}
	return out
}

// mapProcessOwners names what each NPU process belongs to: a container
// seen in the listings, a Kubernetes pod, or the host itself.
func mapProcessOwners(ctx context.Context, client remote.Client, processes []model.NpuProcess, containers []model.ContainerInfo) []model.NpuProcess {
	byID := map[string]model.ContainerInfo{}
	for _, container := range containers {
		byID[container.ID] = container
	}
	pids := []string{}
	for _, process := range processes {
		pids = append(pids, strconv.Itoa(process.PID))
		if len(pids) >= 200 {
			break
		}
	}
	stdout, _, err := client.Run(ctx, buildCgroupCommand(pids), 12*time.Second)
	if err != nil {
		return processes
	}
	records := map[int]string{}
	for _, line := range strings.Split(stdout, "\n") {
		if !strings.HasPrefix(line, "PIDREC|") {
			continue
		}
		cols := strings.SplitN(line, "|", 4)
		if len(cols) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(cols[1]))
		records[pid] = cols[3]
	}
	for i := range processes {
		process := &processes[i]
		cgroup := records[process.PID]
		cid := cgroupCIDRE.FindString(cgroup)
		switch {
		case cid != "":
			if container, ok := byID[cid]; ok {
				process.Container = container.Name
			} else {
				process.Container = "未识别的容器"
			}
			process.Kind = "container"
		case strings.Contains(cgroup, "kubepods"):
			process.Container = "K8s Pod"
			process.Kind = "k8s"
		default:
			process.Container = "宿主机进程"
			process.Kind = "host"
		}
	}
	return processes
}
