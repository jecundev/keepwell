package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"keepwell/internal/engine"
	"keepwell/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

type Server struct {
	Store  *store.Store
	Engine *engine.Engine
	tmpl   *template.Template
	mux    *http.ServeMux
	mu     sync.Mutex
	sess   map[string]time.Time
}

func New(st *store.Store, eng *engine.Engine) (*Server, error) {
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"fmtDate": func(t time.Time) string {
			if t.IsZero() {
				return "never"
			}
			return t.Local().Format("2006-01-02")
		},
		"fmtClock": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Local().Format("15:04")
		},
		"fmtTimePtr": func(t *time.Time) string {
			if t == nil {
				return "never"
			}
			return t.Local().Format("2006-01-02 15:04")
		},
		"runTime": func(r *store.Run) string {
			if r == nil {
				return "never"
			}
			return r.StartedAt.Local().Format("2006-01-02 15:04")
		},
		"runStatus": func(r *store.Run) string {
			if r == nil {
				return "none"
			}
			return r.Status
		},
		"runMsg": func(r *store.Run) string {
			if r == nil {
				return ""
			}
			return r.Message
		},
	}).ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s := &Server{Store: st, Engine: eng, tmpl: tmpl, mux: http.NewServeMux(), sess: map[string]time.Time{}}
	static, err := fs.Sub(assets, "static")
	if err != nil {
		return nil, err
	}
	s.mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	s.mux.HandleFunc("/", s.handleHome)
	s.mux.HandleFunc("/setup", s.handleSetup)
	s.mux.HandleFunc("/login", s.handleLogin)
	s.mux.HandleFunc("/logout", s.handleLogout)
	s.mux.HandleFunc("/jobs/new", s.handleJobForm)
	s.mux.HandleFunc("/jobs/save", s.handleJobSave)
	s.mux.HandleFunc("/jobs/delete", s.handleJobDelete)
	s.mux.HandleFunc("/jobs/backup", s.handleBackup)
	s.mux.HandleFunc("/jobs/drill", s.handleDrill)
	s.mux.HandleFunc("/jobs/restore", s.handleRestore)
	s.mux.HandleFunc("/history", s.handleHistory)
	s.mux.HandleFunc("/settings", s.handleSettings)
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return s, nil
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

type pageData struct {
	Title    string
	Error    string
	Notice   string
	Settings store.Settings
	Jobs     []engine.JobStatus
	Overall  string
	Runs     []store.Run
	Job      store.Job
	CSRF     string
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	settings, err := s.Store.GetSettings()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if !settings.SetupComplete {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if !s.authed(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	jobs, overall, err := s.Engine.Dashboard()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.render(w, "dashboard.html", pageData{
		Title:    "Keepwell",
		Settings: settings,
		Jobs:     jobs,
		Overall:  overall,
		Notice:   r.URL.Query().Get("notice"),
		Error:    r.URL.Query().Get("error"),
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	settings, err := s.Store.GetSettings()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if settings.SetupComplete {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodGet {
		s.render(w, "setup.html", pageData{Title: "Set up Keepwell", Settings: settings})
		return
	}
	if err := r.ParseForm(); err != nil {
		s.render(w, "setup.html", pageData{Title: "Set up Keepwell", Error: err.Error()})
		return
	}
	admin := r.FormValue("admin_password")
	resticPass := r.FormValue("restic_password")
	localRepo := strings.TrimSpace(r.FormValue("local_repo"))
	if len(admin) < 8 || len(resticPass) < 8 || localRepo == "" {
		s.render(w, "setup.html", pageData{Title: "Set up Keepwell", Error: "Use passwords of at least 8 characters and choose a local backup folder."})
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(admin), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	settings.AdminHash = string(hash)
	settings.ResticPassword = resticPass
	settings.LocalRepo = localRepo
	settings.S3Endpoint = strings.TrimSpace(r.FormValue("s3_endpoint"))
	settings.S3Bucket = strings.TrimSpace(r.FormValue("s3_bucket"))
	settings.S3AccessKey = strings.TrimSpace(r.FormValue("s3_access_key"))
	settings.S3SecretKey = strings.TrimSpace(r.FormValue("s3_secret_key"))
	settings.S3Region = strings.TrimSpace(r.FormValue("s3_region"))
	settings.NtfyURL = strings.TrimSpace(r.FormValue("ntfy_url"))
	settings.GotifyURL = strings.TrimSpace(r.FormValue("gotify_url"))
	settings.GotifyToken = strings.TrimSpace(r.FormValue("gotify_token"))
	settings.WebhookURL = strings.TrimSpace(r.FormValue("webhook_url"))
	settings.SetupComplete = true
	settings.KeepDaily, settings.KeepWeekly, settings.KeepMonthly = 7, 4, 6
	if err := s.Store.SaveSettings(settings); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.issueSession(w)
	http.Redirect(w, r, "/?notice=Keepwell+is+ready.+Add+a+job+and+write+the+recovery+card.", http.StatusSeeOther)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.Store.GetSettings()
	if !settings.SetupComplete {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodGet {
		s.render(w, "login.html", pageData{Title: "Sign in"})
		return
	}
	_ = r.ParseForm()
	if bcrypt.CompareHashAndPassword([]byte(settings.AdminHash), []byte(r.FormValue("admin_password"))) != nil {
		s.render(w, "login.html", pageData{Title: "Sign in", Error: "Wrong password."})
		return
	}
	s.issueSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "keepwell_session", Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleJobForm(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	job := store.Job{Recipe: "generic", BackupAt: "02:00", DrillWeekday: "Sunday", DrillAt: "04:00", Enabled: true, ImmichPGUser: "postgres", ImmichPGDatabase: "immich"}
	if id := r.URL.Query().Get("id"); id != "" {
		existing, err := s.Store.GetJob(id)
		if err != nil {
			http.Redirect(w, r, "/?error=Job+not+found", http.StatusSeeOther)
			return
		}
		job = existing
	}
	s.render(w, "job.html", pageData{Title: "Job", Job: job})
}

func (s *Server) handleJobSave(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.FormValue("id"))
	if id == "" {
		id = newID()
	}
	job := store.Job{
		ID:                id,
		Name:              strings.TrimSpace(r.FormValue("name")),
		Recipe:            r.FormValue("recipe"),
		Paths:             splitPaths(r.FormValue("paths")),
		ImmichUpload:      strings.TrimSpace(r.FormValue("immich_upload")),
		ImmichCompose:     strings.TrimSpace(r.FormValue("immich_compose")),
		ImmichEnv:         strings.TrimSpace(r.FormValue("immich_env")),
		ImmichPGContainer: strings.TrimSpace(r.FormValue("immich_pg_container")),
		ImmichPGUser:      strings.TrimSpace(r.FormValue("immich_pg_user")),
		ImmichPGDatabase:  strings.TrimSpace(r.FormValue("immich_pg_database")),
		BackupAt:          strings.TrimSpace(r.FormValue("backup_at")),
		DrillWeekday:      strings.TrimSpace(r.FormValue("drill_weekday")),
		DrillAt:           strings.TrimSpace(r.FormValue("drill_at")),
		Enabled:           r.FormValue("enabled") == "on",
	}
	if job.Name == "" || (job.Recipe != "generic" && job.Recipe != "immich") {
		http.Redirect(w, r, "/jobs/new?error=Name+and+recipe+are+required", http.StatusSeeOther)
		return
	}
	if job.BackupAt == "" {
		job.BackupAt = "02:00"
	}
	if job.DrillAt == "" {
		job.DrillAt = "04:00"
	}
	if job.DrillWeekday == "" {
		job.DrillWeekday = "Sunday"
	}
	if err := s.Store.SaveJob(job); err != nil {
		http.Redirect(w, r, "/?error="+err.Error(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?notice=Job+saved", http.StatusSeeOther)
}

func (s *Server) handleJobDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	_ = r.ParseForm()
	_ = s.Store.DeleteJob(r.FormValue("id"))
	http.Redirect(w, r, "/?notice=Job+removed", http.StatusSeeOther)
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	s.runAction(w, r, func(ctx context.Context, id string) error {
		return s.Engine.BackupJob(ctx, id)
	}, "Backup finished")
}

func (s *Server) handleDrill(w http.ResponseWriter, r *http.Request) {
	s.runAction(w, r, func(ctx context.Context, id string) error {
		return s.Engine.DrillJob(ctx, id)
	}, "Restore drill finished")
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	_ = r.ParseForm()
	id := r.FormValue("id")
	target := strings.TrimSpace(r.FormValue("target"))
	if target == "" {
		http.Redirect(w, r, "/?error=Choose+a+restore+folder", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Hour)
	defer cancel()
	if err := s.Engine.RestoreJob(ctx, id, r.FormValue("snapshot"), target); err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?notice=Restore+finished", http.StatusSeeOther)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	runs, err := s.Store.ListRuns(100)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.render(w, "history.html", pageData{Title: "History", Runs: runs})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	settings, err := s.Store.GetSettings()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if r.Method == http.MethodGet {
		s.render(w, "settings.html", pageData{Title: "Settings", Settings: settings, Notice: r.URL.Query().Get("notice")})
		return
	}
	_ = r.ParseForm()
	settings.LocalRepo = strings.TrimSpace(r.FormValue("local_repo"))
	settings.S3Endpoint = strings.TrimSpace(r.FormValue("s3_endpoint"))
	settings.S3Bucket = strings.TrimSpace(r.FormValue("s3_bucket"))
	settings.S3AccessKey = strings.TrimSpace(r.FormValue("s3_access_key"))
	if secret := strings.TrimSpace(r.FormValue("s3_secret_key")); secret != "" {
		settings.S3SecretKey = secret
	}
	settings.S3Region = strings.TrimSpace(r.FormValue("s3_region"))
	settings.NtfyURL = strings.TrimSpace(r.FormValue("ntfy_url"))
	settings.GotifyURL = strings.TrimSpace(r.FormValue("gotify_url"))
	if token := strings.TrimSpace(r.FormValue("gotify_token")); token != "" {
		settings.GotifyToken = token
	}
	settings.WebhookURL = strings.TrimSpace(r.FormValue("webhook_url"))
	if keep := strings.TrimSpace(r.FormValue("keep_daily")); keep != "" {
		settings.KeepDaily = atoiForm(keep, settings.KeepDaily)
	}
	if keep := strings.TrimSpace(r.FormValue("keep_weekly")); keep != "" {
		settings.KeepWeekly = atoiForm(keep, settings.KeepWeekly)
	}
	if keep := strings.TrimSpace(r.FormValue("keep_monthly")); keep != "" {
		settings.KeepMonthly = atoiForm(keep, settings.KeepMonthly)
	}
	if pass := r.FormValue("restic_password"); pass != "" {
		if err := s.Engine.Rekey(r.Context(), settings.ResticPassword, pass); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		settings.ResticPassword = pass
	}
	if err := s.Store.SaveSettings(settings); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/settings?notice=Saved", http.StatusSeeOther)
}

func (s *Server) runAction(w http.ResponseWriter, r *http.Request, fn func(context.Context, string) error, okMsg string) {
	if !s.requireAuth(w, r) {
		return
	}
	_ = r.ParseForm()
	id := r.FormValue("id")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	if err := fn(ctx, id); err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?notice="+url.QueryEscape(okMsg), http.StatusSeeOther)
}

func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	settings, err := s.Store.GetSettings()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return false
	}
	if !settings.SetupComplete {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return false
	}
	if !s.authed(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return false
	}
	return true
}

func (s *Server) authed(r *http.Request) bool {
	c, err := r.Cookie("keepwell_session")
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sess[c.Value]
	if !ok || time.Now().After(exp) {
		delete(s.sess, c.Value)
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(c.Value)) == 1
}

func (s *Server) issueSession(w http.ResponseWriter) {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	token := hex.EncodeToString(buf)
	s.mu.Lock()
	s.sess[token] = time.Now().Add(14 * 24 * time.Hour)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "keepwell_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 14 * 24 * 3600})
}

func (s *Server) render(w http.ResponseWriter, name string, data pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
	}
}

func splitPaths(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func newID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func atoiForm(raw string, fallback int) int {
	var n int
	if _, err := fmt.Sscanf(raw, "%d", &n); err != nil || n <= 0 {
		return fallback
	}
	return n
}

func ListenAndServe(addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("Keepwell listening on %s\n", addr)
	return srv.ListenAndServe()
}
