package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	domainGuard "github.com/betta-labs/cobweb/internal/domain/guardrail"
	"github.com/betta-labs/cobweb/internal/gateway/headers"
	"github.com/betta-labs/cobweb/internal/gateway/normalize"
	"github.com/betta-labs/cobweb/pkg/pii"
)

func resolveRawPIIAction(pCtx *PipelineContext) (pii.Action, bool) {
	action := pii.ActionAnonymize
	if pCtx != nil && pCtx.Headers != nil {
		if headerAction, ok := headers.Lookup(pCtx.Headers, headers.SuffixPIIAction); ok && headerAction != "" {
			switch strings.ToLower(strings.TrimSpace(headerAction)) {
			case "mask":
				return pii.ActionMask, false
			case "redact":
				return pii.ActionRedact, false
			case "hash":
				return pii.ActionHash, false
			case "block":
				return pii.ActionBlock, false
			case "audit_only", "audit":
				return pii.ActionAuditOnly, false
			case "anonymize", "anon":
				return pii.ActionAnonymize, false
			case "off", "disable", "disabled":
				return "", true
			}
		}
	}
	return action, false
}

// prepareRawPayload inspects and sanitizes raw JSON payloads for native protocol
// endpoints (Anthropic /v1/messages, OpenAI /v1/responses) using the active
// guardrail and PII engines while preserving unknown upstream fields verbatim.
func (p *DataPipeline) prepareRawPayload(
	ctx context.Context,
	pCtx *PipelineContext,
	model, kind string,
	rawBody []byte,
) (sanitized []byte, session *pii.Session, anonPrompt string, err error) {
	if len(rawBody) == 0 {
		return rawBody, nil, "", nil
	}

	var doc map[string]any
	if uerr := json.Unmarshal(rawBody, &doc); uerr != nil {
		return rawBody, nil, "", nil
	}

	var collectedTexts []string
	var lastPrompt string

	action, piiDisabled := resolveRawPIIAction(pCtx)
	if !piiDisabled {
		session = pii.NewSession()
	}

	inspectText := func(s string) (string, error) {
		if s == "" {
			return s, nil
		}
		collectedTexts = append(collectedTexts, s)
		if piiDisabled || p.piiEngine == nil {
			lastPrompt = s
			return s, nil
		}
		res, perr := p.piiEngine.Process(s, session, action)
		if perr != nil {
			return "", fmt.Errorf("pii inspection failed: %w", perr)
		}
		if res.Blocked {
			return "", normalize.NewGatewayError(http.StatusBadRequest, "invalid_request_error", "pii_violation", res.BlockReason, nil)
		}
		lastPrompt = res.Text
		return res.Text, nil
	}

	switch kind {
	case "anthropic_messages", "anthropic_count_tokens":
		if err := sanitizeAnthropicRawDoc(doc, inspectText); err != nil {
			return nil, nil, "", err
		}
	case "openai_responses":
		if err := sanitizeResponsesRawDoc(doc, inspectText); err != nil {
			return nil, nil, "", err
		}
	}

	if p.guardEngine != nil && len(collectedTexts) > 0 {
		evalRes, gerr := p.guardEngine.Evaluate(ctx, strings.Join(collectedTexts, "\n"))
		if gerr != nil {
			return nil, nil, "", fmt.Errorf("guardrail evaluation failed: %w", gerr)
		}
		if evalRes != nil && evalRes.Action == domainGuard.ActionBlock {
			return nil, nil, "", normalize.NewGatewayError(
				http.StatusBadRequest,
				"invalid_request_error",
				"guardrail_blocked",
				evalRes.ViolationReason,
				nil,
			)
		}
	}

	out, merr := json.Marshal(doc)
	if merr != nil {
		return rawBody, session, lastPrompt, nil
	}
	return out, session, lastPrompt, nil
}

func sanitizeAnthropicRawDoc(doc map[string]any, fn func(string) (string, error)) error {
	if sys, ok := doc["system"]; ok {
		updated, err := walkRawContentField(sys, fn)
		if err != nil {
			return err
		}
		doc["system"] = updated
	}
	if msgs, ok := doc["messages"].([]any); ok {
		for _, item := range msgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if content, exists := m["content"]; exists {
				updated, err := walkRawContentField(content, fn)
				if err != nil {
					return err
				}
				m["content"] = updated
			}
		}
	}
	return nil
}

func sanitizeResponsesRawDoc(doc map[string]any, fn func(string) (string, error)) error {
	if inst, ok := doc["instructions"].(string); ok && inst != "" {
		updated, err := fn(inst)
		if err != nil {
			return err
		}
		doc["instructions"] = updated
	}
	if input, ok := doc["input"]; ok {
		updated, err := walkRawContentField(input, fn)
		if err != nil {
			return err
		}
		doc["input"] = updated
	}
	return nil
}

// walkRawContentField traverses string or nested structured content blocks
// (text, content, output, arguments, input string/map) applying fn to text values.
func walkRawContentField(v any, fn func(string) (string, error)) (any, error) {
	switch val := v.(type) {
	case string:
		return fn(val)
	case []any:
		for i, elem := range val {
			updated, err := walkRawContentField(elem, fn)
			if err != nil {
				return nil, err
			}
			val[i] = updated
		}
		return val, nil
	case map[string]any:
		for _, key := range []string{"text", "thinking", "arguments", "output", "content"} {
			if sub, exists := val[key]; exists {
				updated, err := walkRawContentField(sub, fn)
				if err != nil {
					return nil, err
				}
				val[key] = updated
			}
		}
		if inp, exists := val["input"]; exists {
			if m, ok := inp.(map[string]any); ok {
				if err := restoreOrInspectAnyMap(m, fn); err != nil {
					return nil, err
				}
			} else if s, ok := inp.(string); ok {
				updated, err := fn(s)
				if err != nil {
					return nil, err
				}
				val["input"] = updated
			}
		}
		return val, nil
	default:
		return v, nil
	}
}

func restoreOrInspectAnyMap(m map[string]any, fn func(string) (string, error)) error {
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			updated, err := fn(tv)
			if err != nil {
				return err
			}
			m[k] = updated
		case map[string]any:
			if err := restoreOrInspectAnyMap(tv, fn); err != nil {
				return err
			}
		case []any:
			for i, elem := range tv {
				if sm, ok := elem.(map[string]any); ok {
					if err := restoreOrInspectAnyMap(sm, fn); err != nil {
						return err
					}
				} else if ss, ok := elem.(string); ok {
					updated, err := fn(ss)
					if err != nil {
						return err
					}
					tv[i] = updated
				}
			}
		}
	}
	return nil
}

// restoreRawResponseJSON restores PII placeholders inside non-streaming native
// Anthropic/OpenAI Responses JSON payloads and extracts a redacted response summary.
func restoreRawResponseJSON(engine pii.Engine, session *pii.Session, body []byte) ([]byte, string) {
	if len(body) == 0 {
		return body, ""
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return body, ""
	}

	var anonParts []string
	collectSummary := func(s string) {
		if s != "" && len(anonParts) < 4 {
			anonParts = append(anonParts, s)
		}
	}

	hasPlaceholders := session != nil && len(session.Forward) > 0
	if engine == nil {
		engine = pii.NewNativeEngine()
	}

	restoreFn := func(s string) (string, error) {
		collectSummary(s)
		if !hasPlaceholders || s == "" {
			return s, nil
		}
		return engine.Deanonymize(s, session)
	}

	if content, ok := doc["content"]; ok {
		if updated, err := walkRawContentField(content, restoreFn); err == nil {
			doc["content"] = updated
		}
	}
	if output, ok := doc["output"]; ok {
		if updated, err := walkRawContentField(output, restoreFn); err == nil {
			doc["output"] = updated
		}
	}
	if ot, ok := doc["output_text"].(string); ok {
		if updated, err := restoreFn(ot); err == nil {
			doc["output_text"] = updated
		}
	}

	anonSummary := strings.Join(anonParts, "\n")
	if len(anonSummary) > 4096 {
		anonSummary = anonSummary[:4096]
	}

	if !hasPlaceholders {
		return body, anonSummary
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body, anonSummary
	}
	return out, anonSummary
}

// rawSSEPipelineTap streams SSE bytes line-by-line with zero full-stream buffering,
// restoring PII placeholders across chunk boundaries while capturing token usage
// (including prompt caching tokens) and anonymized response audit text.
type rawSSEPipelineTap struct {
	inner            io.ReadCloser
	engine           pii.Engine
	session          *pii.Session
	restorers        map[string]*pii.StreamRestorer
	pendingEventLine []byte
	lineBuf          bytes.Buffer
	outBuf           bytes.Buffer
	inTokens         int
	outTokens        int
	cacheReadTok     int
	cacheWriteTok    int
	hasUsage         bool
	anonResp         strings.Builder
	closed           bool
	eof              bool
	onClose          func(u rawParsedUsage, anonResp string)
}

func newRawSSEPipelineTap(
	inner io.ReadCloser,
	engine pii.Engine,
	session *pii.Session,
	onClose func(u rawParsedUsage, anonResp string),
) *rawSSEPipelineTap {
	return &rawSSEPipelineTap{
		inner:     inner,
		engine:    engine,
		session:   session,
		restorers: make(map[string]*pii.StreamRestorer),
		onClose:   onClose,
	}
}

func (t *rawSSEPipelineTap) restorerFor(key string) *pii.StreamRestorer {
	if t.session == nil || len(t.session.Forward) == 0 {
		return nil
	}
	if r, ok := t.restorers[key]; ok {
		return r
	}
	r := pii.NewStreamRestorer(t.engine, []*pii.Session{t.session})
	t.restorers[key] = r
	return r
}

func (t *rawSSEPipelineTap) Read(p []byte) (int, error) {
	for t.outBuf.Len() == 0 && !t.eof {
		var tmp [4096]byte
		n, err := t.inner.Read(tmp[:])
		if n > 0 {
			t.consumeBytes(tmp[:n])
		}
		if err != nil {
			if err == io.EOF {
				t.eof = true
				t.finish()
			} else {
				return 0, err
			}
		}
	}
	if t.outBuf.Len() > 0 {
		return t.outBuf.Read(p)
	}
	return 0, io.EOF
}

func (t *rawSSEPipelineTap) Close() error {
	t.finish()
	return t.inner.Close()
}

func (t *rawSSEPipelineTap) finish() {
	if t.closed {
		return
	}
	t.closed = true
	if len(t.pendingEventLine) > 0 {
		t.outBuf.Write(t.pendingEventLine)
		t.outBuf.WriteByte('\n')
		t.pendingEventLine = nil
	}
	if t.lineBuf.Len() > 0 {
		t.processLine(t.lineBuf.Bytes(), false)
		t.lineBuf.Reset()
	}
	if t.onClose != nil {
		t.onClose(rawParsedUsage{
			InputTokens:         t.inTokens,
			OutputTokens:        t.outTokens,
			CachedInputTokens:   t.cacheReadTok,
			CacheCreationTokens: t.cacheWriteTok,
			OK:                  t.hasUsage,
		}, t.anonResp.String())
	}
}

func (t *rawSSEPipelineTap) consumeBytes(chunk []byte) {
	for _, b := range chunk {
		if b == '\n' {
			t.processLine(t.lineBuf.Bytes(), true)
			t.lineBuf.Reset()
		} else if t.lineBuf.Len() < 256*1024 {
			t.lineBuf.WriteByte(b)
		} else {
			// Guard against pathological ultra-long lines without dropping stream
			t.outBuf.Write(t.lineBuf.Bytes())
			t.lineBuf.Reset()
			t.outBuf.WriteByte(b)
		}
	}
}

func (t *rawSSEPipelineTap) processLine(rawLine []byte, withNewline bool) {
	hasCR := len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\r'
	line := rawLine
	if hasCR {
		line = rawLine[:len(rawLine)-1]
	}

	writeLine := func(b []byte) {
		t.outBuf.Write(b)
		if hasCR {
			t.outBuf.WriteByte('\r')
		}
		if withNewline {
			t.outBuf.WriteByte('\n')
		}
	}

	flushPendingEventLine := func() {
		if len(t.pendingEventLine) > 0 {
			writeLine(t.pendingEventLine)
			t.pendingEventLine = nil
		}
	}

	trimmed := bytes.TrimSpace(line)
	if bytes.HasPrefix(trimmed, []byte("event:")) {
		flushPendingEventLine()
		t.pendingEventLine = append([]byte(nil), line...)
		return
	}
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		flushPendingEventLine()
		writeLine(line)
		return
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte("data:")))
	if len(payload) == 0 {
		flushPendingEventLine()
		writeLine(line)
		return
	}
	if bytes.Equal(payload, []byte("[DONE]")) {
		flushPendingEventLine()
		writeLine(line)
		return
	}

	if bytes.Contains(payload, []byte(`"usage"`)) {
		if u := parseRawJSONUsageDetail(payload); u.OK {
			if u.InputTokens > t.inTokens {
				t.inTokens = u.InputTokens
			}
			if u.OutputTokens > t.outTokens {
				t.outTokens = u.OutputTokens
			}
			if u.CachedInputTokens > t.cacheReadTok {
				t.cacheReadTok = u.CachedInputTokens
			}
			if u.CacheCreationTokens > t.cacheWriteTok {
				t.cacheWriteTok = u.CacheCreationTokens
			}
			t.hasUsage = true
		}
	}

	rewritten, preEvents := t.rewriteSSEPayload(payload)
	for _, pre := range preEvents {
		writeLine([]byte("event: content_block_delta"))
		writeLine(append([]byte("data: "), pre...))
		if withNewline {
			t.outBuf.WriteByte('\n')
		}
	}
	flushPendingEventLine()
	if rewritten != nil {
		writeLine(append([]byte("data: "), rewritten...))
		return
	}

	writeLine(line)
}

func (t *rawSSEPipelineTap) flushPendingAnthropicStop(keyPrefix string) [][]byte {
	var events [][]byte
	for k, r := range t.restorers {
		if keyPrefix != "" && !strings.HasPrefix(k, keyPrefix) {
			continue
		}
		if r == nil {
			continue
		}
		if flushed := r.Flush(); flushed != "" {
			if strings.HasPrefix(k, "anth:") {
				// Emit trailing buffered prefix as an Anthropic text_delta before stop
				parts := strings.SplitN(k, ":", 3)
				if len(parts) == 3 {
					var idx int
					_, _ = fmt.Sscanf(parts[1], "%d", &idx)
					deltaKey := "text"
					switch parts[2] {
					case "thinking_delta":
						deltaKey = "thinking"
					case "input_json_delta":
						deltaKey = "partial_json"
					}
					ev := map[string]any{
						"type":  "content_block_delta",
						"index": idx,
						"delta": map[string]any{"type": parts[2], deltaKey: flushed},
					}
					if b, err := json.Marshal(ev); err == nil {
						events = append(events, b)
					}
				}
			}
		}
	}
	return events
}

func (t *rawSSEPipelineTap) rewriteSSEPayload(payload []byte) ([]byte, [][]byte) {
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil, nil
	}

	evType, _ := doc["type"].(string)
	hasSession := t.session != nil && len(t.session.Forward) > 0

	switch evType {
	// Anthropic SSE events
	case "content_block_delta":
		delta, ok := doc["delta"].(map[string]any)
		if !ok {
			return nil, nil
		}
		idx := 0
		if f, ok := doc["index"].(float64); ok {
			idx = int(f)
		}
		deltaType, _ := delta["type"].(string)
		field := ""
		switch deltaType {
		case "text_delta":
			field = "text"
		case "thinking_delta":
			field = "thinking"
		case "input_json_delta":
			field = "partial_json"
		}
		if field == "" {
			return nil, nil
		}
		val, _ := delta[field].(string)
		if deltaType == "text_delta" && val != "" && t.anonResp.Len() < 4096 {
			t.anonResp.WriteString(val)
		}
		if !hasSession {
			return nil, nil
		}
		r := t.restorerFor(fmt.Sprintf("anth:%d:%s", idx, deltaType))
		restored, changed := r.ProcessChunk(val)
		if !changed {
			return nil, nil
		}
		delta[field] = restored
		out, err := json.Marshal(doc)
		if err != nil {
			return nil, nil
		}
		return out, nil

	case "content_block_stop":
		if !hasSession {
			return nil, nil
		}
		idx := 0
		if f, ok := doc["index"].(float64); ok {
			idx = int(f)
		}
		pre := t.flushPendingAnthropicStop(fmt.Sprintf("anth:%d:", idx))
		return nil, pre

	// OpenAI Responses SSE events
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.function_call_arguments.delta":
		val, _ := doc["delta"].(string)
		if evType == "response.output_text.delta" && val != "" && t.anonResp.Len() < 4096 {
			t.anonResp.WriteString(val)
		}
		if !hasSession {
			return nil, nil
		}
		itemID, _ := doc["item_id"].(string)
		r := t.restorerFor(fmt.Sprintf("resp:%s:%s", evType, itemID))
		restored, changed := r.ProcessChunk(val)
		if !changed {
			return nil, nil
		}
		doc["delta"] = restored
		out, err := json.Marshal(doc)
		if err != nil {
			return nil, nil
		}
		return out, nil

	case "response.output_text.done":
		if text, ok := doc["text"].(string); ok && hasSession {
			if t.engine == nil {
				t.engine = pii.NewNativeEngine()
			}
			if restored, err := t.engine.Deanonymize(text, t.session); err == nil && restored != text {
				doc["text"] = restored
				if out, merr := json.Marshal(doc); merr == nil {
					return out, nil
				}
			}
		}

	case "response.completed":
		if respObj, ok := doc["response"].(map[string]any); ok && hasSession {
			if rawBytes, err := json.Marshal(respObj); err == nil {
				restoredBytes, _ := restoreRawResponseJSON(t.engine, t.session, rawBytes)
				var restoredObj map[string]any
				if json.Unmarshal(restoredBytes, &restoredObj) == nil {
					doc["response"] = restoredObj
					if out, merr := json.Marshal(doc); merr == nil {
						return out, nil
					}
				}
			}
		}
	}

	return nil, nil
}
