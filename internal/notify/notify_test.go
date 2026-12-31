package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebhookAndNtfy(t *testing.T) {
	var got Event
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	var ntfyTitle string
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ntfyTitle = r.Header.Get("Title")
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfy.Close()

	err := New().Send(context.Background(), Config{WebhookURL: hook.URL, NtfyURL: ntfy.URL}, Event{
		Title: "Keepwell backup failed", Message: "disk full", Level: "error",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Message != "disk full" {
		t.Fatalf("webhook payload: %+v", got)
	}
	if ntfyTitle != "Keepwell backup failed" {
		t.Fatalf("ntfy title %q", ntfyTitle)
	}
}
