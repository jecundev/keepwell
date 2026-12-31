package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Config struct {
	NtfyURL     string
	GotifyURL   string
	GotifyToken string
	WebhookURL  string
}

type Event struct {
	Title   string `json:"title"`
	Message string `json:"message"`
	Level   string `json:"level"`
	Job     string `json:"job,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

type Sender struct {
	HTTP *http.Client
}

func New() *Sender {
	return &Sender{HTTP: &http.Client{Timeout: 15 * time.Second}}
}

func (s *Sender) Send(ctx context.Context, cfg Config, event Event) error {
	var errs []string
	if strings.TrimSpace(cfg.NtfyURL) != "" {
		if err := s.sendNtfy(ctx, cfg.NtfyURL, event); err != nil {
			errs = append(errs, "ntfy: "+err.Error())
		}
	}
	if strings.TrimSpace(cfg.GotifyURL) != "" {
		if err := s.sendGotify(ctx, cfg, event); err != nil {
			errs = append(errs, "gotify: "+err.Error())
		}
	}
	if strings.TrimSpace(cfg.WebhookURL) != "" {
		if err := s.sendWebhook(ctx, cfg.WebhookURL, event); err != nil {
			errs = append(errs, "webhook: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (s *Sender) sendNtfy(ctx context.Context, url string, event Event) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(event.Message))
	if err != nil {
		return err
	}
	req.Header.Set("Title", event.Title)
	if event.Level == "error" {
		req.Header.Set("Priority", "high")
		req.Header.Set("Tags", "warning")
	} else {
		req.Header.Set("Tags", "white_check_mark")
	}
	return s.do(req)
}

func (s *Sender) sendGotify(ctx context.Context, cfg Config, event Event) error {
	base := strings.TrimRight(cfg.GotifyURL, "/")
	endpoint := base + "/message"
	if cfg.GotifyToken != "" {
		endpoint += "?token=" + cfg.GotifyToken
	}
	priority := 4
	if event.Level == "error" {
		priority = 8
	}
	body, _ := json.Marshal(map[string]any{
		"title":    event.Title,
		"message":  event.Message,
		"priority": priority,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return s.do(req)
}

func (s *Sender) sendWebhook(ctx context.Context, url string, event Event) error {
	body, _ := json.Marshal(event)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return s.do(req)
}

func (s *Sender) do(req *http.Request) error {
	client := s.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
