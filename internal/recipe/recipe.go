package recipe

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"keepwell/internal/store"
)

type Plan struct {
	JobID     string
	Name      string
	Recipe    string
	Tag       string
	Paths     []string
	DumpFile  string
	HealthURL string
}

type Preparer interface {
	Prepare(ctx context.Context, job store.Job, stagingDir string) (Plan, error)
	VerifyRestore(ctx context.Context, job store.Job, restoreDir string) (string, error)
}

func For(job store.Job, host Host) (Preparer, error) {
	switch job.Recipe {
	case "generic":
		return Generic{}, nil
	case "immich":
		return Immich{Host: host}, nil
	default:
		return nil, fmt.Errorf("unknown recipe %q", job.Recipe)
	}
}

type Generic struct{}

func (Generic) Prepare(_ context.Context, job store.Job, _ string) (Plan, error) {
	if len(job.Paths) == 0 {
		return Plan{}, fmt.Errorf("generic job needs at least one path")
	}
	for _, p := range job.Paths {
		if _, err := os.Stat(p); err != nil {
			return Plan{}, fmt.Errorf("path %s: %w", p, err)
		}
	}
	return Plan{
		JobID:  job.ID,
		Name:   job.Name,
		Recipe: job.Recipe,
		Tag:    "job:" + job.ID,
		Paths:  job.Paths,
	}, nil
}

func (Generic) VerifyRestore(_ context.Context, job store.Job, restoreDir string) (string, error) {
	var files int
	var bytes int64
	err := filepath.Walk(restoreDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			files++
			bytes += info.Size()
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if files == 0 {
		return "", fmt.Errorf("restore drill found no files")
	}
	missing := 0
	for _, src := range job.Paths {
		base := filepath.Base(src)
		candidate := filepath.Join(restoreDir, src)
		if _, err := os.Stat(candidate); err != nil {
			alt := filepath.Join(restoreDir, strings.TrimPrefix(src, "/"))
			if _, err2 := os.Stat(alt); err2 != nil {
				if _, err3 := os.Stat(filepath.Join(restoreDir, base)); err3 != nil {
					missing++
				}
			}
		}
	}
	if missing == len(job.Paths) {
		return "", fmt.Errorf("restored tree does not contain the protected paths")
	}
	return fmt.Sprintf("restored %d files (%d bytes)", files, bytes), nil
}
