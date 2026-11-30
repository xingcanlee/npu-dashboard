package npu

import (
	"regexp"
	"strings"

	"npu-dashboard/internal/model"
)

var (
	socJSONRE   = regexp.MustCompile(`"soc"\s*:\s*"([^"]+)"`)
	socEnvRE    = regexp.MustCompile(`(?:VAWS_NPU_SOC|SOC_VERSION)\s*=\s*"?([A-Za-z0-9_]+)"?`)
	seriesSkuRE = regexp.MustCompile(`^(9362|9372|9382|9391|9392)$`)
)

var socChip = map[string]struct {
	Chip   string
	Tflops float64
}{
	"9392":  {"910C", 800},
	"9382":  {"910C", 752},
	"9372":  {"910C", 626},
	"9362":  {"910C", 562},
	"910b1": {"910B1", 400},
	"910b2": {"910B2", 376},
	"910b3": {"910B3", 313},
	"910b4": {"910B4", 280},
}

var boardChip = map[string]string{
	"b0": "9392",
	"b1": "9382",
	"b2": "9372",
	"b3": "9362",
}

// ParseSoc finds the SoC name in the host-info JSON or the environment
// script the probe collected.
func ParseSoc(text string) string {
	if match := socJSONRE.FindStringSubmatch(text); len(match) > 1 {
		return strings.TrimSpace(match[1])
	}
	if match := socEnvRE.FindStringSubmatch(text); len(match) > 1 {
		return strings.TrimSpace(match[1])
	}
	return ""
}

func socChipKey(soc string) string {
	low := strings.ToLower(strings.TrimSpace(soc))
	if match := regexp.MustCompile(`_(9\d{3})$`).FindStringSubmatch(low); len(match) > 1 {
		return match[1]
	}
	if match := regexp.MustCompile(`^(9\d{3})$`).FindStringSubmatch(low); len(match) > 1 {
		return match[1]
	}
	if match := regexp.MustCompile(`910(b\d)$`).FindStringSubmatch(low); len(match) > 1 {
		return "910" + match[1]
	}
	return ""
}

// InferChipInfo identifies the SKU and the peak FP16 TFLOPS of a device
// from whatever identifier the probe could collect: npu-smi's NPU Name,
// the board ID, the SoC name, the host's product name or, as a last
// resort, the HBM size of a die. source says which one decided.
func InferChipInfo(soc, product string, chips []model.ChipStatus, npuName, boardID string) (sku string, tflops float64, source string) {
	name := strings.ToLower(strings.TrimSpace(npuName))
	if info, ok := socChip[name]; ok {
		return strings.ToUpper(name), info.Tflops, "npu-smi NPU Name " + npuName
	}
	bid := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(boardID)), "0x")
	if skuFromBoard, ok := boardChip[bid]; ok {
		info := socChip[skuFromBoard]
		return skuFromBoard, info.Tflops, "Board ID 0x" + bid
	}
	key := socChipKey(soc)
	if info, ok := socChip[key]; ok {
		return strings.ToUpper(key), info.Tflops, "host-info soc " + key
	}
	upperProduct := strings.ToUpper(product)
	if strings.Contains(upperProduct, "A3") {
		return "910C", 800, "整机 " + strings.TrimSpace(product)
	}
	if strings.Contains(upperProduct, "A2") {
		return "910B", 280, "整机 " + strings.TrimSpace(product)
	}
	maxHBM := 0
	for _, chip := range chips {
		if chip.HBMTotalMB > maxHBM {
			maxHBM = chip.HBMTotalMB
		}
	}
	if maxHBM >= 65536 {
		return "910C", 800, "单 die HBM 64GB"
	}
	if maxHBM >= 32768 {
		return "910B", 280, "单 die HBM 32GB"
	}
	return "", 0, ""
}

// DetectSeries maps a model name, SoC name or the user's device label
// onto the product series: A2, A3 or A5.
func DetectSeries(modelName, soc, label string) string {
	upperModel := strings.ToUpper(strings.TrimSpace(modelName))
	upperSoc := strings.ToUpper(strings.TrimSpace(soc))
	if seriesSkuRE.MatchString(upperModel) || strings.Contains(upperModel, "910C") {
		return "A3"
	}
	if strings.HasPrefix(upperModel, "910B") {
		return "A2"
	}
	if strings.Contains(upperModel, "950") {
		return "A5"
	}
	if seriesSkuRE.MatchString(upperSoc) || strings.Contains(upperSoc, "910C") || strings.Contains(upperSoc, "ASCEND910") {
		return "A3"
	}
	if strings.Contains(upperSoc, "910B") {
		return "A2"
	}
	if strings.Contains(upperSoc, "950") {
		return "A5"
	}
	trimmed := strings.TrimSpace(label)
	if len(trimmed) >= 2 && (trimmed[0] == 'A' || trimmed[0] == 'a') &&
		(trimmed[1] == '2' || trimmed[1] == '3' || trimmed[1] == '5') {
		if len(trimmed) == 2 || !isLetterDigit(trimmed[2]) {
			return "A" + string(trimmed[1])
		}
	}
	return ""
}

func isLetterDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
