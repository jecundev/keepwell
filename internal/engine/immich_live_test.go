package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"keepwell/internal/config"
	"keepwell/internal/store"
)

func TestLiveImmichBackupDrillRestore(t *testing.T) {
	if os.Getenv("KEEPWELL_IMMICH_LIVE") != "1" {
		t.Skip("set KEEPWELL_IMMICH_LIVE=1 with a running Immich stack")
	}
	upload := os.Getenv("KEEPWELL_IMMICH_UPLOAD")
	compose := os.Getenv("KEEPWELL_IMMICH_COMPOSE")
	envFile := os.Getenv("KEEPWELL_IMMICH_ENV")
	pg := os.Getenv("KEEPWELL_IMMICH_PG")
	if upload == "" || compose == "" || envFile == "" || pg == "" {
		t.Fatal("live Immich paths are required")
	}
	resticBin := lookRestic(t)
	root := t.TempDir()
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
	wiped := upload + ".wiped"
	if err := os.Rename(upload, wiped); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(upload); err != nil {
			_ = os.Rename(wiped, upload)
		}
	})
	target := filepath.Join(root, "restore")
	if err := eng.RestoreJob(ctx, "immich", "", target); err != nil {
		t.Fatal(err)
	}
	foundPhoto := false
	_ = filepath.Walk(target, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(path) == ".jpg" {
			foundPhoto = true
		}
		return err
	})
	if !foundPhoto {
		t.Fatal("restored tree has no photo")
	}
}
