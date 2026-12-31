package recipe

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"keepwell/internal/store"
)

type Immich struct {
	Host Host
}

func (im Immich) Prepare(ctx context.Context, job store.Job, stagingDir string) (Plan, error) {
	upload := strings.TrimSpace(job.ImmichUpload)
	if upload == "" {
		return Plan{}, fmt.Errorf("immich job needs the upload path")
	}
	if _, err := os.Stat(upload); err != nil {
		return Plan{}, fmt.Errorf("immich upload path: %w", err)
	}

	jobStage := filepath.Join(stagingDir, job.ID)
	if err := os.MkdirAll(jobStage, 0o700); err != nil {
		return Plan{}, err
	}

	dumpPath, err := im.freshDump(ctx, job, jobStage)
	if err != nil {
		dumpPath, err = latestExistingDump(upload)
		if err != nil {
			return Plan{}, fmt.Errorf("could not create or find an Immich database dump: %w", err)
		}
	}

	paths := []string{upload, dumpPath}
	if job.ImmichCompose != "" {
		if _, err := os.Stat(job.ImmichCompose); err != nil {
			return Plan{}, fmt.Errorf("immich compose file: %w", err)
		}
		paths = append(paths, job.ImmichCompose)
	}
	if job.ImmichEnv != "" {
		if _, err := os.Stat(job.ImmichEnv); err != nil {
			return Plan{}, fmt.Errorf("immich env file: %w", err)
		}
		paths = append(paths, job.ImmichEnv)
	}

	return Plan{
		JobID:    job.ID,
		Name:     job.Name,
		Recipe:   job.Recipe,
		Tag:      "job:" + job.ID,
		Paths:    unique(paths),
		DumpFile: dumpPath,
	}, nil
}

func (im Immich) VerifyRestore(ctx context.Context, job store.Job, restoreDir string) (string, error) {
	dump, err := findDump(restoreDir)
	if err != nil {
		return "", err
	}
	photos, err := countMedia(restoreDir)
	if err != nil {
		return "", err
	}
	if photos == 0 {
		return "", fmt.Errorf("restore drill found no photo or video files")
	}
	upload, err := findRestoredUpload(restoreDir, job.ImmichUpload)
	if err != nil {
		return "", err
	}
	spec, err := loadStackSpec(job.ImmichCompose, job.ImmichEnv, job.ImmichPGUser, job.ImmichPGDatabase)
	if err != nil {
		return "", err
	}

	if spec.ServerImage != "" {
		details, err := im.bootScratchImmich(ctx, spec, dump, upload)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("dump %s restored; %d media files present; %s", filepath.Base(dump), photos, details), nil
	}
	dbMsg, err := im.restoreDumpIntoScratchPostgres(ctx, dump, spec)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("dump %s restored; %d media files present; %s", filepath.Base(dump), photos, dbMsg), nil
}

func (im Immich) freshDump(ctx context.Context, job store.Job, stage string) (string, error) {
	container := strings.TrimSpace(job.ImmichPGContainer)
	if container == "" {
		return "", fmt.Errorf("no postgres container configured")
	}
	user := job.ImmichPGUser
	if user == "" {
		user = "postgres"
	}
	db := job.ImmichPGDatabase
	if db == "" {
		db = "immich"
	}
	out := filepath.Join(stage, fmt.Sprintf("immich-%s.sql.gz", time.Now().UTC().Format("20060102-150405")))
	bin := im.docker()
	cmd := exec.CommandContext(ctx, bin, "exec", container, "pg_dump", "-U", user, "-d", db, "--clean", "--if-exists")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = cmd.Process.Kill()
		return "", err
	}
	gz := gzip.NewWriter(f)
	_, copyErr := io.Copy(gz, stdout)
	closeErr := gz.Close()
	fileErr := f.Close()
	waitErr := cmd.Wait()
	if copyErr != nil || closeErr != nil || fileErr != nil || waitErr != nil {
		_ = os.Remove(out)
		if waitErr != nil {
			return "", fmt.Errorf("pg_dump: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("write dump failed")
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() < 32 {
		_ = os.Remove(out)
		return "", fmt.Errorf("pg_dump produced an empty file")
	}
	return out, nil
}

func (im Immich) restoreDumpIntoScratchPostgres(ctx context.Context, dump string, spec stackSpec) (string, error) {
	bin := im.docker()
	if _, err := exec.LookPath(bin); err != nil {
		return "", fmt.Errorf("docker is required for Immich restore drills: %w", err)
	}
	name := fmt.Sprintf("keepwell-drill-pg-%d", time.Now().UnixNano())
	run := exec.CommandContext(ctx, bin, "run", "-d", "--rm", "--name", name,
		"--shm-size", "128m",
		"-e", "POSTGRES_PASSWORD="+spec.DBPassword,
		"-e", "POSTGRES_USER="+spec.DBUser,
		"-e", "POSTGRES_DB="+spec.DBName,
		spec.DatabaseImage,
	)
	if out, err := run.CombinedOutput(); err != nil {
		return "", fmt.Errorf("start scratch postgres: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer im.removeContainer(name)

	if err := waitPostgres(ctx, bin, name, spec.DBUser, spec.DBName); err != nil {
		return "", err
	}
	if err := restoreDump(ctx, bin, name, dump, spec); err != nil {
		return "", err
	}

	tables, err := publicTableCount(ctx, bin, name, spec)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scratch postgres has %s public tables", tables), nil
}

func (im Immich) bootScratchImmich(ctx context.Context, spec stackSpec, dump, upload string) (string, error) {
	bin := im.docker()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	network := "keepwell-drill-" + suffix
	pg := "keepwell-drill-db-" + suffix
	redis := "keepwell-drill-redis-" + suffix
	server := "keepwell-drill-immich-" + suffix

	if out, err := exec.CommandContext(ctx, bin, "network", "create", network).CombinedOutput(); err != nil {
		return "", fmt.Errorf("create drill network: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer func() { _ = exec.Command(bin, "network", "rm", network).Run() }()
	defer im.removeContainer(server)
	defer im.removeContainer(redis)
	defer im.removeContainer(pg)

	pgRun := exec.CommandContext(ctx, bin, "run", "-d", "--rm", "--name", pg, "--network", network,
		"--shm-size", "128m",
		"-e", "POSTGRES_PASSWORD="+spec.DBPassword,
		"-e", "POSTGRES_USER="+spec.DBUser,
		"-e", "POSTGRES_DB="+spec.DBName,
		spec.DatabaseImage,
	)
	if out, err := pgRun.CombinedOutput(); err != nil {
		return "", fmt.Errorf("start drill postgres: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := waitPostgres(ctx, bin, pg, spec.DBUser, spec.DBName); err != nil {
		return "", err
	}
	if err := restoreDump(ctx, bin, pg, dump, spec); err != nil {
		return "", err
	}
	tables, err := publicTableCount(ctx, bin, pg, spec)
	if err != nil {
		return "", err
	}

	redisRun := exec.CommandContext(ctx, bin, "run", "-d", "--rm", "--name", redis, "--network", network, spec.RedisImage)
	if out, err := redisRun.CombinedOutput(); err != nil {
		return "", fmt.Errorf("start drill redis: %w: %s", err, strings.TrimSpace(string(out)))
	}

	hostUpload := im.Host.Map(upload)
	serverRun := exec.CommandContext(ctx, bin, "run", "-d", "--rm", "--name", server, "--network", network,
		"-v", hostUpload+":/data",
		"-e", "DB_HOSTNAME="+pg,
		"-e", "DB_USERNAME="+spec.DBUser,
		"-e", "DB_PASSWORD="+spec.DBPassword,
		"-e", "DB_DATABASE_NAME="+spec.DBName,
		"-e", "REDIS_HOSTNAME="+redis,
		spec.ServerImage,
	)
	if out, err := serverRun.CombinedOutput(); err != nil {
		return "", fmt.Errorf("start scratch Immich: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := waitImmichPing(ctx, bin, server); err != nil {
		return "", err
	}
	return fmt.Sprintf("scratch postgres has %s public tables; scratch Immich answered /api/server/ping", tables), nil
}

func publicTableCount(ctx context.Context, bin, name string, spec stackSpec) (string, error) {
	countCmd := exec.CommandContext(ctx, bin, "exec", name, "psql", "-U", spec.DBUser, "-d", spec.DBName, "-tAc", "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='public'")
	out, err := countCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("inspect restored database: %w: %s", err, strings.TrimSpace(string(out)))
	}
	tables := strings.TrimSpace(string(out))
	if tables == "0" || tables == "" {
		return "", fmt.Errorf("restored database has no tables")
	}
	return tables, nil
}

func (im Immich) docker() string {
	if im.Host.DockerBin != "" {
		return im.Host.DockerBin
	}
	return "docker"
}

func (im Immich) removeContainer(name string) {
	_ = exec.Command(im.docker(), "rm", "-f", name).Run()
}

func restoreDump(ctx context.Context, bin, name, dump string, spec stackSpec) error {
	sqlReader, closer, err := openDump(dump)
	if err != nil {
		return err
	}
	defer closer()

	if looksLikeCustomDump(dump) {
		return pgRestore(ctx, bin, name, dump, spec)
	}

	psql := exec.CommandContext(ctx, bin, "exec", "-i", name, "psql", "-U", spec.DBUser, "-d", spec.DBName, "-v", "ON_ERROR_STOP=1")
	psql.Stdin = sqlReader
	out, err := psql.CombinedOutput()
	if err != nil {
		return fmt.Errorf("restore dump: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func looksLikeCustomDump(path string) bool {
	name := strings.ToLower(path)
	return strings.HasSuffix(name, ".dump") || strings.HasSuffix(name, ".backup")
}

func pgRestore(ctx context.Context, bin, name, dump string, spec stackSpec) error {
	f, err := os.Open(dump)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.CommandContext(ctx, bin, "exec", "-i", name, "pg_restore", "-U", spec.DBUser, "-d", spec.DBName, "--no-owner")
	cmd.Stdin = f
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pg_restore: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func waitPostgres(ctx context.Context, bin, name, user, db string) error {
	deadline := time.Now().Add(90 * time.Second)
	readyCount := 0
	for time.Now().Before(deadline) {
		cmd := exec.CommandContext(ctx, bin, "exec", name, "psql", "-U", user, "-d", db, "-tAc", "SELECT 1")
		if err := cmd.Run(); err == nil {
			readyCount++
			if readyCount >= 2 {
				return nil
			}
		} else {
			readyCount = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("scratch postgres did not become ready")
}

func waitImmichPing(ctx context.Context, bin, name string) error {
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		if pingImmich(ctx, bin, name) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	logs, _ := exec.Command(bin, "logs", "--tail", "40", name).CombinedOutput()
	return fmt.Errorf("scratch Immich did not answer /api/server/ping: %s", strings.TrimSpace(string(logs)))
}

func pingImmich(ctx context.Context, bin, name string) bool {
	attempts := [][]string{
		{"exec", name, "curl", "-fsS", "-m", "2", "http://127.0.0.1:2283/api/server/ping"},
		{"exec", name, "wget", "-qO-", "http://127.0.0.1:2283/api/server/ping"},
	}
	for _, args := range attempts {
		out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
		if err == nil && strings.Contains(string(out), `"res":"pong"`) {
			return true
		}
	}
	return false
}

func latestExistingDump(upload string) (string, error) {
	dir := filepath.Join(upload, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	type cand struct {
		path string
		mod  time.Time
	}
	var dumps []cand
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !(strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".sql.gz") || strings.HasSuffix(name, ".dump") || strings.Contains(name, "backup")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		dumps = append(dumps, cand{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
	}
	if len(dumps) == 0 {
		return "", fmt.Errorf("no dump files in %s", dir)
	}
	sort.Slice(dumps, func(i, j int) bool { return dumps[i].mod.After(dumps[j].mod) })
	return dumps[0].path, nil
}

func findDump(root string) (string, error) {
	var found string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		name := strings.ToLower(info.Name())
		if strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".sql.gz") || strings.HasSuffix(name, ".dump") {
			found = path
			return io.EOF
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("restored tree has no database dump")
	}
	return found, nil
}

func findRestoredUpload(restoreDir, original string) (string, error) {
	candidates := []string{
		filepath.Join(restoreDir, original),
		filepath.Join(restoreDir, strings.TrimPrefix(original, string(filepath.Separator))),
		filepath.Join(restoreDir, filepath.Base(original)),
	}
	for _, candidate := range candidates {
		if isUploadDir(candidate) {
			return candidate, nil
		}
	}
	var found string
	_ = filepath.Walk(restoreDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.IsDir() {
			return err
		}
		if isUploadDir(path) {
			found = path
			return io.EOF
		}
		return nil
	})
	if found == "" {
		return "", fmt.Errorf("restored tree has no Immich upload folder")
	}
	return found, nil
}

func isUploadDir(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, name := range []string{"library", "thumbs", "encoded-video", "profile", "backups"} {
		if st, err := os.Stat(filepath.Join(path, name)); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func countMedia(root string) (int, error) {
	n := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		ext := strings.ToLower(filepath.Ext(info.Name()))
		switch ext {
		case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".mp4", ".mov", ".avi":
			n++
		}
		return nil
	})
	return n, err
}

func openDump(path string) (io.Reader, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		return gz, func() { _ = gz.Close(); _ = f.Close() }, nil
	}
	return f, func() { _ = f.Close() }, nil
}

func unique(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
