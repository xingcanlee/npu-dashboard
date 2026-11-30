package npu

import (
	"regexp"
	"strconv"
	"strings"
)

var uptimeRE = regexp.MustCompile(`^([0-9.]+)`)

// ParseMemory reads the fields of free's "Mem:" line, preferring the
// available column when the output has one.
func ParseMemory(text string) (total, used int) {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "Mem:" {
			total = parseInt(fields[1])
			available := 0
			if len(fields) >= 7 {
				available = parseInt(fields[6])
			}
			if len(fields) >= 7 && available >= 0 && available <= total {
				used = total - available
			} else {
				used = total - parseInt(fields[3])
			}
			return
		}
	}
	return 0, 0
}

// Atoi parses an integer leniently: anything unparsable is 0, as the
// remote values it reads are advisory, not authoritative.
func Atoi(value string) int {
	return parseInt(value)
}

// ParseLoad reads the three load averages.
func ParseLoad(text string) (one, five, fifteen float64) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) >= 3 {
		one, five, fifteen = parseFloat(fields[0]), parseFloat(fields[1]), parseFloat(fields[2])
	}
	return
}

// HumanUptime turns seconds of /proc/uptime into a short Chinese phrase.
func HumanUptime(procUptime string) string {
	match := uptimeRE.FindStringSubmatch(strings.TrimSpace(procUptime))
	if len(match) < 2 {
		return strings.TrimSpace(procUptime)
	}
	seconds := int(parseFloat(match[1]))
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60
	switch {
	case days > 0:
		return strconv.Itoa(days) + " 天 " + strconv.Itoa(hours) + " 小时"
	case hours > 0:
		return strconv.Itoa(hours) + " 小时 " + strconv.Itoa(minutes) + " 分"
	default:
		return strconv.Itoa(minutes) + " 分钟"
	}
}
