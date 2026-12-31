package schedule

import (
	"context"
	"log"
	"strings"
	"time"

	"keepwell/internal/engine"
	"keepwell/internal/store"
)

type Scheduler struct {
	Store  *store.Store
	Engine *engine.Engine
}

func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	s.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context) {
	jobs, err := s.Store.ListJobs()
	if err != nil {
		log.Printf("schedule: list jobs: %v", err)
		return
	}
	now := time.Now()
	for _, job := range jobs {
		if !job.Enabled {
			continue
		}
		if dueToday(job.BackupAt, now) && !ranSince(s.Store, job.ID, "backup", startOfDay(now)) {
			go s.runBackup(job.ID)
		}
		if strings.EqualFold(now.Weekday().String(), job.DrillWeekday) && dueToday(job.DrillAt, now) && !ranSince(s.Store, job.ID, "drill", startOfDay(now)) {
			go s.runDrill(job.ID)
		}
	}
}

func (s *Scheduler) runBackup(jobID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	if err := s.Engine.BackupJob(ctx, jobID); err != nil {
		log.Printf("scheduled backup %s: %v", jobID, err)
	}
}

func (s *Scheduler) runDrill(jobID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	if err := s.Engine.DrillJob(ctx, jobID); err != nil {
		log.Printf("scheduled drill %s: %v", jobID, err)
	}
}

func dueToday(hhmm string, now time.Time) bool {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return false
	}
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	return !now.Before(scheduled)
}

func startOfDay(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

func ranSince(st *store.Store, jobID, kind string, since time.Time) bool {
	run, err := st.LatestRun(jobID, kind)
	if err != nil || run == nil {
		return false
	}
	return !run.StartedAt.Local().Before(since)
}
