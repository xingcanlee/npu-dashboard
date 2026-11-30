package npu

import (
	"strings"
	"testing"

	"npu-dashboard/internal/model"
)

func TestParseNpuSmiA2(t *testing.T) {
	rows := []string{"| npu-smi 25.5.6 Version: 25.5.6 |"}
	for n := 0; n < 8; n++ {
		rows = append(rows,
			"| "+string(rune('0'+n))+" 910B2 | OK | 100 55 0 / 0 |",
			"| 0 | 0000:0"+string(rune('0'+n))+":00.0 | 0 0 / 0 3427 / 65536 |",
		)
	}
	rows = append(rows, "| 0 0 | 352691 | VLLMEngineCor | 51428 |")
	version, chips, processes := ParseNpuSmi(strings.Join(rows, "\n"))
	if version != "25.5.6" {
		t.Fatalf("version = %q", version)
	}
	if len(chips) != 8 {
		t.Fatalf("chips = %d, want 8", len(chips))
	}
	for i, chip := range chips {
		if chip.Index != i || chip.Health != "OK" || chip.HBMTotalMB != 65536 {
			t.Fatalf("chip %d = %+v", i, chip)
		}
	}
	if len(processes) != 1 || processes[0].PID != 352691 || processes[0].Card != 0 {
		t.Fatalf("processes = %+v", processes)
	}
}

func TestParseNpuSmiA3DualDie(t *testing.T) {
	text := "| 3 Ascend910 | OK | 100 55 0 / 0 |\n" +
		"| 0 6 | 0000:01:00.0 | 0 0 / 0 1 / 65536 |\n" +
		"| 1 7 | 0000:02:00.0 | 0 0 / 0 2 / 65536 |"
	_, chips, _ := ParseNpuSmi(text)
	if len(chips) != 2 {
		t.Fatalf("chips = %d, want 2", len(chips))
	}
	if chips[0].Index != 3 || chips[0].Die != 0 || chips[0].Physical != 6 ||
		chips[1].Die != 1 || chips[1].Physical != 7 {
		t.Fatalf("unexpected chips: %+v", chips)
	}
}

func TestParseNpuSmiA5FourColumns(t *testing.T) {
	text := "| 0 | Ascend950DT | OK | 100 55 0 / 0 |\n" +
		"| | 0 | NA | 0 0 / 0 1024 / 65536 |\n" +
		"| 0 | 4123 | python | 4096 |"
	_, chips, processes := ParseNpuSmi(text)
	if len(chips) != 1 || chips[0].Index != 0 || chips[0].HBMTotalMB != 65536 {
		t.Fatalf("chips = %+v", chips)
	}
	if len(processes) != 1 || processes[0].PID != 4123 {
		t.Fatalf("processes = %+v", processes)
	}
}

func TestParseDisksAndContainers(t *testing.T) {
	disks := ParseDisks("Filesystem Size Used Avail Use% Mounted on\n/dev/nvme0n1 1T 900G 100G 90% /data\nhost:/share 10T 1T 9T 10% /mnt/share\ntmpfs 1G 0 1G 0% /run")
	if len(disks) != 2 || disks[0].Mount != "/data" || disks[0].Percent != 90 {
		t.Fatalf("disks = %+v", disks)
	}
	containers := ParseDocker("abcdef012345#trainer#Up 3 hours#registry/a:v1#\nffff#old#Exited (0) 2 days ago#registry/b:v2#")
	if len(containers) != 2 || !containers[0].Running || containers[1].Running {
		t.Fatalf("containers = %+v", containers)
	}
}

func TestBuildCardsMarksBusyAndMine(t *testing.T) {
	chips := []model.ChipStatus{
		{Index: 0, Die: 0, Health: "OK", HBMUsedMB: 100, HBMTotalMB: 1000},
		{Index: 0, Die: 1, Health: "OK", HBMUsedMB: 200, HBMTotalMB: 1000},
		{Index: 1, Die: 0, Health: "OK"},
	}
	processes := []model.NpuProcess{
		{Card: 0, Name: "python", Container: "alice-train"},
	}
	cards := BuildCards(chips, processes, KeywordList("alice"))
	if len(cards) != 2 || !cards[0].Busy || !cards[0].Mine || cards[0].Processes != 1 {
		t.Fatalf("cards = %+v", cards)
	}
	if cards[0].HBMUsedMB != 300 || cards[0].HBMTotalMB != 2000 {
		t.Fatalf("aggregate = %+v", cards[0])
	}
}

func TestInferChipAndSeries(t *testing.T) {
	sku, flops, _ := InferChipInfo("", "", nil, "9382", "0xB1")
	if sku != "9382" || flops != 752 {
		t.Fatalf("sku=%q flops=%v", sku, flops)
	}
	if DetectSeries("910B2", "", "") != "A2" || DetectSeries("", "ascend910_9382", "") != "A3" || DetectSeries("950DT", "", "") != "A5" {
		t.Fatal("series detection failed")
	}
}

func TestClearingFleetKeywordsRemovesMineFlags(t *testing.T) {
	status := model.DeviceStatus{
		Chips:      []model.ChipStatus{{Index: 0, Health: "OK"}},
		Processes:  []model.NpuProcess{{Card: 0, Name: "python", Container: "alice-train"}},
		Containers: []model.ContainerInfo{{Name: "alice-train"}},
	}
	ApplyFleetKeywords(&status, "alice")
	if status.MineCards != 1 || status.OtherBusy != 0 {
		t.Fatalf("fixture did not match alice's task: mine=%d otherBusy=%d", status.MineCards, status.OtherBusy)
	}
	ApplyFleetKeywords(&status, "")
	if status.MineCards != 0 || status.OtherBusy != 1 || status.Cards[0].Mine || !status.Cards[0].OtherBusy || status.Processes[0].Mine || status.Containers[0].Mine {
		t.Fatalf("mine flags remain after clearing keywords: %+v", status)
	}
	if !status.Cards[0].Busy || status.Cards[0].Processes != 1 {
		t.Fatal("clearing ownership changed the card's actual occupancy")
	}
}
