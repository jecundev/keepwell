package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Runtime holds process-level paths and listen settings.
type Runtime struct {
	Listen      string
	DataDir     string
	HostDataDir string
	ResticBin   string
	DockerBin   string
	ScratchDir  string
}

func LoadRuntime() (Runtime, error) {
	dataDir := envOr("KEEPWELL_DATA", "/var/lib/keepwell")
	rt := Runtime{
		Listen:      envOr("KEEPWELL_LISTEN", ":8080"),
		DataDir:     dataDir,
		HostDataDir: strings.TrimSpace(os.Getenv("KEEPWELL_HOST_DATA")),
		ResticBin:   envOr("KEEPWELL_RESTIC", "restic"),
		DockerBin:   envOr("KEEPWELL_DOCKER", "docker"),
		ScratchDir:  envOr("KEEPWELL_SCRATCH", filepath.Join(dataDir, "scratch")),
	}
	if err := os.MkdirAll(rt.DataDir, 0o700); err != nil {
		return Runtime{}, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(rt.ScratchDir, 0o700); err != nil {
		return Runtime{}, fmt.Errorf("create scratch dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(rt.DataDir, "staging"), 0o700); err != nil {
		return Runtime{}, fmt.Errorf("create staging dir: %w", err)
	}
	return rt, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
