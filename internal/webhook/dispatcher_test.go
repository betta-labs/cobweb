package webhook

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	domainWebhook "github.com/betta-labs/cobweb/internal/domain/webhook"
)

func TestAsyncDispatcher_DeliversWebhookWithSignature(t *testing.T) {
	var mu sync.Mutex
	received := false
	sigHeader := ""
	legacySigHeader := ""

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		received = true
		sigHeader = r.Header.Get("X-Cobweb-Signature")
		legacySigHeader = r.Header.Get("X-BettaGate-Signature")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer server.Close()

	dispatcher := NewAsyncDispatcher()
	dispatcher.RegisterEndpoint(&domainWebhook.WebhookEndpoint{
		ID:     "ep-1",
		Name:   "Test Endpoint",
		URL:    server.URL,
		Secret: "test-secret-123",
		Events: []string{"circuit_breaker.tripped"},
		Status: "active",
	})

	dispatcher.Dispatch(&domainWebhook.WebhookEvent{
		EventType: "circuit_breaker.tripped",
		Data: map[string]any{
			"provider_id": "openai-primary",
		},
	})

	// Wait up to 1s for async worker delivery
	time.Sleep(200 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if !received {
		t.Errorf("expected webhook delivery to be received by test server")
	}
	if sigHeader == "" {
		t.Errorf("expected X-Cobweb-Signature header to be present")
	}
	// The legacy spelling is emitted alongside the canonical header so
	// receivers that still verify X-BettaGate-Signature keep working during the
	// BettaGate -> Cobweb rename transition.
	if legacySigHeader == "" {
		t.Errorf("expected legacy X-BettaGate-Signature header to be present during transition")
	}
	if sigHeader != legacySigHeader {
		t.Errorf("canonical and legacy signature headers differ: %q vs %q", sigHeader, legacySigHeader)
	}
}

func TestAsyncDispatcher_UnregisterAndDebounce(t *testing.T) {
	var mu sync.Mutex
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	d := NewAsyncDispatcher()
	d.RegisterEndpoint(&domainWebhook.WebhookEndpoint{
		ID: "ep-a", Name: "A", URL: server.URL, Events: []string{"*"}, Status: "active",
	})
	// Duplicate registration with same ID replaces instead of duplicating
	d.RegisterEndpoint(&domainWebhook.WebhookEndpoint{
		ID: "ep-a", Name: "A", URL: server.URL, Events: []string{"*"}, Status: "active",
	})
	if got := len(d.Endpoints()); got != 1 {
		t.Fatalf("expected 1 deduplicated endpoint, got %d", got)
	}

	d.DispatchDebounced("key-1", time.Minute, &domainWebhook.WebhookEvent{EventType: "budget.warning"})
	d.DispatchDebounced("key-1", time.Minute, &domainWebhook.WebhookEvent{EventType: "budget.warning"})
	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	gotCount := count
	mu.Unlock()
	if gotCount != 1 {
		t.Fatalf("expected debounced delivery count 1, got %d", gotCount)
	}

	d.UnregisterEndpoint("ep-a")
	if got := len(d.Endpoints()); got != 0 {
		t.Fatalf("expected 0 endpoints after UnregisterEndpoint, got %d", got)
	}
}
