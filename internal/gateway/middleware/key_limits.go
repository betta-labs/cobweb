package middleware

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/betta-labs/cobweb/internal/gateway/normalize"
	"github.com/betta-labs/cobweb/internal/redisclient"
	"github.com/redis/go-redis/v9"
)

// ────────────────────────────────────────────────────────────────
// Per-key token usage carrier (for TPM accounting)
// ────────────────────────────────────────────────────────────────

// TokenUsage is a mutable per-request token counter. The KeyLimits middleware
// attaches it to the request context before the pipeline runs; the pipeline
// records actual upstream token counts into it as usage becomes known
// (non-stream: after execution; stream: after final usage chunk). The
// middleware reads the accumulated total after the handler returns and adds
// it to the key's TPM sliding window.
//
// This follows "Usage Before Governance": TPM windows are fed by *actual*
// upstream usage when available. When usage is unavailable the window simply
// records 0 for that request — we never invent token counts.
type TokenUsage struct {
	mu    sync.Mutex
	Total int
}

// Add accumulates actual tokens used by the request.
func (t *TokenUsage) Add(n int) {
	if t == nil || n <= 0 {
		return
	}
	t.mu.Lock()
	t.Total += n
	t.mu.Unlock()
}

// Get returns the accumulated token count.
func (t *TokenUsage) Get() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Total
}

// ContextKeyTokenUsage is the context key for the per-request TokenUsage.
const ContextKeyTokenUsage contextKey = "token_usage"

// TokenUsageFromContext returns the mutable per-request token counter, or nil.
func TokenUsageFromContext(ctx context.Context) *TokenUsage {
	v, _ := ctx.Value(ContextKeyTokenUsage).(*TokenUsage)
	return v
}

// RecordTokens records actual token usage onto the request-scoped counter
// (called by the data pipeline after usage is known).
func RecordTokens(ctx context.Context, tokens int) {
	if usage := TokenUsageFromContext(ctx); usage != nil {
		usage.Add(tokens)
	}
}

// ────────────────────────────────────────────────────────────────
// Sliding window bookkeeping (tokens, per key — local fallback)
// ────────────────────────────────────────────────────────────────

type tokenSample struct {
	at     time.Time
	tokens int
}

type tokenWindow struct {
	mu      sync.Mutex
	samples []tokenSample
}

func (w *tokenWindow) sumAndPrune(now time.Time) int {
	windowStart := now.Add(-1 * time.Minute)
	valid := w.samples[:0]
	total := 0
	for _, s := range w.samples {
		if s.at.After(windowStart) {
			valid = append(valid, s)
			total += s.tokens
		}
	}
	w.samples = valid
	return total
}

func (w *tokenWindow) record(now time.Time, tokens int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sumAndPrune(now)
	w.samples = append(w.samples, tokenSample{at: now, tokens: tokens})
}

func (w *tokenWindow) total(now time.Time) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sumAndPrune(now)
}

// ────────────────────────────────────────────────────────────────
// Atomic Redis Lua scripts for sliding-window & leased KeyLimits
// ────────────────────────────────────────────────────────────────

var (
	keySlidingRPMScript = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", tonumber(ARGV[1]) - tonumber(ARGV[2]))
local cur = redis.call("ZCARD", KEYS[1])
if cur >= tonumber(ARGV[3]) then
	return 0
end
redis.call("ZADD", KEYS[1], tonumber(ARGV[1]), ARGV[4])
redis.call("EXPIRE", KEYS[1], 120)
return 1
`)

	keySlidingTPMSumScript = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", tonumber(ARGV[1]) - tonumber(ARGV[2]))
local entries = redis.call("ZRANGE", KEYS[1], 0, -1)
local sum = 0
for _, e in ipairs(entries) do
	local tok = tonumber(string.match(e, ":([0-9]+)$") or "0")
	if tok then sum = sum + tok end
end
return sum
`)

	keySlidingTPMRecordScript = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", tonumber(ARGV[1]) - tonumber(ARGV[2]))
redis.call("ZADD", KEYS[1], tonumber(ARGV[1]), ARGV[3])
redis.call("EXPIRE", KEYS[1], 120)
return 1
`)

	concAcquireScript = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", tonumber(ARGV[1]))
local cur = redis.call("ZCARD", KEYS[1])
if cur >= tonumber(ARGV[2]) then
	return 0
end
redis.call("ZADD", KEYS[1], tonumber(ARGV[3]), ARGV[4])
redis.call("EXPIRE", KEYS[1], tonumber(ARGV[5]))
return 1
`)

	concReleaseScript = redis.NewScript(`
return redis.call("ZREM", KEYS[1], ARGV[1])
`)
)

const (
	keyLimitRedisTimeout = 150 * time.Millisecond
	concLeaseSeconds     = 300 // matches gateway WriteTimeout so crashed pods self-heal
)

// KeyLimits enforces the per-API-key governance limits declared on the key
// entity itself (TokenHub-style project key governance, LiteLLM-style TPM):
//
//   - RPMLimit       — requests per minute (per key ID)
//   - TPMLimit       — tokens per minute fed by ACTUAL upstream usage
//   - MaxConcurrency — in-flight request cap with TTL-leased distributed slots
//
// When a pooled *redisclient.Client is provided, all three dimensions are
// enforced atomically across gateway replicas via Lua scripts, degrading
// gracefully to local in-memory windows if Redis is unreachable.
type KeyLimits struct {
	redisClient *redisclient.Client
	seq         atomic.Uint64

	mu       sync.Mutex
	tpm      map[string]*tokenWindow
	rpm      map[string]*rateWindow
	inFlight map[string]*int64
}

func NewKeyLimits() *KeyLimits {
	return &KeyLimits{
		tpm:      make(map[string]*tokenWindow),
		rpm:      make(map[string]*rateWindow),
		inFlight: make(map[string]*int64),
	}
}

// NewKeyLimitsWithRedis constructs a distributed KeyLimits backed by Redis
// with automatic graceful in-memory fallback.
func NewKeyLimitsWithRedis(client *redisclient.Client) *KeyLimits {
	kl := NewKeyLimits()
	kl.redisClient = client
	return kl
}

func (l *KeyLimits) tokenWindow(key string) *tokenWindow {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.tpm[key]
	if !ok {
		w = &tokenWindow{}
		l.tpm[key] = w
	}
	return w
}

func (l *KeyLimits) requestWindow(key string) *rateWindow {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.rpm[key]
	if !ok {
		w = &rateWindow{}
		l.rpm[key] = w
	}
	return w
}

func (l *KeyLimits) counter(key string) *int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.inFlight[key]
	if !ok {
		v := int64(0)
		c = &v
		l.inFlight[key] = c
	}
	return c
}

func (l *KeyLimits) checkRPM(keyID string, limit int, now time.Time) bool {
	if rdb := l.redisClient.Raw(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), keyLimitRedisTimeout)
		defer cancel()
		nowMs := now.UnixMilli()
		seq := l.seq.Add(1)
		zsetKey := fmt.Sprintf("cobweb:keylimit:rpm:sw:%s", keyID)
		member := fmt.Sprintf("%d:%d:%d", nowMs, seq, time.Now().UnixNano())
		ok, err := keySlidingRPMScript.Run(ctx, rdb, []string{zsetKey}, nowMs, 60000, limit, member).Int()
		if err == nil {
			return ok == 1
		}
	}
	allowed, _, _ := l.requestWindow(keyID).allow(limit, now)
	return allowed
}

func (l *KeyLimits) currentTPM(keyID string, now time.Time) int {
	if rdb := l.redisClient.Raw(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), keyLimitRedisTimeout)
		defer cancel()
		nowMs := now.UnixMilli()
		zsetKey := fmt.Sprintf("cobweb:keylimit:tpm:sw:%s", keyID)
		total, err := keySlidingTPMSumScript.Run(ctx, rdb, []string{zsetKey}, nowMs, 60000).Int()
		if err == nil {
			return total
		}
	}
	return l.tokenWindow(keyID).total(now)
}

func (l *KeyLimits) recordTPM(keyID string, tokens int, now time.Time) {
	if tokens <= 0 {
		return
	}
	if rdb := l.redisClient.Raw(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), keyLimitRedisTimeout)
		defer cancel()
		nowMs := now.UnixMilli()
		seq := l.seq.Add(1)
		zsetKey := fmt.Sprintf("cobweb:keylimit:tpm:sw:%s", keyID)
		member := fmt.Sprintf("%d:%d:%d", nowMs, seq, tokens)
		if _, err := keySlidingTPMRecordScript.Run(ctx, rdb, []string{zsetKey}, nowMs, 60000, member).Result(); err == nil {
			return
		}
	}
	l.tokenWindow(keyID).record(now, tokens)
}

func (l *KeyLimits) acquireConcurrency(keyID string, maxConc int) (acquired bool, usedRedis bool, leaseID string) {
	if rdb := l.redisClient.Raw(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), keyLimitRedisTimeout)
		defer cancel()
		nowSec := time.Now().Unix()
		expireAt := nowSec + concLeaseSeconds
		leaseID = fmt.Sprintf("%d:%d", time.Now().UnixNano(), l.seq.Add(1))
		concKey := fmt.Sprintf("cobweb:keylimit:conc:z:%s", keyID)
		ok, err := concAcquireScript.Run(ctx, rdb, []string{concKey}, nowSec, maxConc, expireAt, leaseID, concLeaseSeconds+60).Int()
		if err == nil {
			return ok == 1, true, leaseID
		}
	}

	counter := l.counter(keyID)
	for {
		cur := atomic.LoadInt64(counter)
		if cur >= int64(maxConc) {
			return false, false, ""
		}
		if atomic.CompareAndSwapInt64(counter, cur, cur+1) {
			return true, false, ""
		}
	}
}

func (l *KeyLimits) releaseConcurrency(keyID string, usedRedis bool, leaseID string) {
	if usedRedis {
		if rdb := l.redisClient.Raw(); rdb != nil {
			ctx, cancel := context.WithTimeout(context.Background(), keyLimitRedisTimeout)
			defer cancel()
			concKey := fmt.Sprintf("cobweb:keylimit:conc:z:%s", keyID)
			_, _ = concReleaseScript.Run(ctx, rdb, []string{concKey}, leaseID).Result()
			return
		}
	}
	atomic.AddInt64(l.counter(keyID), -1)
}

// KeyLimitsMiddleware enforces per-key RPM / TPM / concurrency limits.
//
// Middleware order: auth → global rate limit → ** key limits ** → quota → guardrail.
func KeyLimitsMiddleware(limits *KeyLimits) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limits == nil {
				next.ServeHTTP(w, r)
				return
			}

			apiKey := APIKeyFromContext(r.Context())
			if apiKey == nil || apiKey.ID == "" {
				// Unauthenticated (dev) traffic: no per-key limits apply.
				next.ServeHTTP(w, r)
				return
			}

			now := time.Now()
			keyID := apiKey.ID

			// ── 1. Per-key RPM ──
			if apiKey.RPMLimit != nil && *apiKey.RPMLimit > 0 {
				if !limits.checkRPM(keyID, *apiKey.RPMLimit, now) {
					notifyBlockObserver(r, "rate_limit_exceeded")
					w.Header().Set("X-RateLimit-Limit-Requests", itoa(*apiKey.RPMLimit))
					w.Header().Set("X-RateLimit-Reset-Requests", "60s")
					normalize.WriteGatewayError(w, r, normalize.ErrRateLimitExceeded)
					return
				}
			}

			// ── 2. Per-key TPM (pre-check against actual-usage window) ──
			var tpmLimit int
			if apiKey.TPMLimit != nil && *apiKey.TPMLimit > 0 {
				tpmLimit = *apiKey.TPMLimit
				if used := limits.currentTPM(keyID, now); used >= tpmLimit {
					notifyBlockObserver(r, "rate_limit_exceeded")
					w.Header().Set("X-RateLimit-Limit-Tokens", itoa(tpmLimit))
					w.Header().Set("X-RateLimit-Reset-Tokens", "60s")
					normalize.WriteGatewayError(w, r, normalize.NewGatewayError(
						http.StatusTooManyRequests, "rate_limit_error", "token_limit_exceeded",
						"Token-per-minute limit exceeded for this API key. Please retry after the window resets.", nil))
					return
				}
			}

			// ── 3. Per-key concurrency ──
			if apiKey.MaxConcurrency != nil && *apiKey.MaxConcurrency > 0 {
				ok, usedRedis, leaseID := limits.acquireConcurrency(keyID, *apiKey.MaxConcurrency)
				if !ok {
					notifyBlockObserver(r, "concurrency_exceeded")
					normalize.WriteGatewayError(w, r, normalize.NewGatewayError(
						http.StatusTooManyRequests, "rate_limit_error", "concurrency_limit",
						"Concurrency limit exceeded for this API key. Retry when in-flight requests complete.", nil))
					return
				}
				defer limits.releaseConcurrency(keyID, usedRedis, leaseID)
			}

			// ── 4. Attach token-usage carrier for post-call TPM accounting ──
			var usage *TokenUsage
			if tpmLimit > 0 {
				usage = &TokenUsage{}
			}
			ctx := context.WithValue(r.Context(), ContextKeyTokenUsage, usage)
			next.ServeHTTP(w, r.WithContext(ctx))

			// ── 5. Record actual tokens into the TPM window ──
			if tpmLimit > 0 && usage != nil {
				if total := usage.Get(); total > 0 {
					limits.recordTPM(keyID, total, time.Now())
				}
			}
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
