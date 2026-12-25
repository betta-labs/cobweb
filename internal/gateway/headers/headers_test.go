package headers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNameAndLegacyName(t *testing.T) {
	if got := Name("tier"); got != "X-Cobweb-Tier" {
		t.Errorf("Name(tier) = %q, want X-Cobweb-Tier", got)
	}
	if got := Name("pii-action"); got != "X-Cobweb-Pii-Action" {
		t.Errorf("Name(pii-action) = %q", got)
	}
	if got := LegacyName("tier"); got != "X-BettaGate-Tier" {
		t.Errorf("LegacyName(tier) = %q, want X-BettaGate-Tier", got)
	}
}

func TestCanonicalKey(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"X-Cobweb-Tier", "x-cobweb-tier"},
		{"x-cobweb-pii-action", "x-cobweb-pii-action"},
		{"X-BettaGate-Tier", "x-cobweb-tier"},
		{"X-Bettagate-Canary", "x-cobweb-canary"},
		{"X-Betta-PII-Action", "x-cobweb-pii-action"},
		{"X-BettaTag", "x-cobweb-tag"},
		{"X-Request-ID", ""},
		{"Authorization", ""},
		{"Content-Type", ""},
	}
	for _, tt := range tests {
		if got := CanonicalKey(tt.name); got != tt.want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestCollectModernAndLegacy(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("X-Cobweb-Tier", "platinum")
	r.Header.Set("X-BettaGate-Tier", "gold")        // shadowed by modern value
	r.Header.Set("X-BettaGate-Canary", "true")      // legacy-only header still honoured
	r.Header.Set("X-Betta-PII-Action", "anonymize") // legacy short form
	r.Header.Set("X-Request-ID", "req-1")           // unrelated header ignored

	got := Collect(r)
	want := map[string]string{
		"x-cobweb-tier":       "platinum",
		"x-cobweb-canary":     "true",
		"x-cobweb-pii-action": "anonymize",
	}
	if len(got) != len(want) {
		t.Fatalf("Collect() returned %d headers %v, want %d", len(got), got, len(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("Collect()[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestGet(t *testing.T) {
	t.Run("modern spelling", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Cobweb-Protocol-Mode", "translate")
		if got := Get(r, SuffixProtocolMode); got != "translate" {
			t.Errorf("Get() = %q, want translate", got)
		}
	})

	t.Run("legacy Gate spelling", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		r.Header.Set("X-BettaGate-Protocol-Mode", "translate")
		if got := Get(r, SuffixProtocolMode); got != "translate" {
			t.Errorf("Get() = %q, want translate", got)
		}
	})

	t.Run("legacy short spelling", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Betta-PII-Action", "mask")
		if got := Get(r, SuffixPIIAction); got != "mask" {
			t.Errorf("Get() = %q, want mask", got)
		}
	})

	t.Run("modern wins over legacy", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Cobweb-Pii-Action", "redact")
		r.Header.Set("X-Betta-PII-Action", "mask")
		if got := Get(r, SuffixPIIAction); got != "redact" {
			t.Errorf("Get() = %q, want redact", got)
		}
	})

	t.Run("missing returns empty", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		if got := Get(r, SuffixTier); got != "" {
			t.Errorf("Get() = %q, want empty", got)
		}
	})
}

func TestLookup(t *testing.T) {
	// Pipeline contexts built before the rename still carry legacy keys.
	legacy := map[string]string{"x-betta-pii-action": "mask"}
	if got, ok := Lookup(legacy, SuffixPIIAction); !ok || got != "mask" {
		t.Errorf("Lookup(legacy) = (%q,%v), want (mask,true)", got, ok)
	}

	modern := map[string]string{"x-cobweb-pii-action": "block", "x-betta-pii-action": "mask"}
	if got, ok := Lookup(modern, SuffixPIIAction); !ok || got != "block" {
		t.Errorf("Lookup(modern wins) = (%q,%v), want (block,true)", got, ok)
	}

	if _, ok := Lookup(map[string]string{"x-cobweb-tier": "gold"}, SuffixPIIAction); ok {
		t.Error("Lookup() reported a hit for an absent header")
	}
}
