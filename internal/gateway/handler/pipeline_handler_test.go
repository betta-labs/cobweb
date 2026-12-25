package handler

import (
	"net/http/httptest"
	"testing"
)

func TestExtractRouteMetadata(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("X-Cobweb-Tier", "gold")
	req.Header.Set("X-Cobweb-Canary", "true")
	req.Header.Set("X-Other", "ignored")

	meta := extractRouteMetadata(req)
	if meta["tier"] != "gold" {
		t.Errorf("expected tier=gold, got %q", meta["tier"])
	}
	if meta["canary"] != "true" {
		t.Errorf("expected canary=true, got %q", meta["canary"])
	}
	if _, ok := meta["other"]; ok {
		t.Error("unrelated header must not become routing metadata")
	}
}

// TestExtractRouteMetadata_LegacyHeaders keeps the BettaGate -> Cobweb
// transition honest: pre-rename X-BettaGate-* headers must still be accepted.
func TestExtractRouteMetadata_LegacyHeaders(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("X-BettaGate-Tier", "gold")
	req.Header.Set("X-BettaGate-Canary", "true")
	req.Header.Set("X-Other", "ignored")

	meta := extractRouteMetadata(req)
	if meta["tier"] != "gold" {
		t.Errorf("expected legacy tier=gold, got %q", meta["tier"])
	}
	if meta["canary"] != "true" {
		t.Errorf("expected legacy canary=true, got %q", meta["canary"])
	}
	if _, ok := meta["other"]; ok {
		t.Error("unrelated header must not become routing metadata")
	}
}

// TestExtractRouteMetadata_ModernWins documents precedence when a client sends
// both spellings of the same control header.
func TestExtractRouteMetadata_ModernWins(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("X-Cobweb-Tier", "platinum")
	req.Header.Set("X-BettaGate-Tier", "gold")

	meta := extractRouteMetadata(req)
	if meta["tier"] != "platinum" {
		t.Errorf("expected X-Cobweb-Tier to win, got %q", meta["tier"])
	}
}

// TestExtractRouteMetadata_PIIActionNotRouted pins the pre-rename behaviour:
// the PII directive header is governance input, never a routing attribute.
func TestExtractRouteMetadata_PIIActionNotRouted(t *testing.T) {
	for _, headerName := range []string{"X-Cobweb-Pii-Action", "X-Betta-PII-Action"} {
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		req.Header.Set(headerName, "mask")

		meta := extractRouteMetadata(req)
		if _, ok := meta["pii-action"]; ok {
			t.Errorf("%s must not become routing metadata", headerName)
		}
	}
}
