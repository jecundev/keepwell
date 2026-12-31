package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type Settings struct {
	AdminHash      string
	ResticPassword string
	LocalRepo      string
	S3Endpoint     string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    string
	S3Region       string
	NtfyURL        string
	GotifyURL      string
	GotifyToken    string
	WebhookURL     string
	SetupComplete  bool
	KeepDaily      int
	KeepWeekly     int
	KeepMonthly    int
}

type Job struct {
	ID                string
	Name              string
	Recipe            string
	Paths             []string
	ImmichUpload      string
	ImmichCompose     string
	ImmichEnv         string
	ImmichPGContainer string
	ImmichPGUser      string
	ImmichPGDatabase  string
	BackupAt          string
	DrillWeekday      string
	DrillAt           string
	Enabled           bool
	CreatedAt         time.Time
}

type Run struct {
	ID         int64
	JobID      string
	JobName    string
	Kind       string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	SnapshotID string
	Message    string
	Details    string
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  recipe TEXT NOT NULL,
  paths_json TEXT NOT NULL DEFAULT '[]',
  immich_upload TEXT NOT NULL DEFAULT '',
  immich_compose TEXT NOT NULL DEFAULT '',
  immich_env TEXT NOT NULL DEFAULT '',
  immich_pg_container TEXT NOT NULL DEFAULT '',
  immich_pg_user TEXT NOT NULL DEFAULT 'postgres',
  immich_pg_database TEXT NOT NULL DEFAULT 'immich',
  backup_at TEXT NOT NULL DEFAULT '02:00',
  drill_weekday TEXT NOT NULL DEFAULT 'Sunday',
  drill_at TEXT NOT NULL DEFAULT '04:00',
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS runs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  started_at TEXT NOT NULL,
  finished_at TEXT,
  snapshot_id TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL DEFAULT '',
  details TEXT NOT NULL DEFAULT '',
  FOREIGN KEY(job_id) REFERENCES jobs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS runs_job_started ON runs(job_id, started_at DESC);
`)
	return err
}

func (s *Store) GetSettings() (Settings, error) {
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return Settings{}, err
	}
	defer rows.Close()
	vals := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return Settings{}, err
		}
		vals[k] = v
	}
	st := Settings{
		AdminHash:      vals["admin_hash"],
		ResticPassword: vals["restic_password"],
		LocalRepo:      vals["local_repo"],
		S3Endpoint:     vals["s3_endpoint"],
		S3Bucket:       vals["s3_bucket"],
		S3AccessKey:    vals["s3_access_key"],
		S3SecretKey:    vals["s3_secret_key"],
		S3Region:       vals["s3_region"],
		NtfyURL:        vals["ntfy_url"],
		GotifyURL:      vals["gotify_url"],
		GotifyToken:    vals["gotify_token"],
		WebhookURL:     vals["webhook_url"],
		SetupComplete:  vals["setup_complete"] == "1",
		KeepDaily:      atoiDefault(vals["keep_daily"], 7),
		KeepWeekly:     atoiDefault(vals["keep_weekly"], 4),
		KeepMonthly:    atoiDefault(vals["keep_monthly"], 6),
	}
	if st.S3Region == "" {
		st.S3Region = "us-east-1"
	}
	return st, rows.Err()
}

func (s *Store) SaveSettings(st Settings) error {
	pairs := map[string]string{
		"admin_hash":      st.AdminHash,
		"restic_password": st.ResticPassword,
		"local_repo":      st.LocalRepo,
		"s3_endpoint":     st.S3Endpoint,
		"s3_bucket":       st.S3Bucket,
		"s3_access_key":   st.S3AccessKey,
		"s3_secret_key":   st.S3SecretKey,
		"s3_region":       st.S3Region,
		"ntfy_url":        st.NtfyURL,
		"gotify_url":      st.GotifyURL,
		"gotify_token":    st.GotifyToken,
		"webhook_url":     st.WebhookURL,
		"keep_daily":      fmt.Sprintf("%d", st.KeepDaily),
		"keep_weekly":     fmt.Sprintf("%d", st.KeepWeekly),
		"keep_monthly":    fmt.Sprintf("%d", st.KeepMonthly),
	}
	if st.SetupComplete {
		pairs["setup_complete"] = "1"
	} else {
		pairs["setup_complete"] = "0"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range pairs {
		if _, err := tx.Exec(`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListJobs() ([]Job, error) {
	rows, err := s.db.Query(`SELECT id, name, recipe, paths_json, immich_upload, immich_compose, immich_env, immich_pg_container, immich_pg_user, immich_pg_database, backup_at, drill_weekday, drill_at, enabled, created_at FROM jobs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) GetJob(id string) (Job, error) {
	row := s.db.QueryRow(`SELECT id, name, recipe, paths_json, immich_upload, immich_compose, immich_env, immich_pg_container, immich_pg_user, immich_pg_database, backup_at, drill_weekday, drill_at, enabled, created_at FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row)
	if err == sql.ErrNoRows {
		return Job{}, fmt.Errorf("job not found")
	}
	return job, err
}

func (s *Store) SaveJob(job Job) error {
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	paths, err := json.Marshal(job.Paths)
	if err != nil {
		return err
	}
	enabled := 0
	if job.Enabled {
		enabled = 1
	}
	_, err = s.db.Exec(`
INSERT INTO jobs(id, name, recipe, paths_json, immich_upload, immich_compose, immich_env, immich_pg_container, immich_pg_user, immich_pg_database, backup_at, drill_weekday, drill_at, enabled, created_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  name=excluded.name,
  recipe=excluded.recipe,
  paths_json=excluded.paths_json,
  immich_upload=excluded.immich_upload,
  immich_compose=excluded.immich_compose,
  immich_env=excluded.immich_env,
  immich_pg_container=excluded.immich_pg_container,
  immich_pg_user=excluded.immich_pg_user,
  immich_pg_database=excluded.immich_pg_database,
  backup_at=excluded.backup_at,
  drill_weekday=excluded.drill_weekday,
  drill_at=excluded.drill_at,
  enabled=excluded.enabled
`, job.ID, job.Name, job.Recipe, string(paths), job.ImmichUpload, job.ImmichCompose, job.ImmichEnv, job.ImmichPGContainer, job.ImmichPGUser, job.ImmichPGDatabase, job.BackupAt, job.DrillWeekday, job.DrillAt, enabled, job.CreatedAt.Format(time.RFC3339))
	return err
}

func (s *Store) DeleteJob(id string) error {
	_, err := s.db.Exec(`DELETE FROM jobs WHERE id = ?`, id)
	return err
}

func (s *Store) StartRun(jobID, kind string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO runs(job_id, kind, status, started_at) VALUES(?,?,?,?)`, jobID, kind, "running", time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishRun(id int64, status, snapshotID, message, details string) error {
	_, err := s.db.Exec(`UPDATE runs SET status=?, finished_at=?, snapshot_id=?, message=?, details=? WHERE id=?`,
		status, time.Now().UTC().Format(time.RFC3339), snapshotID, message, details, id)
	return err
}

func (s *Store) ListRuns(limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
SELECT runs.id, runs.job_id, COALESCE(jobs.name, ''), runs.kind, runs.status, runs.started_at, runs.finished_at, runs.snapshot_id, runs.message, runs.details
FROM runs LEFT JOIN jobs ON jobs.id = runs.job_id
ORDER BY runs.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

func (s *Store) LatestRun(jobID, kind string) (*Run, error) {
	row := s.db.QueryRow(`
SELECT runs.id, runs.job_id, COALESCE(jobs.name, ''), runs.kind, runs.status, runs.started_at, runs.finished_at, runs.snapshot_id, runs.message, runs.details
FROM runs LEFT JOIN jobs ON jobs.id = runs.job_id
WHERE runs.job_id = ? AND runs.kind = ?
ORDER BY runs.id DESC LIMIT 1`, jobID, kind)
	run, err := scanRun(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Store) LatestSuccessful(jobID, kind string) (*Run, error) {
	row := s.db.QueryRow(`
SELECT runs.id, runs.job_id, COALESCE(jobs.name, ''), runs.kind, runs.status, runs.started_at, runs.finished_at, runs.snapshot_id, runs.message, runs.details
FROM runs LEFT JOIN jobs ON jobs.id = runs.job_id
WHERE runs.job_id = ? AND runs.kind = ? AND runs.status = 'ok'
ORDER BY runs.id DESC LIMIT 1`, jobID, kind)
	run, err := scanRun(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Store) RunningCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM runs WHERE status = 'running'`).Scan(&n)
	return n, err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanJob(row scanner) (Job, error) {
	var job Job
	var pathsJSON, created string
	var enabled int
	if err := row.Scan(&job.ID, &job.Name, &job.Recipe, &pathsJSON, &job.ImmichUpload, &job.ImmichCompose, &job.ImmichEnv, &job.ImmichPGContainer, &job.ImmichPGUser, &job.ImmichPGDatabase, &job.BackupAt, &job.DrillWeekday, &job.DrillAt, &enabled, &created); err != nil {
		return Job{}, err
	}
	if err := json.Unmarshal([]byte(pathsJSON), &job.Paths); err != nil {
		return Job{}, err
	}
	job.Enabled = enabled == 1
	t, err := time.Parse(time.RFC3339, created)
	if err != nil {
		return Job{}, err
	}
	job.CreatedAt = t
	return job, nil
}

func scanRuns(rows *sql.Rows) ([]Run, error) {
	var runs []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func scanRun(row scanner) (Run, error) {
	var run Run
	var started string
	var finished sql.NullString
	if err := row.Scan(&run.ID, &run.JobID, &run.JobName, &run.Kind, &run.Status, &started, &finished, &run.SnapshotID, &run.Message, &run.Details); err != nil {
		return Run{}, err
	}
	t, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return Run{}, err
	}
	run.StartedAt = t
	if finished.Valid && finished.String != "" {
		ft, err := time.Parse(time.RFC3339, finished.String)
		if err != nil {
			return Run{}, err
		}
		run.FinishedAt = &ft
	}
	return run, nil
}

func atoiDefault(s string, fallback int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n <= 0 {
		return fallback
	}
	return n
}

func (st Settings) HasOffsite() bool {
	return strings.TrimSpace(st.S3Endpoint) != "" && strings.TrimSpace(st.S3Bucket) != "" && strings.TrimSpace(st.S3AccessKey) != "" && strings.TrimSpace(st.S3SecretKey) != ""
}
