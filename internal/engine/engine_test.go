package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"keepwell/internal/config"
	"keepwell/internal/store"
)

func TestGenericBackupAndDrill(t *testing.T) {
	resticBin := lookRestic(t)
	root := t.TempDir()
	src := filepath.Join(root, "photos")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "family.jpg"), []byte("not-a-real-jpeg-but-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := config.Runtime{
		DataDir:    filepath.Join(root, "data"),
		ResticBin:  resticBin,
		DockerBin:  "docker",
		ScratchDir: filepath.Join(root, "scratch"),
	}
	for _, dir := range []string{rt.DataDir, rt.ScratchDir, filepath.Join(rt.DataDir, "staging")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(rt.DataDir, "keepwell.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveSettings(store.Settings{
		ResticPassword: "test-password-123",
		LocalRepo:      filepath.Join(root, "repo"),
		SetupComplete:  true,
		KeepDaily:      7, KeepWeekly: 4, KeepMonthly: 6,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJob(store.Job{
		ID: "photos", Name: "Photos", Recipe: "generic", Paths: []string{src},
		BackupAt: "02:00", DrillWeekday: "Sunday", DrillAt: "04:00", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(rt, st)
	ctx := context.Background()
	if err := eng.BackupJob(ctx, "photos"); err != nil {
		t.Fatal(err)
	}
	if err := eng.DrillJob(ctx, "photos"); err != nil {
		t.Fatal(err)
	}
	jobs, overall, err := eng.Dashboard()
	if err != nil {
		t.Fatal(err)
	}
	if overall != "protected" {
		t.Fatalf("overall %s jobs=%+v", overall, jobs)
	}
}

func lookRestic(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("restic"); err == nil {
		return p
	}
	candidates := []string{"/tmp/keepwell-tools/restic", "/usr/bin/restic"}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	t.Skip("restic binary not available")
	return ""
}
