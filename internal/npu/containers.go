package npu

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"npu-dashboard/internal/model"
)

var nfsSourceRE = regexp.MustCompile(`^[^/\s]+:/`)

// ParseDocker reads the "#"-separated lines the probe's docker ps
// --format template produces, including those of private docker sockets.
func ParseDocker(text string) []model.ContainerInfo {
	out := []model.ContainerInfo{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "#") {
			continue
		}
		cols := strings.SplitN(line, "#", 5)
		if len(cols) < 4 {
			continue
		}
		id := strings.TrimSpace(cols[0])
		if id == "" {
			continue
		}
		short := id
		if len(short) > 12 {
			short = short[:12]
		}
		status := strings.TrimSpace(cols[2])
		source := ""
		if len(cols) > 4 {
			source = strings.TrimSpace(cols[4])
		}
		out = append(out, model.ContainerInfo{
			ID: id, ShortID: short, Name: strings.TrimSpace(cols[1]), Status: status,
			Image: strings.TrimSpace(cols[3]), Source: source,
			Running: strings.HasPrefix(status, "Up"),
		})
	}
	return out
}

// ParseCrictl reads the JSON of "crictl ps -o json".
func ParseCrictl(text string) []model.ContainerInfo {
	var payload struct {
		Containers []struct {
			ID       string `json:"id"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Image struct {
				Image string `json:"image"`
			} `json:"image"`
			ImageRef string `json:"imageRef"`
			State    string `json:"state"`
		} `json:"containers"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &payload); err != nil {
		return []model.ContainerInfo{}
	}
	out := make([]model.ContainerInfo, 0, len(payload.Containers))
	for _, item := range payload.Containers {
		image := item.Image.Image
		if image == "" {
			image = item.ImageRef
		}
		if idx := strings.LastIndex(image, "://"); idx >= 0 {
			image = image[idx+3:]
		}
		name := item.Metadata.Name
		if name == "" {
			name = item.ID
			if len(name) > 12 {
				name = name[:12]
			}
		}
		status := item.State
		if strings.Contains(strings.ToUpper(status), "RUNNING") {
			status = "Up"
		}
		short := item.ID
		if len(short) > 12 {
			short = short[:12]
		}
		out = append(out, model.ContainerInfo{
			ID: item.ID, ShortID: short, Name: name, Status: status,
			Image: image, Source: "k8s", Running: status == "Up",
		})
	}
	return out
}

// SortContainers orders containers running first, then by name, so
// tables read the same whatever the remote order was.
func SortContainers(items []model.ContainerInfo) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Running != items[j].Running {
			return items[i].Running
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
}

// ParseDisks reads df -hP output, keeping the local block devices and NFS
// mounts and sorting them by how full they are.
func ParseDisks(text string) []model.DiskInfo {
	out := []model.DiskInfo{}
	for _, line := range strings.Split(text, "\n") {
		cols := strings.Fields(strings.TrimSpace(line))
		if len(cols) < 6 {
			continue
		}
		fs := cols[0]
		if !strings.HasPrefix(fs, "/dev/") && !nfsSourceRE.MatchString(fs) {
			continue
		}
		if !strings.HasSuffix(cols[4], "%") {
			continue
		}
		percent, err := strconv.Atoi(strings.TrimSuffix(cols[4], "%"))
		if err != nil {
			continue
		}
		out = append(out, model.DiskInfo{
			Filesystem: fs, Size: cols[1], Used: cols[2], Available: cols[3],
			Percent: percent, Mount: strings.Join(cols[5:], " "),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Percent > out[j].Percent })
	return out
}
