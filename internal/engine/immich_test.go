package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"keepwell/internal/config"
	"keepwell/internal/store"
)

func TestImmichBackupAndDrill(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available")
	}
	resticBin := lookRestic(t)
	root := t.TempDir()
	upload := filepath.Join(root, "upload")
	library := filepath.Join(upload, "library")
	if err := os.MkdirAll(library, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(library, "beach.jpg"), []byte("fake-jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(root, "docker-compose.yml")
	envFile := filepath.Join(root, ".env")
	if err := os.WriteFile(compose, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("DB_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pg := "keepwell-test-immich-pg"
	_ = exec.Command("docker", "rm", "-f", pg).Run()
	run := exec.Command("docker", "run", "-d", "--name", pg, "-e", "POSTGRES_PASSWORD=immich", "-e", "POSTGRES_DB=immich", "postgres:16-alpine")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("start postgres: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", pg).Run() })

	deadline := time.Now().Add(60 * time.Second)
	ready := 0
	for {
		if err := exec.Command("docker", "exec", pg, "psql", "-U", "postgres", "-d", "immich", "-tAc", "SELECT 1").Run(); err == nil {
			ready++
			if ready >= 2 {
				break
			}
		} else {
			ready = 0
		}
		if time.Now().After(deadline) {
			t.Fatal("postgres not ready")
		}
		time.Sleep(time.Second)
	}
	sql := `CREATE TABLE assets (id serial primary key, path text); INSERT INTO assets(path) VALUES ('beach.jpg');`
	if out, err := exec.Command("docker", "exec", pg, "psql", "-U", "postgres", "-d", "immich", "-c", sql).CombinedOutput(); err != nil {
		t.Fatalf("seed db: %v: %s", err, out)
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
		ID: "immich", Name: "Immich", Recipe: "immich",
		ImmichUpload: upload, ImmichCompose: compose, ImmichEnv: envFile,
		ImmichPGContainer: pg, ImmichPGUser: "postgres", ImmichPGDatabase: "immich",
		BackupAt: "02:00", DrillWeekday: "Sunday", DrillAt: "04:00", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(rt, st)
	ctx := context.Background()
	if err := eng.BackupJob(ctx, "immich"); err != nil {
		t.Fatal(err)
	}
	if err := eng.DrillJob(ctx, "immich"); err != nil {
		t.Fatal(err)
	}
}
