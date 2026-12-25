package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	domainWebhook "github.com/betta-labs/cobweb/internal/domain/webhook"
	"github.com/betta-labs/cobweb/internal/gateway/headers"
	"github.com/betta-labs/cobweb/internal/observability/logger"
	"github.com/betta-labs/cobweb/internal/provider"
)

type Dispatcher interface {
	Dispatch(evt *domainWebhook.WebhookEvent)
	RegisterEndpoint(ep *domainWebhook.WebhookEndpoint)
	UnregisterEndpoint(id string)
	Endpoints() []*domainWebhook.WebhookEndpoint
}

type AsyncDispatcher struct {
	mu           sync.RWMutex
	endpoints    []*domainWebhook.WebhookEndpoint
	evtChan      chan *domainWebhook.WebhookEvent
	httpClient   *http.Client
	debounceMu   sync.Mutex
	debounceSeen map[string]time.Time
}

func NewAsyncDispatcher() *AsyncDispatcher {
	d := &AsyncDispatcher{
		endpoints:    make([]*domainWebhook.WebhookEndpoint, 0),
		evtChan:      make(chan *domainWebhook.WebhookEvent, 1000),
		httpClient:   provider.GetSharedHTTPClient(),
		debounceSeen: make(map[string]time.Time),
	}

	go d.startWorker()
	return d
}

func (d *AsyncDispatcher) RegisterEndpoint(ep *domainWebhook.WebhookEndpoint) {
	if ep == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, existing := range d.endpoints {
		if existing.ID != "" && existing.ID == ep.ID {
			if ep.Status == "active" {
				d.endpoints[i] = ep
			} else {
				d.endpoints = append(d.endpoints[:i], d.endpoints[i+1:]...)
			}
			return
		}
	}
	if ep.Status == "active" {
		d.endpoints = append(d.endpoints, ep)
	}
}

// UnregisterEndpoint removes a deleted or disabled endpoint from dispatch memory.
func (d *AsyncDispatcher) UnregisterEndpoint(id string) {
	if id == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	filtered := d.endpoints[:0]
	for _, ep := range d.endpoints {
		if ep != nil && ep.ID != id {
			filtered = append(filtered, ep)
		}
	}
	d.endpoints = filtered
}

// DispatchDebounced suppresses duplicate webhook bursts sharing the same key
// within minInterval while preserving non-blocking data-plane latency.
func (d *AsyncDispatcher) DispatchDebounced(key string, minInterval time.Duration, evt *domainWebhook.WebhookEvent) {
	if evt == nil {
		return
	}
	if key != "" && minInterval > 0 {
		now := time.Now()
		d.debounceMu.Lock()
		if last, ok := d.debounceSeen[key]; ok && now.Sub(last) < minInterval {
			d.debounceMu.Unlock()
			return
		}
		if len(d.debounceSeen) > 4096 {
			for k, t := range d.debounceSeen {
				if now.Sub(t) >= minInterval {
					delete(d.debounceSeen, k)
				}
			}
		}
		d.debounceSeen[key] = now
		d.debounceMu.Unlock()
	}
	d.Dispatch(evt)
}

func (d *AsyncDispatcher) Endpoints() []*domainWebhook.WebhookEndpoint {
	d.mu.RLock()
	defer d.mu.RUnlock()
	list := make([]*domainWebhook.WebhookEndpoint, len(d.endpoints))
	copy(list, d.endpoints)
	return list
}

func (d *AsyncDispatcher) Dispatch(evt *domainWebhook.WebhookEvent) {
	if evt == nil {
		return
	}
	if evt.EventID == "" {
		evt.EventID = fmt.Sprintf("evt-%d", time.Now().UnixNano())
	}
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now().UTC()
	}

	select {
	case d.evtChan <- evt:
	default:
		// Drop event if queue full to preserve data plane zero latency
	}
}

func (d *AsyncDispatcher) startWorker() {
	for evt := range d.evtChan {
		endpoints := d.Endpoints()
		for _, ep := range endpoints {
			if d.isSubscribed(ep, evt.EventType) {
				go d.deliverWithRetry(ep, evt)
			}
		}
	}
}

func (d *AsyncDispatcher) isSubscribed(ep *domainWebhook.WebhookEndpoint, eventType string) bool {
	if ep.Status != "active" {
		return false
	}
	for _, ev := range ep.Events {
		if ev == "*" || ev == eventType {
			return true
		}
	}
	return false
}

// DeliverOnce synchronously delivers a single event to an endpoint with retries
// (used for control-plane test pings without registering a permanent listener).
func (d *AsyncDispatcher) DeliverOnce(ep *domainWebhook.WebhookEndpoint, evt *domainWebhook.WebhookEvent) {
	if ep == nil || evt == nil {
		return
	}
	go d.deliverWithRetry(ep, evt)
}

func (d *AsyncDispatcher) deliverWithRetry(ep *domainWebhook.WebhookEndpoint, evt *domainWebhook.WebhookEvent) {
	payloadBytes, err := json.Marshal(evt)
	if err != nil {
		return
	}

	sig := generateHMACSignature(payloadBytes, ep.Secret)

	backoffs := []time.Duration{500 * time.Millisecond, 1 * time.Second, 2 * time.Second}
	var lastStatus int
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ep.URL, bytes.NewReader(payloadBytes))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Cobweb-Webhook-Dispatcher/0.1.0")
		if sig != "" {
			// Emit the canonical Cobweb signature header plus the legacy
			// BettaGate spelling so receivers keep verifying during the rename
			// transition. The legacy header is removed in the next minor.
			req.Header.Set(headers.Name(headers.SuffixSignature), "sha256="+sig)
			req.Header.Set(headers.LegacyName(headers.SuffixSignature), "sha256="+sig)
		}

		resp, err := d.httpClient.Do(req)
		if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			resp.Body.Close()
			return // Success
		}
		lastErr = err
		if resp != nil {
			lastStatus = resp.StatusCode
			resp.Body.Close()
		}

		if attempt < len(backoffs) {
			time.Sleep(backoffs[attempt])
		}
	}

	logger.Warn(context.Background(), "webhook delivery exhausted retries",
		logger.String("endpoint_id", ep.ID),
		logger.String("event_type", evt.EventType),
		logger.Int("status_code", lastStatus),
		logger.Err(lastErr),
	)
}

func generateHMACSignature(payload []byte, secret string) string {
	if secret == "" {
		return ""
	}
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}
