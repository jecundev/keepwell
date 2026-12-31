package recipe

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func oldTime() time.Time {
	return time.Now().Add(-2 * time.Hour)
}

func TestFindRestoredUpload(t *testing.T) {
	root := t.TempDir()
	upload := filepath.Join(root, "immich", "upload")
	if err := os.MkdirAll(filepath.Join(upload, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := findRestoredUpload(root, "/srv/immich/upload")
	if err != nil {
		t.Fatal(err)
	}
	if got != upload {
		t.Fatalf("got %s", got)
	}
}
