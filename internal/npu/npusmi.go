// Package npu parses the text output of the remote probes: npu-smi's
// tables, docker and crictl listings, df, free and loadavg. It is pure:
// strings in, structures out, no IO.
package npu

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"npu-dashboard/internal/model"
)

var (
	npuVersionRE = regexp.MustCompile(`npu-smi\s+(\S+)\s+Version`)
	busIDRE      = regexp.MustCompile(`^\d{4}:[0-9A-Fa-f]{2}:\d{2}\.\d$`)
	hbmLineRE    = regexp.MustCompile(`^(\S+)\s+(\d+)\s*/\s*(\d+)\s+(\d+)\s*/\s*(\d+)$`)
)

// ParseNpuSmi reads the whole "npu-smi info" output: its version, the
// dies it lists (two rows of health and power above the per-die lines, in
// whichever of several layouts this driver generation produces) and the
// processes holding NPU memory.
func ParseNpuSmi(text string) (string, []model.ChipStatus, []model.NpuProcess) {
	version := ""
	if match := npuVersionRE.FindStringSubmatch(text); len(match) > 1 {
		version = match[1]
	}
	type chipKey struct{ index, die int }
	chips := map[chipKey]*model.ChipStatus{}
	rowA := map[int]map[string]any{}
	processes := []model.NpuProcess{}
	lastRowANpu := -1

	applyRowA := func(npu, die int) {
		if info, ok := rowA[npu]; ok {
			key := chipKey{npu, die}
			if chip, exists := chips[key]; exists {
				if v, ok := info["health"].(string); ok {
					chip.Health = v
				}
				if v, ok := info["power"].(float64); ok {
					chip.PowerW = v
				}
				if v, ok := info["temp"].(float64); ok {
					chip.TempC = v
				}
				if v, ok := info["name"].(string); ok {
					chip.Name = v
				}
			}
		}
	}
	addChip := func(npu, die, physical int, stat string) {
		chip := &model.ChipStatus{Index: npu, Die: die, Physical: physical, Health: "Unknown"}
		if match := hbmLineRE.FindStringSubmatch(stat); len(match) == 6 {
			chip.AICorePct = parseFloat(match[1])
			chip.HBMUsedMB = parseInt(match[4])
			chip.HBMTotalMB = parseInt(match[5])
		}
		chips[chipKey{npu, die}] = chip
		applyRowA(npu, die)
	}

	for _, raw := range strings.Split(text, "\n") {
		if !strings.Contains(raw, "|") {
			continue
		}
		cells := tableCells(raw)
		if len(cells) == 3 && busIDRE.MatchString(cells[1]) {
			tokens := strings.Fields(cells[0])
			if len(tokens) >= 2 && isDigits(tokens[0]) && isDigits(tokens[1]) {
				chip, _ := strconv.Atoi(tokens[0])
				physical, _ := strconv.Atoi(tokens[1])
				addChip(physical/2, chip, physical, cells[2])
			} else if len(tokens) == 1 && isDigits(tokens[0]) && lastRowANpu >= 0 {
				addChip(lastRowANpu, 0, -1, cells[2])
			}
			continue
		}
		if len(cells) == 4 && cells[0] == "" && lastRowANpu >= 0 &&
			(cells[2] == "NA" || busIDRE.MatchString(cells[2])) {
			addChip(lastRowANpu, 0, -1, cells[3])
			continue
		}
		if len(cells) == 3 && isHealth(cells[1]) {
			tokens := strings.Fields(cells[0])
			if len(tokens) > 0 && isDigits(tokens[0]) {
				npu, _ := strconv.Atoi(tokens[0])
				if cells[1] == "Health" {
					continue
				}
				values := strings.Fields(cells[2])
				info := map[string]any{
					"health": cells[1],
					"name":   strings.Join(tokens[1:], " "),
				}
				if len(values) > 0 {
					info["power"] = parseFloat(values[0])
				}
				if len(values) > 1 {
					info["temp"] = parseFloat(values[1])
				}
				rowA[npu] = info
				lastRowANpu = npu
				applyRowA(npu, 0)
				applyRowA(npu, 1)
			}
			continue
		}
		if len(cells) == 4 && isHealth(cells[2]) {
			if isDigits(cells[0]) && cells[2] != "Health" {
				npu, _ := strconv.Atoi(cells[0])
				values := strings.Fields(cells[3])
				info := map[string]any{
					"health": cells[2],
					"name":   cells[1],
				}
				if len(values) > 0 {
					info["power"] = parseFloat(values[0])
				}
				if len(values) > 1 {
					info["temp"] = parseFloat(values[1])
				}
				rowA[npu] = info
				lastRowANpu = npu
				applyRowA(npu, 0)
			}
			continue
		}
		if len(cells) == 4 || len(cells) == 5 {
			tokens := strings.Fields(cells[0])
			if len(tokens) >= 2 && isDigits(tokens[0]) && isDigits(tokens[1]) && isDigits(cells[1]) {
				npu, _ := strconv.Atoi(tokens[0])
				die, _ := strconv.Atoi(tokens[1])
				pid, _ := strconv.Atoi(cells[1])
				processes = append(processes, model.NpuProcess{
					Card: npu, Die: die, PID: pid, Name: cells[2], MemoryMB: parseInt(cells[3]),
				})
			} else if len(tokens) == 1 && isDigits(tokens[0]) && isDigits(cells[1]) {
				pid, _ := strconv.Atoi(cells[1])
				npu, _ := strconv.Atoi(tokens[0])
				processes = append(processes, model.NpuProcess{
					Card: npu, Die: 0, PID: pid, Name: cells[2], MemoryMB: parseInt(cells[3]),
				})
			}
		}
	}

	keys := make([]chipKey, 0, len(chips))
	for key := range chips {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].index == keys[j].index {
			return keys[i].die < keys[j].die
		}
		return keys[i].index < keys[j].index
	})
	list := make([]model.ChipStatus, 0, len(keys))
	for _, key := range keys {
		list = append(list, *chips[key])
	}
	return version, list, processes
}

func tableCells(raw string) []string {
	parts := strings.Split(raw, "|")
	cells := make([]string, 0, len(parts))
	if strings.HasPrefix(strings.TrimSpace(raw), "|") && strings.HasSuffix(strings.TrimSpace(raw), "|") && len(parts) >= 2 {
		parts = parts[1 : len(parts)-1]
		for _, part := range parts {
			cells = append(cells, strings.TrimSpace(part))
		}
		return cells
	}
	for _, part := range parts {
		if item := strings.TrimSpace(part); item != "" {
			cells = append(cells, item)
		}
	}
	return cells
}

func isHealth(value string) bool {
	switch value {
	case "OK", "Warning", "Critical", "Health":
		return true
	default:
		return false
	}
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseFloat(value string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return f
}

func parseInt(value string) int {
	i, _ := strconv.Atoi(strings.TrimSpace(value))
	return i
}
