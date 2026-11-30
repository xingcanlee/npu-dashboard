package probe

import (
	"context"
	"strings"
	"testing"
	"time"

	"npu-dashboard/internal/model"
)

func TestParseMetaMemory(t *testing.T) {
	for _, tc := range []struct {
		name, memory string
		used         int
	}{
		{"available column", "1000 100 800 0 100 850", 150},
		{"no available memory", "1000 900 0 0 100 0", 1000},
		{"older free output", "1000 200 800 0 0", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var status model.DeviceStatus
			parseMeta(&status, "MEM="+tc.memory)
			if status.MemTotalMB != 1000 || status.MemUsedMB != tc.used {
				t.Fatalf("memory total=%d used=%d, want total=1000 used=%d", status.MemTotalMB, status.MemUsedMB, tc.used)
			}
		})
	}
}

func TestSplitProbeSections(t *testing.T) {
	sections := SplitProbeSections("@@M\nHOST=node1\nOS=Linux\n@@N\nNPU TABLE\n@@D\ndocker line\n@@G\nPIDREC|123|python|cgroup\n@@E\n")
	if sections["M"] != "HOST=node1\nOS=Linux" || sections["N"] != "NPU TABLE" || sections["D"] != "docker line" || sections["G"] != "PIDREC|123|python|cgroup" {
		t.Fatalf("sections = %#v", sections)
	}
}

type fakeProbeClient struct {
	runs    []string
	handler func(command string) (string, string, error)
}

func (f *fakeProbeClient) Run(_ context.Context, command string, _ time.Duration) (string, string, error) {
	f.runs = append(f.runs, command)
	return f.handler(command)
}

func (f *fakeProbeClient) Close() error { return nil }

func sampleNpuSmiOutput() string {
	return strings.Join([]string{
		"+-----------------------------------------------------------------------------------------+",
		"| npu-smi 24.1.rc2                 Version: 24.1.rc2                                      |",
		"+-----------------------+-----------------+-----------------------------------------------+",
		"| NPU   Name            | Health          | Power(W)    Temp(C)           Hugepages-Usage(page) |",
		"| Chip                  | Bus-Id          | AICore(%)   Memory-Usage(MB)  HBM-Usage(MB)         |",
		"+=======================+=================+===============================================+",
		"| 0     910B2           | OK              | 80.5        38                0    / 0              |",
		"| 0     0               | 0000:C1:00.0    | 12          0    / 0          32000 / 65536         |",
		"+=======================+=================+===============================================+",
		"| NPU   Chip            | Process id      | Process name             | Npu-Memory(MB)          |",
		"+=======================+=================+===============================================+",
		"| 0     0               | 101             | python                   | 16000                   |",
		"| 0     0               | 101             | python                   | 16000                   |",
		"+=======================+=================+===============================================+",
	}, "\n")
}

func TestProbeSingleRoundtripWhenCgroupsIncluded(t *testing.T) {
	cid := strings.Repeat("a", 64)
	client := &fakeProbeClient{
		handler: func(_ string) (string, string, error) {
			return strings.Join([]string{
				"@@M",
				"HOST=npu-01",
				"@@N",
				sampleNpuSmiOutput(),
				"@@D",
				cid + "#train-job#Up 2 hours#ascend:latest#",
				"@@G",
				"PIDREC|101|python|11:pids:/docker/" + cid,
				"@@E",
			}, "\n"), "", nil
		},
	}

	status := probeWithClient(context.Background(), model.Device{ID: "d1", Name: "npu-01", Host: "10.0.0.1", Enabled: true}, client, model.DeviceStatus{
		ID: "d1", Name: "npu-01", Cards: []model.CardStatus{}, Chips: []model.ChipStatus{}, Processes: []model.NpuProcess{}, Containers: []model.ContainerInfo{}, Disks: []model.DiskInfo{},
	}, time.Now())

	if len(client.runs) != 1 {
		t.Fatalf("expected 1 SSH command run when @@G covers all PIDs, got %d: %#v", len(client.runs), client.runs)
	}
	if !status.Online || len(status.Processes) != 2 {
		t.Fatalf("unexpected status: online=%v procs=%+v", status.Online, status.Processes)
	}
	if status.Processes[0].Container != "train-job" || status.Processes[0].Kind != "container" {
		t.Fatalf("process owner not mapped from @@G: %+v", status.Processes[0])
	}
}

func TestProbeDeduplicatesFallbackCgroupAndRunsAtMostOnce(t *testing.T) {
	cid := strings.Repeat("b", 64)
	client := &fakeProbeClient{
		handler: func(command string) (string, string, error) {
			switch {
			case strings.Contains(command, "echo '@@M'"):
				return strings.Join([]string{
					"@@M",
					"HOST=npu-02",
					"@@N",
					sampleNpuSmiOutput(),
					"@@D",
					"",
					"@@E",
				}, "\n"), "", nil
			case strings.Contains(command, "PIDREC|"):
				return "PIDREC|101|python|11:pids:/docker/" + cid + "\n", "", nil
			case strings.Contains(command, "@@CRICTL"):
				return cid + "#priv-job#Up 1 hour#img:v1#\n@@CRICTL\n", "", nil
			default:
				return "", "", nil
			}
		},
	}

	status := probeWithClient(context.Background(), model.Device{ID: "d2", Name: "npu-02", Host: "10.0.0.2", Enabled: true}, client, model.DeviceStatus{
		ID: "d2", Name: "npu-02", Cards: []model.CardStatus{}, Chips: []model.ChipStatus{}, Processes: []model.NpuProcess{}, Containers: []model.ContainerInfo{}, Disks: []model.DiskInfo{},
	}, time.Now())

	cgroupCalls := 0
	for _, cmd := range client.runs {
		if strings.Contains(cmd, "PIDREC|") && !strings.Contains(cmd, "echo '@@M'") {
			cgroupCalls++
			if !strings.Contains(cmd, "for p in 101;") {
				t.Fatalf("expected deduplicated PID list in fallback cgroup command, got: %s", cmd)
			}
		}
	}
	if cgroupCalls != 1 {
		t.Fatalf("expected exactly 1 fallback cgroup SSH call (never 2), got %d", cgroupCalls)
	}
	if len(client.runs) != 3 {
		t.Fatalf("expected 3 total SSH runs (probe + 1 fallback cgroup + 1 extraContainers), got %d", len(client.runs))
	}
	if status.Processes[0].Container != "priv-job" || status.Processes[0].Kind != "container" {
		t.Fatalf("process owner not mapped from extraContainers: %+v", status.Processes[0])
	}
}
