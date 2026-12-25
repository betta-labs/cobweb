package usage

import "time"

type UsageEvent struct {
	ID                  string         `json:"id"`
	RequestID           string         `json:"request_id"`
	OrgID               string         `json:"organization_id"`
	APIKeyID            *string        `json:"api_key_id,omitempty"`
	AppID               *string        `json:"application_id,omitempty"`
	ProjectID           *string        `json:"project_id,omitempty"`
	UserID              *string        `json:"user_id,omitempty"`
	ProviderID          *string        `json:"provider_id,omitempty"`
	ModelID             *string        `json:"model_id,omitempty"`
	InputTokens         int            `json:"input_tokens"`
	OutputTokens        int            `json:"output_tokens"`
	TotalTokens         int            `json:"total_tokens"`
	CachedInputTokens   int            `json:"cached_input_tokens,omitempty"`
	CacheCreationTokens int            `json:"cache_creation_tokens,omitempty"`
	UsageAvailable      bool           `json:"usage_available"`
	CacheHit            bool           `json:"cache_hit"`
	EstimatedCost       *float64       `json:"estimated_cost,omitempty"`
	Currency            string         `json:"currency"`
	LatencyMs           *int64         `json:"latency_ms,omitempty"`
	Status              string         `json:"status"`
	ErrorCode           *string        `json:"error_code,omitempty"`
	Metadata            map[string]any `json:"metadata"`
	CreatedAt           time.Time      `json:"created_at"`
}

type UsageSummary struct {
	OrgID                 string    `json:"organization_id"`
	AppID                 *string   `json:"application_id,omitempty"`
	AppName               string    `json:"app_name,omitempty"`
	ProjectName           string    `json:"project_name,omitempty"`
	PeriodStart           time.Time `json:"period_start"`
	PeriodEnd             time.Time `json:"period_end"`
	TotalRequests         int64     `json:"total_requests"`
	TotalPromptTokens     int64     `json:"total_prompt_tokens"`
	TotalCompletionTokens int64     `json:"total_completion_tokens"`
	TotalTokens           int64     `json:"total_tokens"`
	TotalCost             float64   `json:"total_cost"`
}

// UserUsageSummary represents aggregated usage and costs per employee / user.
type UserUsageSummary struct {
	UserID                string  `json:"user_id"`
	UserEmail             string  `json:"user_email,omitempty"`
	TotalRequests         int64   `json:"total_requests"`
	TotalPromptTokens     int64   `json:"total_prompt_tokens"`
	TotalCompletionTokens int64   `json:"total_completion_tokens"`
	TotalTokens           int64   `json:"total_tokens"`
	TotalCost             float64 `json:"total_cost"`
}

// InterceptionSummary represents blocked request counts categorized by reason.
type InterceptionSummary struct {
	TotalBlocked     int64 `json:"total_blocked"`
	PIIBlocked       int64 `json:"pii_blocked"`
	GuardrailBlocked int64 `json:"guardrail_blocked"`
	QuotaBlocked     int64 `json:"quota_blocked"`
	RateLimitBlocked int64 `json:"rate_limit_blocked"`
}

// TimeseriesPoint is a per-day usage/cost/error rollup for dashboard charts.
type TimeseriesPoint struct {
	Day              time.Time `json:"day"`
	Requests         int64     `json:"requests"`
	Errors           int64     `json:"errors"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	Cost             float64   `json:"cost"`
}

func CalculateCost(inputTokens, outputTokens int, inputPrice1M, outputPrice1M float64) float64 {
	return CalculateCostWithRatio(inputTokens, outputTokens, inputPrice1M, outputPrice1M, 1.0)
}

func CalculateCostWithRatio(inputTokens, outputTokens int, inputPrice1M, outputPrice1M float64, ratio float64) float64 {
	inputCost := (float64(inputTokens) / 1_000_000.0) * inputPrice1M
	outputCost := (float64(outputTokens) / 1_000_000.0) * outputPrice1M
	return (inputCost + outputCost) * ratio
}

// CalculateCostWithCache computes USD cost accounting separately for uncached
// input tokens, prompt-cache read tokens (default 0.1x input price when
// cacheReadPrice1M is nil), and prompt-cache creation tokens (default 1.25x
// input price when cacheCreationPrice1M is nil).
func CalculateCostWithCache(
	totalInputTokens, cachedReadTokens, cacheCreationTokens, outputTokens int,
	inputPrice1M, outputPrice1M float64,
	cacheReadPrice1M, cacheCreationPrice1M *float64,
	ratio float64,
) float64 {
	uncachedInput := totalInputTokens - cachedReadTokens - cacheCreationTokens
	if uncachedInput < 0 {
		uncachedInput = 0
	}
	readPrice := inputPrice1M * 0.10
	if cacheReadPrice1M != nil {
		readPrice = *cacheReadPrice1M
	}
	createPrice := inputPrice1M * 1.25
	if cacheCreationPrice1M != nil {
		createPrice = *cacheCreationPrice1M
	}
	inputCost := (float64(uncachedInput) / 1_000_000.0) * inputPrice1M
	cacheReadCost := (float64(cachedReadTokens) / 1_000_000.0) * readPrice
	cacheCreateCost := (float64(cacheCreationTokens) / 1_000_000.0) * createPrice
	outputCost := (float64(outputTokens) / 1_000_000.0) * outputPrice1M
	return (inputCost + cacheReadCost + cacheCreateCost + outputCost) * ratio
}
