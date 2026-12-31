package engine

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"keepwell/internal/config"
	"keepwell/internal/restic"
	"keepwell/internal/store"
)

func TestBackupCopiesOffsite(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available")
	}
	resticBin := lookRestic(t)
	root := t.TempDir()
	src := filepath.Join(root, "docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "note.txt"), []byte("household note"), 0o644); err != nil {
		t.Fatal(err)
	}

	name := fmt.Sprintf("keepwell-s3-%d", time.Now().UnixNano())
	_ = exec.Command("docker", "rm", "-f", name).Run()
	run := exec.Command("docker", "run", "-d", "--name", name, "-p", "19000:9000",
		"-e", "RUSTFS_ACCESS_KEY=KEEPWELL",
		"-e", "RUSTFS_SECRET_KEY=keepwellsecret",
		"rustfs/rustfs:latest", "/data")
	if out, err := run.CombinedOutput(); err != nil {
		t.Skipf("s3 server unavailable: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })

	deadline := time.Now().Add(40 * time.Second)
	for {
		resp, err := http.Get("http://127.0.0.1:19000/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("s3 server not ready")
		}
		time.Sleep(time.Second)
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
		S3Endpoint:     "http://127.0.0.1:19000",
		S3Bucket:       "keepwell",
		S3AccessKey:    "KEEPWELL",
		S3SecretKey:    "keepwellsecret",
		S3Region:       "us-east-1",
		SetupComplete:  true,
		KeepDaily:      7, KeepWeekly: 4, KeepMonthly: 6,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJob(store.Job{
		ID: "docs", Name: "Docs", Recipe: "generic", Paths: []string{src},
		BackupAt: "02:00", DrillWeekday: "Sunday", DrillAt: "04:00", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(rt, st)
	if err := eng.BackupJob(context.Background(), "docs"); err != nil {
		t.Fatal(err)
	}
	runRow, err := st.LatestSuccessful("docs", "backup")
	if err != nil || runRow == nil {
		t.Fatalf("backup run: %+v %v", runRow, err)
	}
	if !strings.Contains(runRow.Message, "copied offsite") {
		t.Fatalf("expected offsite copy, got %q", runRow.Message)
	}

	passFile := filepath.Join(rt.DataDir, "offsite.password")
	if err := restic.WritePasswordFile(passFile, "test-password-123"); err != nil {
		t.Fatal(err)
	}
	client := &restic.Client{
		Bin:          resticBin,
		Repo:         restic.S3Repo("http://127.0.0.1:19000", "keepwell"),
		PasswordFile: passFile,
		ExtraEnv:     restic.S3Env("KEEPWELL", "keepwellsecret", "us-east-1"),
	}
	snaps, err := client.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) == 0 {
		t.Fatal("offsite repository has no snapshots")
	}
}
