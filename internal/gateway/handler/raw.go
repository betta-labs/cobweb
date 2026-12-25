package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/betta-labs/cobweb/internal/gateway/headers"
	"github.com/betta-labs/cobweb/internal/gateway/normalize"
	"github.com/betta-labs/cobweb/internal/gateway/pipeline"
	"github.com/betta-labs/cobweb/internal/provider"
)

// RawHandler proxies native protocol endpoints (Anthropic /v1/messages,
// OpenAI /v1/responses) through the gateway without schema translation.
type RawHandler struct {
	Pipeline *pipeline.DataPipeline
}

func (h *RawHandler) Messages(w http.ResponseWriter, r *http.Request) {
	h.proxy(w, r, "anthropic_messages", "/v1/messages")
}

func (h *RawHandler) CountTokens(w http.ResponseWriter, r *http.Request) {
	h.proxy(w, r, "anthropic_count_tokens", "/v1/messages/count_tokens")
}

func (h *RawHandler) Responses(w http.ResponseWriter, r *http.Request) {
	h.proxy(w, r, "openai_responses", "/v1/responses")
}

func (h *RawHandler) proxy(w http.ResponseWriter, r *http.Request, kind, upstreamPath string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		normalize.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "failed to read request body", "read_failed")
		return
	}
	var meta struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &meta); err != nil || meta.Model == "" {
		normalize.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "model is required", "missing_model")
		return
	}

	pCtx := mediaPipelineContext(r)
	forceTranslate := strings.EqualFold(strings.TrimSpace(headers.Get(r, headers.SuffixProtocolMode)), "translate")
	switch kind {
	case "anthropic_messages":
		if forceTranslate || !h.Pipeline.SupportsRawTarget(r.Context(), pCtx, meta.Model, kind) {
			h.executeAnthropicTranslated(w, r, body)
			return
		}
	case "openai_responses":
		if forceTranslate || !h.Pipeline.SupportsRawTarget(r.Context(), pCtx, meta.Model, kind) {
			h.executeResponsesTranslated(w, r, body)
			return
		}
	}

	var call pipeline.RawPayloadCall
	switch kind {
	case "anthropic_messages", "anthropic_count_tokens":
		call = func(prov provider.Provider, upstreamModel string, sanitizedBody []byte) (*provider.RawResponse, error) {
			mp, ok := prov.(provider.RawMessagesProvider)
			if !ok {
				return nil, normalize.NewGatewayError(http.StatusBadRequest, "invalid_request_error", "unsupported_model",
					"resolved provider does not support the Anthropic Messages API", nil)
			}
			return mp.RawMessages(r.Context(), &provider.RawRequest{Model: meta.Model, UpstreamModel: upstreamModel, Body: sanitizedBody}, upstreamPath)
		}
	default:
		call = func(prov provider.Provider, upstreamModel string, sanitizedBody []byte) (*provider.RawResponse, error) {
			rp, ok := prov.(provider.RawResponsesProvider)
			if !ok {
				return nil, normalize.NewGatewayError(http.StatusBadRequest, "invalid_request_error", "unsupported_model",
					"resolved provider does not support the OpenAI Responses API", nil)
			}
			return rp.RawResponses(r.Context(), &provider.RawRequest{Model: meta.Model, UpstreamModel: upstreamModel, Body: sanitizedBody})
		}
	}

	resp, err := h.Pipeline.ExecuteRawWithPayload(r.Context(), pCtx, meta.Model, kind, body, call)
	if err != nil {
		normalize.WriteGatewayError(w, r, err)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.ContentType)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
