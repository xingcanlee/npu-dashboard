package probe

import (
	"testing"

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
	sections := SplitProbeSections("@@M\nHOST=node1\nOS=Linux\n@@N\nNPU TABLE\n@@D\ndocker line\n@@E\n")
	if sections["M"] != "HOST=node1\nOS=Linux" || sections["N"] != "NPU TABLE" || sections["D"] != "docker line" {
		t.Fatalf("sections = %#v", sections)
	}
}
