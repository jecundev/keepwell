package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"keepwell/internal/config"
	"keepwell/internal/notify"
	"keepwell/internal/recipe"
	"keepwell/internal/restic"
	"keepwell/internal/store"
)

type Engine struct {
	Runtime config.Runtime
	Store   *store.Store
	Notify  *notify.Sender
	mu      sync.Mutex
}

func New(rt config.Runtime, st *store.Store) *Engine {
	return &Engine{Runtime: rt, Store: st, Notify: notify.New()}
}

func (e *Engine) BackupJob(ctx context.Context, jobID string) error {
	return e.runJob(ctx, jobID, "backup", e.doBackup)
}

func (e *Engine) DrillJob(ctx context.Context, jobID string) error {
	return e.runJob(ctx, jobID, "drill", e.doDrill)
}

func (e *Engine) runJob(ctx context.Context, jobID, kind string, fn func(context.Context, store.Job, store.Settings) (string, string, error)) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	job, err := e.Store.GetJob(jobID)
	if err != nil {
		return err
	}
	settings, err := e.Store.GetSettings()
	if err != nil {
		return err
	}
	runID, err := e.Store.StartRun(job.ID, kind)
	if err != nil {
		return err
	}
	snapshot, details, err := fn(ctx, job, settings)
	status := "ok"
	message := details
	if err != nil {
		status = "failed"
		message = err.Error()
	}
	if finishErr := e.Store.FinishRun(runID, status, snapshot, message, details); finishErr != nil && err == nil {
		err = finishErr
	}
	e.emit(ctx, settings, job, kind, status, message)
	return err
}

func (e *Engine) doBackup(ctx context.Context, job store.Job, settings store.Settings) (string, string, error) {
	local, offsite, err := e.clients(settings)
	if err != nil {
		return "", "", err
	}
	if err := local.Init(ctx); err != nil {
		return "", "", err
	}
	prep, err := recipe.For(job, e.recipeHost())
	if err != nil {
		return "", "", err
	}
	plan, err := prep.Prepare(ctx, job, filepath.Join(e.Runtime.DataDir, "staging"))
	if err != nil {
		return "", "", err
	}
	snap, details, err := local.Backup(ctx, plan.Paths, []string{plan.Tag, "recipe:" + plan.Recipe})
	if err != nil {
		return "", "", err
	}
	if err := local.Check(ctx); err != nil {
		return snap.LongID, details, fmt.Errorf("backup written but integrity check failed: %w", err)
	}
	if err := local.Forget(ctx, settings.KeepDaily, settings.KeepWeekly, settings.KeepMonthly); err != nil {
		return snap.LongID, details, fmt.Errorf("backup written but retention failed: %w", err)
	}
	copied := "local only"
	if offsite != nil {
		if err := offsite.Init(ctx); err != nil {
			return snap.LongID, details, fmt.Errorf("offsite repo init failed: %w", err)
		}
		if err := local.Copy(ctx, offsite); err != nil {
			return snap.LongID, details, fmt.Errorf("local backup ok, offsite copy failed: %w", err)
		}
		copied = "copied offsite"
	}
	return snap.LongID, details + "; " + copied, nil
}

func (e *Engine) doDrill(ctx context.Context, job store.Job, settings store.Settings) (string, string, error) {
	local, _, err := e.clients(settings)
	if err != nil {
		return "", "", err
	}
	snap, err := local.LatestSnapshot(ctx, "job:"+job.ID)
	if err != nil {
		return "", "", fmt.Errorf("no successful backup to drill: %w", err)
	}
	if err := local.Check(ctx); err != nil {
		return snap.LongID, "", fmt.Errorf("repository check failed: %w", err)
	}
	target := filepath.Join(e.Runtime.ScratchDir, fmt.Sprintf("%s-%d", job.ID, time.Now().Unix()))
	defer os.RemoveAll(target)
	id := snap.LongID
	if id == "" {
		id = snap.ID
	}
	if err := local.Restore(ctx, id, target); err != nil {
		return snap.LongID, "", err
	}
	prep, err := recipe.For(job, e.recipeHost())
	if err != nil {
		return snap.LongID, "", err
	}
	details, err := prep.VerifyRestore(ctx, job, target)
	if err != nil {
		return snap.LongID, "", err
	}
	return snap.LongID, "restore drill passed: " + details, nil
}

func (e *Engine) RestoreJob(ctx context.Context, jobID, snapshotID, target string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	settings, err := e.Store.GetSettings()
	if err != nil {
		return err
	}
	job, err := e.Store.GetJob(jobID)
	if err != nil {
		return err
	}
	local, _, err := e.clients(settings)
	if err != nil {
		return err
	}
	if snapshotID == "" {
		snap, err := local.LatestSnapshot(ctx, "job:"+job.ID)
		if err != nil {
			return err
		}
		snapshotID = snap.LongID
		if snapshotID == "" {
			snapshotID = snap.ID
		}
	}
	runID, err := e.Store.StartRun(job.ID, "restore")
	if err != nil {
		return err
	}
	err = local.Restore(ctx, snapshotID, target)
	status := "ok"
	msg := "restored snapshot " + snapshotID + " to " + target
	if err != nil {
		status = "failed"
		msg = err.Error()
	}
	_ = e.Store.FinishRun(runID, status, snapshotID, msg, msg)
	e.emit(ctx, settings, job, "restore", status, msg)
	return err
}

func (e *Engine) recipeHost() recipe.Host {
	return recipe.Host{
		DockerBin:   e.Runtime.DockerBin,
		DataDir:     e.Runtime.DataDir,
		HostDataDir: e.Runtime.HostDataDir,
	}
}

func (e *Engine) clients(settings store.Settings) (*restic.Client, *restic.Client, error) {
	if settings.ResticPassword == "" {
		return nil, nil, fmt.Errorf("backup password is not set")
	}
	if settings.LocalRepo == "" {
		return nil, nil, fmt.Errorf("local backup repository is not set")
	}
	if err := os.MkdirAll(settings.LocalRepo, 0o700); err != nil {
		return nil, nil, err
	}
	passFile := filepath.Join(e.Runtime.DataDir, "restic.password")
	if err := restic.WritePasswordFile(passFile, settings.ResticPassword); err != nil {
		return nil, nil, err
	}
	local := &restic.Client{
		Bin:          e.Runtime.ResticBin,
		Repo:         restic.LocalRepo(settings.LocalRepo),
		PasswordFile: passFile,
	}
	if !settings.HasOffsite() {
		return local, nil, nil
	}
	offsite := &restic.Client{
		Bin:          e.Runtime.ResticBin,
		Repo:         restic.S3Repo(settings.S3Endpoint, settings.S3Bucket),
		PasswordFile: passFile,
		ExtraEnv:     restic.S3Env(settings.S3AccessKey, settings.S3SecretKey, settings.S3Region),
	}
	return local, offsite, nil
}

func (e *Engine) Rekey(ctx context.Context, oldPassword, newPassword string) error {
	settings, err := e.Store.GetSettings()
	if err != nil {
		return err
	}
	settings.ResticPassword = oldPassword
	local, offsite, err := e.clients(settings)
	if err != nil {
		return err
	}
	newFile := filepath.Join(e.Runtime.DataDir, "restic.password.new")
	if err := restic.WritePasswordFile(newFile, newPassword); err != nil {
		return err
	}
	defer os.Remove(newFile)
	if err := rekeyRepo(ctx, local, newFile); err != nil {
		return err
	}
	if offsite != nil {
		if err := rekeyRepo(ctx, offsite, newFile); err != nil {
			return fmt.Errorf("local password changed, offsite rekey failed: %w", err)
		}
	}
	return restic.WritePasswordFile(filepath.Join(e.Runtime.DataDir, "restic.password"), newPassword)
}

func rekeyRepo(ctx context.Context, client *restic.Client, newPasswordFile string) error {
	if err := client.ChangePassword(ctx, newPasswordFile); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unable to open config file") || strings.Contains(strings.ToLower(err.Error()), "does not exist") {
			return nil
		}
		return err
	}
	return nil
}

func (e *Engine) emit(ctx context.Context, settings store.Settings, job store.Job, kind, status, message string) {
	level := "info"
	title := fmt.Sprintf("Keepwell %s succeeded", kind)
	if status != "ok" {
		level = "error"
		title = fmt.Sprintf("Keepwell %s failed", kind)
	}
	if err := e.Notify.Send(ctx, notify.Config{
		NtfyURL:     settings.NtfyURL,
		GotifyURL:   settings.GotifyURL,
		GotifyToken: settings.GotifyToken,
		WebhookURL:  settings.WebhookURL,
	}, notify.Event{
		Title:   title,
		Message: job.Name + ": " + message,
		Level:   level,
		Job:     job.Name,
		Kind:    kind,
	}); err != nil {
		log.Printf("notify %s %s: %v", job.Name, kind, err)
	}
}

type JobStatus struct {
	Job          store.Job
	LastBackup   *store.Run
	LastDrill    *store.Run
	LastBackupOK *store.Run
	LastDrillOK  *store.Run
	State        string
	Advice       string
}

func (e *Engine) Dashboard() ([]JobStatus, string, error) {
	jobs, err := e.Store.ListJobs()
	if err != nil {
		return nil, "", err
	}
	var out []JobStatus
	overall := "protected"
	if len(jobs) == 0 {
		return nil, "setup", nil
	}
	for _, job := range jobs {
		st := JobStatus{Job: job}
		st.LastBackup, _ = e.Store.LatestRun(job.ID, "backup")
		st.LastDrill, _ = e.Store.LatestRun(job.ID, "drill")
		st.LastBackupOK, _ = e.Store.LatestSuccessful(job.ID, "backup")
		st.LastDrillOK, _ = e.Store.LatestSuccessful(job.ID, "drill")
		st.State, st.Advice = classify(st)
		if st.State == "failed" {
			overall = "failed"
		} else if st.State != "protected" && overall != "failed" {
			overall = st.State
		}
		out = append(out, st)
	}
	return out, overall, nil
}

func classify(st JobStatus) (string, string) {
	if !st.Job.Enabled {
		return "paused", "This job is paused."
	}
	if st.LastBackup != nil && st.LastBackup.Status == "failed" {
		return "failed", "The last backup failed. Check the path, disk space, and repository password."
	}
	if st.LastDrill != nil && st.LastDrill.Status == "failed" {
		return "failed", "The last restore drill failed. A backup exists, but it has not been proven restorable."
	}
	if st.LastBackupOK == nil {
		return "attention", "No successful backup yet. Run a backup now."
	}
	if time.Since(st.LastBackupOK.StartedAt) > 36*time.Hour {
		return "attention", "The last successful backup is more than a day old."
	}
	if st.LastDrillOK == nil {
		return "attention", "Backup succeeded. Run a restore drill to prove it can come back."
	}
	if time.Since(st.LastDrillOK.StartedAt) > 8*24*time.Hour {
		return "attention", "The last successful restore drill is more than a week old."
	}
	return "protected", "Last backup and restore drill both succeeded."
}
