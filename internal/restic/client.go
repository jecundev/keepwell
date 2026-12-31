package restic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Client struct {
	Bin          string
	Repo         string
	PasswordFile string
	ExtraEnv     []string
}

type Snapshot struct {
	ID       string    `json:"short_id"`
	LongID   string    `json:"id"`
	Time     time.Time `json:"time"`
	Tags     []string  `json:"tags"`
	Paths    []string  `json:"paths"`
	Hostname string    `json:"hostname"`
}

type backupStatus struct {
	MessageType  string `json:"message_type"`
	SnapshotID   string `json:"snapshot_id"`
	FilesNew     int    `json:"files_new"`
	FilesChanged int    `json:"files_changed"`
	DataAdded    int64  `json:"data_added"`
}

func (c *Client) Init(ctx context.Context) error {
	_, err := c.run(ctx, "init")
	if err != nil && strings.Contains(err.Error(), "already initialized") {
		return nil
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "config file already exists") {
		return nil
	}
	return err
}

func (c *Client) Backup(ctx context.Context, paths []string, tags []string) (Snapshot, string, error) {
	args := []string{"backup", "--json"}
	for _, tag := range tags {
		args = append(args, "--tag", tag)
	}
	args = append(args, paths...)
	out, err := c.run(ctx, args...)
	if err != nil {
		return Snapshot{}, out, err
	}
	var snapID string
	var summary backupStatus
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg backupStatus
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if msg.MessageType == "summary" {
			summary = msg
			snapID = msg.SnapshotID
		}
	}
	if snapID == "" {
		return Snapshot{}, out, fmt.Errorf("restic backup finished without a snapshot id")
	}
	short := snapID
	if len(short) > 8 {
		short = short[:8]
	}
	details := fmt.Sprintf("snapshot %s, %d new files, %d changed, %d bytes added", short, summary.FilesNew, summary.FilesChanged, summary.DataAdded)
	return Snapshot{ID: short, LongID: snapID, Tags: tags, Paths: paths, Time: time.Now().UTC()}, details, nil
}

func (c *Client) Snapshots(ctx context.Context) ([]Snapshot, error) {
	out, err := c.run(ctx, "snapshots", "--json")
	if err != nil {
		return nil, err
	}
	var snaps []Snapshot
	if err := json.Unmarshal([]byte(out), &snaps); err != nil {
		return nil, fmt.Errorf("parse snapshots: %w", err)
	}
	return snaps, nil
}

func (c *Client) LatestSnapshot(ctx context.Context, tag string) (Snapshot, error) {
	snaps, err := c.Snapshots(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	var latest Snapshot
	found := false
	for _, snap := range snaps {
		if tag != "" && !hasTag(snap.Tags, tag) {
			continue
		}
		if !found || snap.Time.After(latest.Time) {
			latest = snap
			found = true
		}
	}
	if !found {
		return Snapshot{}, fmt.Errorf("no snapshots found")
	}
	if latest.ID == "" && len(latest.LongID) >= 8 {
		latest.ID = latest.LongID[:8]
	}
	return latest, nil
}

func (c *Client) Restore(ctx context.Context, snapshotID, target string) error {
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	_, err := c.run(ctx, "restore", snapshotID, "--target", target)
	return err
}

func (c *Client) Check(ctx context.Context) error {
	_, err := c.run(ctx, "check")
	return err
}

func (c *Client) Forget(ctx context.Context, daily, weekly, monthly int) error {
	_, err := c.run(ctx, "forget", "--prune",
		"--keep-daily", fmt.Sprintf("%d", daily),
		"--keep-weekly", fmt.Sprintf("%d", weekly),
		"--keep-monthly", fmt.Sprintf("%d", monthly),
	)
	return err
}

func (c *Client) ChangePassword(ctx context.Context, newPasswordFile string) error {
	_, err := c.run(ctx, "key", "passwd", "--new-password-file", newPasswordFile)
	return err
}

func (c *Client) Copy(ctx context.Context, dest *Client) error {
	args := []string{
		"copy",
		"--repo2", dest.Repo,
		"--password-file2", dest.PasswordFile,
	}
	cmd := c.command(ctx, args...)
	cmd.Env = append(cmd.Env, dest.ExtraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("restic copy: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	cmd := c.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("restic %s: %w: %s", args[0], err, msg)
	}
	if stdout.Len() > 0 {
		return stdout.String(), nil
	}
	return stderr.String(), nil
}

func (c *Client) command(ctx context.Context, args ...string) *exec.Cmd {
	bin := c.Bin
	if bin == "" {
		bin = "restic"
	}
	full := append([]string{"-r", c.Repo, "--password-file", c.PasswordFile}, args...)
	cmd := exec.CommandContext(ctx, bin, full...)
	cmd.Env = append(os.Environ(), c.ExtraEnv...)
	return cmd
}

func hasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

func WritePasswordFile(path, password string) error {
	return os.WriteFile(path, []byte(password+"\n"), 0o600)
}

func LocalRepo(path string) string {
	return path
}

func S3Repo(endpoint, bucket string) string {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	bucket = strings.Trim(strings.TrimSpace(bucket), "/")
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	return "s3:" + endpoint + "/" + bucket
}

func S3Env(accessKey, secretKey, region string) []string {
	if region == "" {
		region = "us-east-1"
	}
	return []string{
		"AWS_ACCESS_KEY_ID=" + accessKey,
		"AWS_SECRET_ACCESS_KEY=" + secretKey,
		"AWS_DEFAULT_REGION=" + region,
	}
}
