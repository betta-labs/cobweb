package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/betta-labs/cobweb/internal/domain/usage"
	gwMiddleware "github.com/betta-labs/cobweb/internal/gateway/middleware"
	"github.com/betta-labs/cobweb/internal/gateway/normalize"
	"github.com/betta-labs/cobweb/internal/provider"
	"github.com/betta-labs/cobweb/internal/routing"
)

// RawCall invokes a provider's native protocol method for a resolved target.
type RawCall func(prov provider.Provider, upstreamModel string) (*provider.RawResponse, error)

// RawPayloadCall invokes a provider's native protocol method with an inspected/sanitized payload.
type RawPayloadCall func(prov provider.Provider, upstreamModel string, sanitizedBody []byte) (*provider.RawResponse, error)

type rawParsedUsage struct {
	InputTokens         int
	OutputTokens        int
	CachedInputTokens   int
	CacheCreationTokens int
	OK                  bool
}

// SupportsRawTarget reports whether at least one healthy resolved target for
// model natively implements the requested raw protocol (without requiring
// cross-dialect schema translation).
func (p *DataPipeline) SupportsRawTarget(ctx context.Context, pCtx *PipelineContext, model, kind string) bool {
	if p == nil || pCtx == nil || pCtx.OrgID == "" || model == "" {
		return false
	}
	route, err := p.resolveRoute(ctx, pCtx, model)
	if err != nil {
		return false
	}
	for _, target := range p.getOrderedTargets(route) {
		if !p.breakers.Get(target.ProviderID).IsAvailable() {
			continue
		}
		prov, lerr := p.lookupProvider(target.ProviderID, model)
		if lerr != nil {
			continue
		}
		switch kind {
		case "anthropic_messages", "anthropic_count_tokens":
			if _, ok := prov.(provider.RawMessagesProvider); ok {
				return true
			}
		case "openai_responses":
			if _, ok := prov.(provider.RawResponsesProvider); ok {
				return true
			}
		}
	}
	return false
}

// ExecuteRaw routes a native protocol request (Anthropic Messages, OpenAI
// Responses) through the unified pipeline without request body inspection.
func (p *DataPipeline) ExecuteRaw(ctx context.Context, pCtx *PipelineContext, model, kind string, call RawCall) (*provider.RawResponse, error) {
	return p.ExecuteRawWithPayload(ctx, pCtx, model, kind, nil, func(prov provider.Provider, upstreamModel string, _ []byte) (*provider.RawResponse, error) {
		return call(prov, upstreamModel)
	})
}

// ExecuteRawWithPayload routes a native protocol request through the unified
// pipeline: governance checks, Guardrail + PII pre-request enforcement, route
// resolution, same-model failover, circuit breaker, metrics, chunk-boundary-safe
// SSE PII restoration + non-buffering usage extraction, and usage events.
func (p *DataPipeline) ExecuteRawWithPayload(
	ctx context.Context,
	pCtx *PipelineContext,
	model, kind string,
	rawBody []byte,
	call RawPayloadCall,
) (*provider.RawResponse, error) {
	start := time.Now()
	if pCtx == nil || pCtx.OrgID == "" {
		return nil, normalize.ErrInvalidAPIKey
	}
	if model == "" {
		return nil, normalize.ErrMissingModel
	}
	if err := p.checkGovernance(pCtx, model); err != nil {
		p.recordBlocked(pCtx, model, err, time.Since(start).Milliseconds())
		return nil, err
	}

	sanitizedBody, piiSession, anonPrompt, prepErr := p.prepareRawPayload(ctx, pCtx, model, kind, rawBody)
	if prepErr != nil {
		p.recordBlocked(pCtx, model, prepErr, time.Since(start).Milliseconds())
		return nil, prepErr
	}

	route, err := p.resolveRoute(ctx, pCtx, model)
	if err != nil {
		p.emitErrorUsageEvent(pCtx, nil, model, err, time.Since(start).Milliseconds())
		return nil, err
	}

	var lastErr error
	for _, target := range p.getOrderedTargets(route) {
		if !p.breakers.Get(target.ProviderID).IsAvailable() {
			continue
		}
		prov, lerr := p.lookupProvider(target.ProviderID, model)
		if lerr != nil {
			lastErr = lerr
			continue
		}
		resp, perr := call(prov, target.UpstreamModel, sanitizedBody)
		if perr == nil {
			p.breakers.Get(target.ProviderID).RecordSuccess()
			p.metrics.RecordRequest(prov.Name(), model, "200", "none")

			targetCopy := target
			if strings.Contains(strings.ToLower(resp.ContentType), "text/event-stream") {
				resp.Body = newRawSSEPipelineTap(resp.Body, p.piiEngine, piiSession, func(u rawParsedUsage, anonResp string) {
					p.recordRawUsageDetail(ctx, pCtx, prov.Name(), &targetCopy, model, kind, u, anonPrompt, anonResp, start)
				})
			} else if resp.Body != nil {
				rawRespBody, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
				_ = resp.Body.Close()
				if rerr == nil {
					u := parseRawJSONUsageDetail(rawRespBody)
					restoredBody, anonResp := restoreRawResponseJSON(p.piiEngine, piiSession, rawRespBody)
					p.recordRawUsageDetail(ctx, pCtx, prov.Name(), &targetCopy, model, kind, u, anonPrompt, anonResp, start)
					resp.Body = io.NopCloser(bytes.NewReader(restoredBody))
				} else {
					p.recordRawUsageDetail(ctx, pCtx, prov.Name(), &targetCopy, model, kind, rawParsedUsage{}, anonPrompt, "", start)
					resp.Body = io.NopCloser(bytes.NewReader(nil))
				}
			}
			return resp, nil
		}
		status := routing.ExtractStatusCode(perr)
		p.breakers.Get(target.ProviderID).RecordFailure(status)
		p.metrics.RecordRequest(prov.Name(), model, fmt.Sprintf("%d", status), "upstream_error")
		lastErr = perr
		if !routing.IsFailoverable(status) {
			p.emitErrorUsageEvent(pCtx, &target, model, perr, time.Since(start).Milliseconds())
			return nil, perr
		}
	}

	latencyMs := time.Since(start).Milliseconds()
	if lastErr != nil {
		p.emitErrorUsageEvent(pCtx, nil, model, lastErr, latencyMs)
		return nil, lastErr
	}
	p.emitErrorUsageEvent(pCtx, nil, model, normalize.ErrNoHealthyUpstream, latencyMs)
	return nil, normalize.NewGatewayError(http.StatusBadGateway, "api_error", "no_healthy_provider", "no healthy upstream provider targets available for model "+model, nil)
}

func (p *DataPipeline) recordRawUsageDetail(
	ctx context.Context,
	pCtx *PipelineContext,
	provName string,
	target *routing.RouteTarget,
	model, kind string,
	u rawParsedUsage,
	anonPrompt, anonResp string,
	start time.Time,
) {
	latencyMs := time.Since(start).Milliseconds()
	p.metrics.ObserveLatency(provName, model, "200", float64(latencyMs))

	total := u.InputTokens + u.OutputTokens
	var estCost *float64
	if u.OK {
		p.metrics.AddTokens(provName, model, "prompt", uint64(u.InputTokens))
		p.metrics.AddTokens(provName, model, "completion", uint64(u.OutputTokens))
		gwMiddleware.RecordTokens(ctx, total)
		estCost = p.estimateCostWithCache(ctx, pCtx.OrgID, target.ModelID, u.InputTokens, u.CachedInputTokens, u.CacheCreationTokens, u.OutputTokens, 1.0)
	}

	meta := map[string]any{"protocol": kind}
	if anonPrompt != "" {
		meta["anonymized_prompt"] = anonPrompt
	}
	if anonResp != "" {
		meta["anonymized_response"] = anonResp
	}

	p.emitUsageEvent(&usage.UsageEvent{
		RequestID:           pCtx.RequestID,
		OrgID:               pCtx.OrgID,
		APIKeyID:            pCtx.APIKeyID,
		AppID:               pCtx.AppID,
		ProjectID:           pCtx.ProjectID,
		UserID:              pCtx.UserID,
		ProviderID:          &target.ProviderID,
		ModelID:             &target.ModelID,
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		TotalTokens:         total,
		CachedInputTokens:   u.CachedInputTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		UsageAvailable:      u.OK,
		EstimatedCost:       estCost,
		LatencyMs:           &latencyMs,
		Status:              "success",
		Currency:            "USD",
		Metadata:            meta,
		CreatedAt:           time.Now(),
	})
}

type rawUsageDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type rawUsagePayload struct {
	Usage *struct {
		InputTokens         int              `json:"input_tokens"`
		OutputTokens        int              `json:"output_tokens"`
		PromptTokens        int              `json:"prompt_tokens"`
		CompletionTokens    int              `json:"completion_tokens"`
		CacheReadTokens     int              `json:"cache_read_input_tokens"`
		CacheCreationTokens int              `json:"cache_creation_input_tokens"`
		InputDetails        *rawUsageDetails `json:"input_tokens_details,omitempty"`
		PromptDetails       *rawUsageDetails `json:"prompt_tokens_details,omitempty"`
	} `json:"usage,omitempty"`
	Message *struct {
		Usage *struct {
			InputTokens         int `json:"input_tokens"`
			OutputTokens        int `json:"output_tokens"`
			CacheReadTokens     int `json:"cache_read_input_tokens"`
			CacheCreationTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage,omitempty"`
	} `json:"message,omitempty"`
	Response *struct {
		Usage *struct {
			InputTokens  int              `json:"input_tokens"`
			OutputTokens int              `json:"output_tokens"`
			InputDetails *rawUsageDetails `json:"input_tokens_details,omitempty"`
		} `json:"usage,omitempty"`
	} `json:"response,omitempty"`
}

func parseRawJSONUsage(data []byte) (inputTokens, outputTokens int, ok bool) {
	u := parseRawJSONUsageDetail(data)
	return u.InputTokens, u.OutputTokens, u.OK
}

func parseRawJSONUsageDetail(data []byte) rawParsedUsage {
	var p rawUsagePayload
	if err := json.Unmarshal(data, &p); err != nil {
		return rawParsedUsage{}
	}
	if p.Usage != nil {
		// Anthropic usage has input_tokens (uncached tail) + cache_read/create;
		// OpenAI Responses/Chat usage has input_tokens/prompt_tokens already inclusive of cached_tokens.
		cached := p.Usage.CacheReadTokens
		if p.Usage.InputDetails != nil && p.Usage.InputDetails.CachedTokens > cached {
			cached = p.Usage.InputDetails.CachedTokens
		} else if p.Usage.PromptDetails != nil && p.Usage.PromptDetails.CachedTokens > cached {
			cached = p.Usage.PromptDetails.CachedTokens
		}
		in := p.Usage.InputTokens
		if p.Usage.CacheReadTokens > 0 || p.Usage.CacheCreationTokens > 0 {
			in += p.Usage.CacheReadTokens + p.Usage.CacheCreationTokens
		}
		if in == 0 {
			in = p.Usage.PromptTokens
		}
		out := p.Usage.OutputTokens
		if out == 0 {
			out = p.Usage.CompletionTokens
		}
		if in > 0 || out > 0 {
			return rawParsedUsage{
				InputTokens:         in,
				OutputTokens:        out,
				CachedInputTokens:   cached,
				CacheCreationTokens: p.Usage.CacheCreationTokens,
				OK:                  true,
			}
		}
	}
	if p.Message != nil && p.Message.Usage != nil {
		in := p.Message.Usage.InputTokens + p.Message.Usage.CacheReadTokens + p.Message.Usage.CacheCreationTokens
		out := p.Message.Usage.OutputTokens
		if in > 0 || out > 0 {
			return rawParsedUsage{
				InputTokens:         in,
				OutputTokens:        out,
				CachedInputTokens:   p.Message.Usage.CacheReadTokens,
				CacheCreationTokens: p.Message.Usage.CacheCreationTokens,
				OK:                  true,
			}
		}
	}
	if p.Response != nil && p.Response.Usage != nil {
		in := p.Response.Usage.InputTokens
		out := p.Response.Usage.OutputTokens
		cached := 0
		if p.Response.Usage.InputDetails != nil {
			cached = p.Response.Usage.InputDetails.CachedTokens
		}
		if in > 0 || out > 0 {
			return rawParsedUsage{
				InputTokens:       in,
				OutputTokens:      out,
				CachedInputTokens: cached,
				OK:                true,
			}
		}
	}
	return rawParsedUsage{}
}
