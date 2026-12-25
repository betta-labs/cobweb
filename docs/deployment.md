# Cobweb Deployment Guide

## Docker Compose
Deploy locally or in staging using Docker Compose:

```bash
docker-compose up -d
```

## Production Deployment
- **Database**: PostgreSQL 15+ instance with read-replicas.
- **Cache**: Redis 7+ cluster for rate limiting and quota counters.
- **Container Orchestration**: Kubernetes deployment with Horizontal Pod Autoscaler based on CPU & Request Latency.

## Observability (OpenTelemetry)

Cobweb exports OpenTelemetry traces via OTLP/HTTP when an endpoint is configured:

```bash
export COBWEB_OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318   # or OTEL_EXPORTER_OTLP_ENDPOINT
```

Span names: `gateway.chat_completions`, `gateway.embeddings` (request level) and
`provider_chat_execution`, `provider_embeddings_execution` (upstream level).
The W3C `traceparent` header is propagated to upstream providers automatically,
so traces span client → Cobweb → provider. Without an endpoint, tracing
falls back to log-only propagation (no exporter, no overhead).

## RBAC & Organization Scoping

SSO users default to `global_role=admin` (platform admin, full control-plane
access). To enable org-scoped isolation, set the default role for new SSO users
to `user`; they will only see/manage organizations listed in
`user_organizations` (backfilled to the default org by migration 000006):

```bash
export COBWEB_SSO_DEFAULT_ROLE=user
```

## SSO Providers

Beyond GitHub, Cobweb supports Google and any generic OpenID Connect
provider (Okta, Keycloak, Azure AD, ...) with ID-token signature verification:

```bash
# Google
export COBWEB_SSO_GOOGLE_CLIENT_ID=...
export COBWEB_SSO_GOOGLE_CLIENT_SECRET=...

# Generic OIDC
export COBWEB_SSO_OIDC_DISCOVERY_URL=https://idp.example.com/.well-known/openid-configuration
export COBWEB_SSO_OIDC_CLIENT_ID=...
export COBWEB_SSO_OIDC_CLIENT_SECRET=...
```

## Fine-Grained Quotas & Audit

- API keys and applications accept `monthly_budget_usd` (create/update). The
  data plane checks API-key → application → organization budgets in order;
  the first exceeded level returns `429 budget_exceeded`.
- Control-plane mutations (create/update/delete of providers, keys, routing
  rules, budgets, members, ...) are recorded in `admin_events` and readable by
  platform admins via `GET /api/v1/audit/events`.
- Routing rule changes are broadcast to all replicas via PostgreSQL
  LISTEN/NOTIFY (`cobweb_routing_changed`), so rule edits apply immediately
  without restarts.

## Media Endpoints

OpenAI-compatible media endpoints are proxied through the same gateway
pipeline (auth, routing, same-model failover, usage events):

- `POST /v1/images/generations` (DALL-E style image generation)
- `POST /v1/audio/speech` (TTS, returns audio bytes)
- `POST /v1/audio/transcriptions` (multipart `file` + `model` fields)

## Native Protocol Endpoints

Schemas are proxied transparently (no translation), only the model alias is
replaced with the resolved upstream id:

- `POST /v1/messages` and `POST /v1/messages/count_tokens` (Anthropic Messages API)
- `POST /v1/responses` (OpenAI Responses API)

Streaming responses are copied through as-is.

## Prompt Templates

Versioned prompt templates can be injected at request time (variables use
`{{name}}` placeholders; missing variables return an explicit error):

```bash
curl -X POST http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -H "X-Cobweb-Prompt-ID: <prompt-id>" \
  -H 'X-Cobweb-Prompt-Variables: {"topic":"physics"}' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"explain it"}]}'
```

Manage prompts via `/api/v1/prompts` (create, list, get, update, delete) and
`/api/v1/prompts/{id}/versions` (list, add immutable version snapshots).

## Caching Layers

- **Exact-match cache** (enabled by `COBWEB_CACHE_ENABLED=true`, no embedding
  needed): identical requests (org + model + messages fingerprint) are served
  from memory.
- **Semantic cache** (requires `COBWEB_CACHE_EMBEDDING_MODEL/BASE_URL/API_KEY`):
  cosine-similarity layer checked after the exact cache.

Usage events mark `metadata.cache_type=exact|semantic` and the
`/api/v1/usage/timeseries` endpoint powers the 14-day usage/error dashboard.

## Data Retention & Compliance

Set `COBWEB_RETENTION_DAYS` (e.g. `90`) to prune `usage_events` and `admin_events`
older than the window on a daily background job. See `docs/compliance.md` for
the SOC 2 / GDPR control mapping.

Provider health probe results are shared across replicas via Redis
(`cobweb:health:*`), so a probe failure observed by one instance routes
traffic away on all instances until the down-marker expires.

## Semantic Cache

The gateway can serve semantically similar requests from a response cache
(in-memory, or Redis-shared when `COBWEB_REDIS_ADDR` is set). Only deterministic
(`temperature=0`/unset), non-streaming, tool-free, multimodal-free and PII-free
requests are cached. Enable it by configuring an OpenAI-compatible embedding
endpoint:

```bash
export COBWEB_CACHE_ENABLED=true
export COBWEB_CACHE_EMBEDDING_MODEL=text-embedding-3-small
export COBWEB_CACHE_EMBEDDING_BASE_URL=https://api.openai.com/v1
export COBWEB_CACHE_EMBEDDING_API_KEY=sk-...
export COBWEB_CACHE_SIMILARITY_THRESHOLD=0.95
export COBWEB_CACHE_TTL=24h
```

Cache hits emit `usage_available=true` usage events with
`metadata.cache_hit=true` and expose `gateway_cache_hits_total` /
`gateway_cache_misses_total` Prometheus metrics.

## Conditional Routing & Canary

Routing rule targets may declare `conditions` matched against request
attributes derived from `X-Cobweb-*` headers (lowercased). Example: a canary
rule for `gpt-4o` sends 10% of `tier=gold` traffic to the new model:

```json
{
  "match_model": "gpt-4o",
  "strategy": "canary",
  "targets": [
    { "provider_id": "stable", "model_id": "gpt-4o", "priority": 1, "weight": 90 },
    { "provider_id": "canary", "model_id": "gpt-4o-2026-08", "priority": 2, "weight": 10,
      "conditions": { "tier": "gold" } }
  ]
}
```

```bash
curl -X POST http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -H "X-Cobweb-Tier: gold" \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}'
```

## Upgrading from BettaGate (Rename Compatibility)

The project was renamed from **BettaGate** to **Cobweb** (repository
`github.com/betta-labs/cobweb`). Existing deployments keep working: every
renamed surface either has a dual-read shim or a documented one-time change.

| Surface | Now | Compatibility |
|---------|-----|---------------|
| Go module | `github.com/betta-labs/cobweb` | Build-time only; no runtime impact |
| Binary / command | `cobweb` (`cobweb doctor`) | Update scripts and image entrypoints |
| Environment variables | `COBWEB_*` | Legacy `BG_*` names are still read; a one-time deprecation warning is logged per variable. Setting `COBWEB_SECURITY_MASTER_SECRET` unset while a legacy `BG_*` is present never falls back to a dev default silently — the legacy value is used |
| Control-plane headers | `X-Cobweb-*` | `X-BettaGate-*` and `X-Betta-*` (e.g. `X-Betta-PII-Action`) are still accepted; `X-Cobweb-*` wins when both are sent |
| Webhook signature | `X-Cobweb-Signature` | `X-BettaGate-Signature` is emitted alongside it for one release |
| Admin session cookie | `cobweb_session` | `bg_session` is still read, so open admin sessions survive the upgrade |
| PostgreSQL NOTIFY channels | `cobweb_routing_changed`, `cobweb_provider_changed`, `cobweb_guardrail_changed` | Migration `000009` makes triggers emit **both** the new and the legacy channel, so replicas still on the old build keep syncing during a rolling upgrade |
| Redis key prefixes / namespaces | `cobweb:*` | Old `bettagate:*` keys are simply orphaned and expire; in-flight RPM/TPM windows, circuit-breaker cooldowns and spend counters start fresh once |
| Browser storage keys | `cobweb_org_id`, `cobweb_lang`, `cobweb_runtime_api_key` | Legacy `bettagate_*` keys are read once, then migrated on next write |
| API key prefix (UI default) | `sk-cobweb-live` | Cosmetic only — keys are verified by hash, so existing `sk-betta-*` keys keep authenticating |
| Default local DSN / compose names | `cobweb` (user/db/volume/container) | Only affects fresh local volumes; set `COBWEB_DATABASE_URL` explicitly to keep using an existing database |
| Default dev master secret | `cobweb-dev-master-secret-32bytes!` | Production must set `COBWEB_SECURITY_MASTER_SECRET` explicitly; if you were relying on the old dev default and already stored provider credentials, re-enter them or keep pinning the old value |

Nothing above requires a coordinated flag day: a rolling upgrade where new
replicas start before old ones stop is safe.
