# Keepwell

Encrypted household backups for self-hosted homes, with restore drills that prove the copy can come back.

A backup that has never been restored is only a hope. Keepwell copies your folders and Immich library into an encrypted restic repository, then regularly restores that copy into a scratch space and checks that the files and database actually work.

## What it does

- Protect compose-based home servers: data folders, compose files, and env files
- Immich-aware jobs: fresh Postgres dump, upload location, then a restore drill that boots a scratch Immich stack and checks `/api/server/ping`
- Local disk or USB repository, plus an optional S3-compatible offsite copy
- Nightly backups, retention, and integrity checks
- Household status page: protected, last backup, last drill, and what to do if something is red
- Alerts through ntfy, Gotify, or a webhook

Keepwell uses [restic](https://restic.net) as the backup engine. It does not invent a new repository format.

## Install

You need Docker, the Docker socket, and a folder for backups.

1. Edit `docker-compose.yml` so the backup disk and the folders you want to protect are mounted. Point jobs at the paths **inside** the container, such as `/protected/photos`.
2. Start the service:

```bash
docker compose up -d --build
```

3. Open `http://SERVER:8080`, set an admin password and a backup password, and write the backup password on the [recovery card](RECOVERY.md).
4. Add a folder job or an Immich job, then run **Back up now** and **Run restore drill**.

Mount the Docker socket if you want Immich dumps and restore drills. Keepwell talks to the Immich Postgres container to take a dump, then starts a temporary Immich stack to prove that dump and the photos come back.

## Immich job

Point the job at:

- Immich `UPLOAD_LOCATION`
- The compose file and `.env`
- The Postgres container name, usually `immich_postgres`

The drill restores the dump into scratch Postgres using the same database image as your compose file, starts the matching Immich server image against the restored upload folder, and waits for `/api/server/ping`. After a real disaster, restore into a spare folder and start Immich on the same version that created the dump.

## Offsite copy

Add an S3-compatible endpoint such as Backblaze B2 in setup or settings. After each successful local backup, Keepwell copies snapshots to that repository with the same encryption password.

## Alerts

Failed backups and failed drills send a high-priority message. Successful runs send a quiet confirmation if you configured a destination.

## Sponsorship

Keepwell is free software under the AGPL-3.0. Backup and restore stay free. If it keeps your household data recoverable, you can sponsor development on [GitHub Sponsors](https://github.com/sponsors/jecun).

Before publishing under a different GitHub account, set that username in [`.github/FUNDING.yml`](.github/FUNDING.yml).

## Development

```bash
go test ./...
KEEPWELL_DATA=./data KEEPWELL_LISTEN=:8080 go run ./cmd/keepwell
```

`restic` must be on `PATH` for local runs. The Docker image already includes it.
