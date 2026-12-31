package store

import (
	"path/filepath"
	"testing"
)

func TestJobsAndRuns(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	job := Job{ID: "photos", Name: "Photos", Recipe: "generic", Paths: []string{"/srv/photos"}, BackupAt: "02:00", DrillWeekday: "Sunday", DrillAt: "04:00", Enabled: true}
	if err := st.SaveJob(job); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetJob("photos")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Photos" || len(got.Paths) != 1 {
		t.Fatalf("unexpected job: %+v", got)
	}
	id, err := st.StartRun("photos", "backup")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRun(id, "ok", "abc", "done", "details"); err != nil {
		t.Fatal(err)
	}
	run, err := st.LatestSuccessful("photos", "backup")
	if err != nil || run == nil || run.SnapshotID != "abc" {
		t.Fatalf("latest success: %+v %v", run, err)
	}
	if _, err := st.GetJob("missing"); err == nil || err.Error() != "job not found" {
		t.Fatalf("missing job: %v", err)
	}
}
