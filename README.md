# Cobweb

**Enterprise-grade AI Gateway and Control Plane** — High-performance, unified, OpenAI-compatible infrastructure for connecting, routing, securing, governing, and observing multi-provider AI workloads.

[English](README.md) · [简体中文](README-zh.md)

> **Core Vision:** An ultra-low latency data plane combined with an explicit, observable enterprise control plane. Model Capability Is Sacred.

---

## Why Enterprises Choose Cobweb (Differentiation Matrix)

| Dimension | Cobweb (Go 1.26+) | LiteLLM (Python) | Portkey (Node.js) | One-API / new-api |
|---|:---:|:---:|:---:|:---:|
| **Architecture & Performance** | **Pure Go Native Concurrent, P50 < 0.03ms** | Python/FastAPI Overhead | Node.js Single Thread | Basic Go/Gin Proxy |
| **Streaming Guarantee** | **Zero Full-Buffer Streaming** | Chunk Latency | Buffered Streaming | Simple Passthrough |
| **PII Privacy & Compliance** | **Algorithmic (ISO 7064/Luhn) + 2-Way Restore** | Redaction Only | Basic Masking | ❌ None |
| **Organizational Attribution** | **4-Tier Hierarchy (Org→Project→App→Key)** | 2-Tier Org/User | Workspace | Channel/User |
| **Rate Limiting Matrix** | **RPM + Actual-Usage TPM + CAS Concurrency** | Basic Limits | Basic Limits | IP Rate Limit |
| **Downgrade Invariant** | **Model Capability Is Sacred (No Silent Downgrades)** | Allows Auto-downgrade | Fallback | Unordered Fallback |
| **Private-First & Local Ecosystem** | **100% Self-Hosted + Global & Domestic Models** | Global Cloud Focused | Global SaaS Focused | Relay Focused |

---

## Key Core Pillars

### 1. 2-Way PII Algorithmic Shield & Stream Restoration
* **High-Accuracy Pure Algorithmic Detection**: Native support for **ISO 7064:MOD 11-2 (China ID Card)**, **Luhn Algorithm (Credit/Debit Card)**, **GB 32100 (Unified Social Credit Code)**, **Cloud API Keys (OpenAI, Anthropic, AWS, GitHub)**, **JWT**, and E.164 phone numbers.
* **Bidirectional Session De-anonymization (`Anonymize`)**: Sensitive entities are replaced with session tokens (e.g. `[IDCARD_1]`, `[PHONE_1]`) before leaving enterprise boundaries and restored on in-flight SSE streaming chunks across **text, reasoning tokens, and `tool_calls` arguments** with zero user latency.

### 2. Four-Tier FinOps Attribution & Fine-Grained RBAC
* **Hierarchical Tree**: `Organization → Project → Application → API Key` with fine-grained platform RBAC (`admin`, `team_leader`, `member`, `viewer`), org-scoped (`org_admin`, `member`), and project memberships (`project_members`).
* **Multi-Dimensional Controls**: Sliding-window RPM, **Actual-Usage driven TPM**, CAS atomic concurrency slots, Redis spend tracking, with 80% soft warning and 100% hard blocking.
* **Chargeback CSV Export**: Direct monthly CSV export broken down by project and application for enterprise ERP reconciliation.

### 3. Same-Model Cross-Provider Failover & Coding Agent Support
* **Model Capability Is Sacred**: Automatically routes to a secondary provider (e.g. Azure OpenAI → OpenAI) for the same model when outages or rate limits occur, without silent downgrades.
* **Coding Agent Ready**: Supports both native Anthropic `/v1/messages` passthrough and real-time cross-dialect translation (so **Claude Code** can run against DeepSeek, OpenAI, Qwen, or private vLLM), per-provider `outbound_proxy` (`http`/`https`/`socks5`/`socks5h`), upstream model discovery/sync, and in-console Quick Connect snippets.

---

## Quick Start

### 1. Docker Compose (Production Suite)

```bash
git clone https://github.com/betta-labs/cobweb.git
cd cobweb

# Launch production stack (Postgres 16, Redis 7, Gateway, Web Console, Prometheus)
export COBWEB_SECURITY_MASTER_SECRET="your-secure-32b-master-secret!"
export COBWEB_ADMIN_TOKEN="your-bootstrap-admin-token"
docker compose -f docker-compose.prod.yml up -d

# Run built-in operational diagnostics
cobweb doctor
```

Open `http://localhost:3000` in your browser and sign in with `COBWEB_ADMIN_TOKEN` (or configured OAuth/OIDC SSO). Mock SSO login is strictly disabled outside `development`.

### 2. Kubernetes Helm Chart Deployment

```bash
cd deploy/helm/cobweb

helm install cobweb . -n ai-gateway --create-namespace \
  --set ingress.hosts[0].host=gateway.ai.yourcompany.com \
  --set ingress.hosts[1].host=admin.ai.yourcompany.com \
  --set secrets.masterSecret="your-secure-32b-master-secret!"
```

> `values.yaml` ships two ingress hosts (gateway `:8080`, admin `:8081`). Overriding
> `ingress.hosts` replaces the whole list, so set both entries — otherwise the console
> host disappears from the Ingress.

---

## Developer Quickstart (OpenAI SDK)

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://localhost:8080/v1",
    api_key="sk-cobweb-live-your-project-key",
    default_headers={"X-Cobweb-PII-Action": "anonymize"}  # Dynamic PII Strategy
)

response = client.chat.completions.create(
    model="gpt-5.2",
    messages=[{"role": "user", "content": "Verify customer ID 110101199003072345"}],
    stream=True
)

for chunk in response:
    if chunk.choices[0].delta.content:
        print(chunk.choices[0].delta.content, end="", flush=True)
```

---

## Performance Benchmarks

* **P50 Gateway Overhead**: `0.025 ms (24.5 μs)`
* **P99 Latency Stability**: `0.18 ms`
* **Throughput Peak**: `40,000+ RPS`
* **Baseline Memory**: `32 MB`

See [docs/benchmark.md](docs/benchmark.md) for full benchmark reproductions.

---

## License

Apache 2.0 License.
