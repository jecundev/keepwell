package recipe

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Host struct {
	DockerBin   string
	DataDir     string
	HostDataDir string
}

type dockerMount struct {
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

func (h Host) Map(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	dataAbs, err := filepath.Abs(h.DataDir)
	if err != nil || h.DataDir == "" {
		return abs
	}
	hostRoot := strings.TrimSpace(h.HostDataDir)
	if hostRoot == "" {
		hostRoot = inspectDataMount(h.docker(), dataAbs)
	}
	if hostRoot == "" {
		return abs
	}
	rel, err := filepath.Rel(dataAbs, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return abs
	}
	return filepath.Join(hostRoot, rel)
}

func (h Host) docker() string {
	if h.DockerBin != "" {
		return h.DockerBin
	}
	return "docker"
}

func inspectDataMount(bin, dataDir string) string {
	id, err := os.Hostname()
	if err != nil || id == "" {
		return ""
	}
	out, err := exec.Command(bin, "inspect", id, "--format", "{{json .Mounts}}").CombinedOutput()
	if err != nil {
		return ""
	}
	var mounts []dockerMount
	if err := json.Unmarshal(out, &mounts); err != nil {
		return ""
	}
	for _, mount := range mounts {
		if filepath.Clean(mount.Destination) == filepath.Clean(dataDir) {
			return mount.Source
		}
	}
	return ""
}
