// Package headers defines the gateway control-header contract.
//
// The product was renamed from BettaGate to Cobweb. New clients should send
// X-Cobweb-* headers. During the transition the legacy X-BettaGate-* and
// X-Betta-* spellings are still accepted on input (the X-Betta-* form predates
// the rename and omits "Gate", e.g. X-Betta-PII-Action), so existing
// integrations keep working without changes. When both spellings arrive in the
// same request the X-Cobweb-* value wins.
package headers

import (
	"net/http"
	"strings"
)

const (
	// Prefix is the canonical control-header namespace.
	Prefix = "X-Cobweb-"
	// LegacyPrefix is the pre-rename namespace (BettaGate).
	LegacyPrefix = "X-BettaGate-"
	// LegacyShortPrefix is the pre-rename namespace variant that omitted
	// "Gate", e.g. X-Betta-PII-Action.
	LegacyShortPrefix = "X-Betta-"

	prefixLower            = "x-cobweb-"
	legacyPrefixLower      = "x-bettagate-"
	legacyShortPrefixLower = "x-betta-"
	// legacyTagHeader is the pre-rename tag header (X-BettaTag).
	legacyTagHeader = "x-bettatag"
)

// Control-header suffixes (without namespace prefix).
const (
	SuffixUserID          = "user-id"
	SuffixPIIAction       = "pii-action"
	SuffixTier            = "tier"
	SuffixCanary          = "canary"
	SuffixTag             = "tag"
	SuffixPromptID        = "prompt-id"
	SuffixPromptVariables = "prompt-variables"
	SuffixProtocolMode    = "protocol-mode"
	SuffixSignature       = "signature"
)

// PrefixLower returns the lowercased canonical prefix.
func PrefixLower() string { return prefixLower }

// Name builds the canonical header name for suffix, e.g. Name("tier") ->
// "X-Cobweb-Tier".
func Name(suffix string) string {
	return Prefix + canonicalSuffix(suffix)
}

// LegacyName builds the legacy header name for suffix, e.g.
// LegacyName("tier") -> "X-BettaGate-Tier".
func LegacyName(suffix string) string {
	return LegacyPrefix + canonicalSuffix(suffix)
}

func canonicalSuffix(suffix string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(suffix)), "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "-")
}

// CanonicalKey maps an incoming header name (any casing) to its canonical
// lowercased x-cobweb-* form, or "" when the header is not a gateway control
// header. The legacy X-BettaTag header maps to x-cobweb-tag.
func CanonicalKey(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasPrefix(lower, prefixLower):
		return lower
	case strings.HasPrefix(lower, legacyPrefixLower):
		return prefixLower + strings.TrimPrefix(lower, legacyPrefixLower)
	case strings.HasPrefix(lower, legacyShortPrefixLower):
		return prefixLower + strings.TrimPrefix(lower, legacyShortPrefixLower)
	case lower == legacyTagHeader:
		return prefixLower + SuffixTag
	default:
		return ""
	}
}

// isLegacy reports whether name is spelled with a pre-rename prefix.
func isLegacy(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, legacyPrefixLower) ||
		strings.HasPrefix(lower, legacyShortPrefixLower) ||
		lower == legacyTagHeader
}

// Collect returns all gateway control headers from r keyed by their canonical
// lowercased x-cobweb-* names. When a request carries both a modern and a
// legacy spelling of the same header, the modern value wins.
func Collect(r *http.Request) map[string]string {
	if r == nil {
		return nil
	}
	var out map[string]string
	var legacyVals map[string]string
	for name, values := range r.Header {
		if len(values) == 0 {
			continue
		}
		key := CanonicalKey(name)
		if key == "" {
			continue
		}
		if isLegacy(name) {
			if legacyVals == nil {
				legacyVals = make(map[string]string)
			}
			if _, exists := legacyVals[key]; !exists {
				legacyVals[key] = values[0]
			}
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[key] = values[0]
	}
	if len(legacyVals) > 0 {
		if out == nil {
			out = make(map[string]string)
		}
		for key, val := range legacyVals {
			if _, exists := out[key]; !exists {
				out[key] = val
			}
		}
	}
	return out
}

// Get reads a single control header from r, accepting both the modern and
// legacy spellings. Modern wins when both are present.
func Get(r *http.Request, suffix string) string {
	if r == nil {
		return ""
	}
	if v := strings.TrimSpace(r.Header.Get(Name(suffix))); v != "" {
		return v
	}
	// X-BettaTag has no matching legacy X-BettaGate-Tag ancestor.
	if suffix == SuffixTag {
		if v := strings.TrimSpace(r.Header.Get(legacyTagHeader)); v != "" {
			return v
		}
	}
	// Legacy "Gate" spelling, then the short X-Betta-* spelling used by
	// headers such as X-Betta-PII-Action.
	for _, name := range []string{LegacyName(suffix), LegacyShortPrefix + canonicalSuffix(suffix)} {
		if v := strings.TrimSpace(r.Header.Get(name)); v != "" {
			return v
		}
	}
	return ""
}

// Lookup reads a control header from an already-collected header map (as
// carried on a pipeline context), accepting both modern and legacy spellings.
// Keys in the map are lowercased canonical names (see Collect).
func Lookup(hdr map[string]string, suffix string) (string, bool) {
	if len(hdr) == 0 {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(suffix))
	if v, ok := hdr[prefixLower+lower]; ok && v != "" {
		return v, true
	}
	for _, legacy := range []string{legacyPrefixLower + lower, legacyShortPrefixLower + lower} {
		if v, ok := hdr[legacy]; ok && v != "" {
			return v, true
		}
	}
	return "", false
}
