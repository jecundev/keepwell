package restic

import "testing"

func TestS3Repo(t *testing.T) {
	got := S3Repo("s3.us-west-004.backblazeb2.com", "family")
	if got != "s3:https://s3.us-west-004.backblazeb2.com/family" {
		t.Fatalf("got %s", got)
	}
	got = S3Repo("http://127.0.0.1:19000", "keepwell")
	if got != "s3:http://127.0.0.1:19000/keepwell" {
		t.Fatalf("got %s", got)
	}
}
