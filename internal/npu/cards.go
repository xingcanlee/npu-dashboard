package npu

import (
	"regexp"
	"sort"
	"strings"

	"npu-dashboard/internal/model"
)

var mineSplitRE = regexp.MustCompile(`[,，;；、\s]+`)

// KeywordList splits the user's "my tasks" keyword list, lowercased.
func KeywordList(raw string) []string {
	items := mineSplitRE.Split(strings.TrimSpace(raw), -1)
	out := []string{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, strings.ToLower(item))
		}
	}
	return out
}

func isMineText(parts []string, keywords []string) bool {
	if len(keywords) == 0 {
		return false
	}
	for _, part := range parts {
		low := strings.ToLower(part)
		for _, keyword := range keywords {
			if keyword != "" && strings.Contains(low, keyword) {
				return true
			}
		}
	}
	return false
}

// HealthRank orders health values, higher being worse.
func HealthRank(value string) int {
	switch value {
	case "Critical":
		return 3
	case "Warning":
		return 2
	case "OK":
		return 1
	default:
		return 0
	}
}

// BuildCards aggregates the dies of each card into one CardStatus and
// marks the cards and processes that match the user's keywords as theirs.
func BuildCards(chips []model.ChipStatus, processes []model.NpuProcess, keywords []string) []model.CardStatus {
	byIndex := map[int]*model.CardStatus{}
	for _, chip := range chips {
		card, ok := byIndex[chip.Index]
		if !ok {
			card = &model.CardStatus{Index: chip.Index, Health: "OK"}
			byIndex[chip.Index] = card
		}
		card.HBMUsedMB += chip.HBMUsedMB
		card.HBMTotalMB += chip.HBMTotalMB
		card.PowerW += chip.PowerW
		if chip.TempC > card.TempC {
			card.TempC = chip.TempC
		}
		if chip.AICorePct > card.AICorePct {
			card.AICorePct = chip.AICorePct
		}
		if HealthRank(chip.Health) > HealthRank(card.Health) {
			card.Health = chip.Health
		}
	}
	for _, process := range processes {
		card, ok := byIndex[process.Card]
		if !ok {
			card = &model.CardStatus{Index: process.Card, Health: "OK"}
			byIndex[process.Card] = card
		}
		card.Busy = true
		card.Processes++
		if isMineText([]string{process.Name, process.Container}, keywords) {
			card.Mine = true
		} else {
			card.OtherBusy = true
		}
	}
	indices := make([]int, 0, len(byIndex))
	for index := range byIndex {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	cards := make([]model.CardStatus, 0, len(indices))
	for _, index := range indices {
		cards = append(cards, *byIndex[index])
	}
	return cards
}

// ApplyFleetKeywords recomputes which processes, containers and cards are
// the user's, from the raw keyword setting, over a status the probe
// already collected.
func ApplyFleetKeywords(status *model.DeviceStatus, raw string) {
	keywords := KeywordList(raw)
	containerMine := map[string]bool{}
	for i := range status.Processes {
		process := &status.Processes[i]
		process.Mine = isMineText([]string{process.Name, process.Container}, keywords)
		if process.Container != "" {
			containerMine[process.Container] = process.Mine
		}
	}
	for i := range status.Containers {
		container := &status.Containers[i]
		container.Mine = isMineText([]string{container.Name, container.Image}, keywords) ||
			containerMine[container.Name]
	}
	status.Cards = BuildCards(status.Chips, status.Processes, keywords)
	status.MineCards = 0
	status.OtherBusy = 0
	for _, card := range status.Cards {
		if card.Mine {
			status.MineCards++
		}
		if card.OtherBusy {
			status.OtherBusy++
		}
	}
}
