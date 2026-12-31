# Keepwell recovery card

Print this page. Fill it in. Keep it with your backup disk, not only on the server.

## What this is

Keepwell encrypts household backups. Without the backup password, the copies cannot be opened.

## Fill in

- Keepwell address: `http://SERVER:8080`
- Backup password:
- Local backup folder:
- Offsite endpoint / bucket:
- Offsite access key is stored:
- Jobs protected:

## If the server is gone

1. Install Docker on a replacement machine.
2. Copy this repository, or pull the Keepwell image.
3. Mount the backup disk at `/backups`.
4. Start Keepwell:

```bash
docker compose up -d
```

5. Open the web page and sign in. If the Keepwell database is also gone, complete setup with the **same backup password** and the same local backup folder. Keepwell will reuse the existing encrypted repository.
6. Add the jobs again, then restore each job into a spare folder.
7. For Immich: restore the dump and the upload folder, put them back where Immich expects them, and start Immich on the same version that created the dump.

A restore from the offsite copy uses the same backup password. Install restic if you need to open the repository without Keepwell:

```bash
restic -r /backups/keepwell snapshots
restic -r /backups/keepwell restore latest --target /restore
```

## Check that a restore is real

A restore is finished when:

- The files are present
- Immich starts and shows photos
- You can sign in

A green backup with no restore drill is only a hope.
