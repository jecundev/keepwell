package recipe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadStackSpec(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "docker-compose.yml")
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(compose, []byte(`
services:
  immich-server:
    image: ghcr.io/immich-app/immich-server:${IMMICH_VERSION:-release}
  redis:
    image: docker.io/valkey/valkey:9
  database:
    image: ghcr.io/immich-app/postgres:19-vectorchord1.5.0
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("IMMICH_VERSION=v2.4.1\nDB_USERNAME=immich\nDB_DATABASE_NAME=immich\nDB_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := loadStackSpec(compose, env, "postgres", "immich")
	if err != nil {
		t.Fatal(err)
	}
	if spec.ServerImage != "ghcr.io/immich-app/immich-server:v2.4.1" {
		t.Fatalf("server image %s", spec.ServerImage)
	}
	if spec.DatabaseImage != "ghcr.io/immich-app/postgres:19-vectorchord1.5.0" {
		t.Fatalf("database image %s", spec.DatabaseImage)
	}
	if spec.DBUser != "immich" || spec.DBPassword != "secret" {
		t.Fatalf("db creds %+v", spec)
	}
}

func TestLatestExistingDumpPicksNewest(t *testing.T) {
	upload := t.TempDir()
	backups := filepath.Join(upload, "backups")
	if err := os.MkdirAll(backups, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(backups, "old.sql.gz")
	newer := filepath.Join(backups, "immich-db-backup.sql.gz")
	if err := os.WriteFile(old, []byte("old-dump-bytes-here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("new-dump-bytes-here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, oldTime(), oldTime()); err != nil {
		t.Fatal(err)
	}
	got, err := latestExistingDump(upload)
	if err != nil {
		t.Fatal(err)
	}
	if got != newer {
		t.Fatalf("got %s", got)
	}
}
