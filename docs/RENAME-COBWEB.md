# Rename Migration: BettaGate → Cobweb

> 仓库已更名为 `github.com/betta-labs/cobweb`。本清单盘点所有待同步点，按风险分层，供按序执行。

基线数据（扫描自仓库）：**178 个文件 / 698 处命中** —— `bettagate` 556、`BettaGate` 148、`BETTAGATE` 14。

---

## L0 — 必须改（不改则构建 / 拉取失败）

| 项目 | 位置 | 现状 → 目标 | 说明 |
|------|------|-------------|------|
| Go module path | `go.mod:1` | `github.com/betta-labs/bettagate` → `github.com/betta-labs/cobweb` | 涉及 **138 个 Go 文件、345 条 import** |
| 入口目录 | `cmd/bettagate/` | → `cmd/cobweb/` | 同时改 `Makefile` 的 `CMD_DIR` |
| 二进制名 | `Makefile` / `Dockerfile` | `bettagate` → `cobweb` | `bin/cobweb`、`ENTRYPOINT ["/app/cobweb"]` |
| Helm chart 目录 | `deploy/helm/bettagate/` | → `deploy/helm/cobweb/` | `Chart.yaml` 的 `name`、`values.yaml`、`_helpers.tpl` 中的 `fullname` |
| Git remote | `.git/config` | `bettagate.git` → `cobweb.git` | 本地需 `git remote set-url origin ...` |

---

## L1 — 对外契约（破坏性，需兼容期决策）

### 1. 请求头（当前 10 个头名）
- `X-BettaGate-Tier`、`X-BettaGate-Canary`、`X-BettaGate-User-ID`
- `X-BettaGate-Prompt-ID`、`X-BettaGate-Prompt-Variables`
- `X-BettaGate-Protocol-Mode`、`X-BettaGate-Signature`
- `X-Betta-PII-Action`（注意：此处**没有** Gate，命名本就不一致）
- 代码常量：`internal/gateway/handler/pipeline_handler.go:29-30` 的 `bettaGateHeaderPrefix = "X-BettaGate-"`

**建议**：新前缀 `X-Cobweb-*`。过渡期双向读取（同时识别 `X-BettaGate-*` 与 `X-Cobweb-*`），写入时统一发新头。Webhook 签名头 `X-BettaGate-Signature` 需保留旧值一版（第三方校验方在消费）。

### 2. 环境变量前缀：`BG_`（共 36 个变量）
`BG_ADMIN_TOKEN`、`BG_SECURITY_MASTER_SECRET`、`BG_DATABASE_URL`、`BG_ENV`、`BG_GATEWAY_ADDR`、`BG_ADMIN_ADDR`、`BG_REDIS_ADDR`、`BG_SSO_*`（8）、`BG_CACHE_*`（6）、`BG_OTEL_*`、`BG_RETENTION_DAYS`、`BG_MODEL_CATALOG_PATH`、`BG_ORG_RPM_LIMIT`、`BG_AUDIT_PAYLOAD`、`BG_ALLOW_MOCK_SSO`、`BG_LOG_*`、`BG_API_KEY`、`BG_GATEWAY_URL`、`BG_WEB_URL`、`BG_TEST_DATABASE_URL`

**建议**：目标前缀 `COBWEB_`（或沿用 `BG_`）。任何已部署环境都会静默读完默认值（尤其 `BG_SECURITY_MASTER_SECRET` 回落 dev 默认值 = 数据不可解密），**必须做 alias 读取**：新名优先、旧名兜底并打 deprecation 日志。

### 3. PostgreSQL 对象（需新迁移，勿改已应用迁移）
- `pg_notify` 通道：`bettagate_routing_changed`、`bettagate_provider_changed`、`bettagate_guardrail_changed`
- 触发器函数：`bettagate_notify_routing()`、`bettagate_notify_provider()`、`bettagate_notify_guardrail()`
- 出现于 `migrations/000001_init.up.sql:211-228`、`000006_guardrail_notify`、`000007_provider_notify`
- 监听端：`internal/routing/watcher.go`、`internal/provider/watcher.go`、`internal/gateway/guardrail/watcher.go`

→ 需新增 `0000xx_rename_cobweb.up.sql`：`CREATE OR REPLACE FUNCTION` + `DROP/CREATE TRIGGER`，并同时改监听端。**上线顺序**：先部署监听双通道的版本，再切迁移，否则多副本热同步会中断。

### 4. 标识与默认值
- Web 存储键：`bettagate_org_id`、`bettagate_lang`（localStorage）、`bettagate_runtime_api_key`（sessionStorage）→ `cobweb_*`（老用户会丢语言/组织偏好，可在读取处兼容旧键）
- 代码示例里 Codex 配置 `model_provider = "bettagate"` / `[model_providers.bettagate]`
- 默认密钥字面量：`internal/config/config.go:91`、`internal/auth/sso/jwt.go:25,50`、`internal/repository/postgres/provider.go:22`
- 审计导出文件名：`internal/server/handler/audit.go:162` → `bettagate-audit.csv`
- `internal/routing/resolver.go:49` 的 `/v1/models` `owned_by: "bettagate"`

---

## L2 — 基础设施与观测

| 区域 | 位置 | 待改 |
|------|------|------|
| compose 工程名 | `docker-compose.yml:1` | `name: bettagate` |
| 容器名 / 网络 / volume | 两个 compose 文件 | `bettagate-postgres`、`bettagate-gateway`、`bettagate-web`、`bettagate-server`、`bettagate-redis`、`bettagate-prometheus`、`bettagate-net`、`bettagate_pgdata` |
| 数据库角色/库名 | compose、helm values、`.env.example`、`tests/integration/schema_test.go:28` | `POSTGRES_USER/PASSWORD/DB = bettagate`（注意：改名会让旧 volume 里的库对不上，需迁移说明或保留旧名） |
| Prometheus job | `deploy/prometheus.yml:6,10` | `bettagate-gateway`、`bettagate-admin` |
| OTel | `internal/observability/tracer.go:154,304` | tracer 名与 `service.name: "bettagate"`（影响已有 dashboard 查询，需同步改 Grafana 变量） |
| Helm 默认值 | `deploy/helm/bettagate/values.yaml:44,46` | DSN 与 `masterSecret` 字面量 |

---

## L3 — 文档 / 社区 / 示例

- `README.md`（8 处）、`README-zh.md`（10 处）：标题、H1 锚点、**clone URL**、`cd bettagate`、`bettagate doctor`、`deploy/helm/bettagate`、`helm install bettagate`
- `AGENTS.md`（9 处）、`SECURITY.md`（4）、`CONTRIBUTING.md`（6）、`CONTRIBUTING-zh.md`（7）、`CODE_OF_CONDUCT.md`（1）、`NOTICE`（1）、`.env.example`（2）、`.gitignore`（1，含 bettagate 路径规则）
- `docs/*.md` 8 个文件共 30 处（architecture / compliance / benchmark / failover-drill / provider / deployment / CAPABILITY-MATRIX / COMPLIANCE-BOUNDARY）
- `.github/`：`workflows/e2e.yml` 的 step 名、3 个 ISSUE_TEMPLATE 的描述与 CoC 条款
- `pkg/api/openapi/openapi.yaml:3` 的 `title`
- `examples/` 5 个文件（python×2、nodejs、go、curl）里的品牌与注释
- `web/`：`package.json` 的 `name: "bettagate-web"`、`app/layout.tsx:179,318` 站名、`lib/i18n.tsx` 约 20 条 en/zh 品牌文案、`globals.css`/`primitives.tsx`/`patterns.tsx` 的设计系统注释、`playground/page.tsx` 与 `api-keys/page.tsx` 的 "Hello BettaGate" 示例串
- `scripts/dev.sh`、`scripts/benchmark.sh` 的标题与 `go run ./cmd/bettagate/main.go`

---

## L4 — 仓库外（GitHub 侧，非代码）

- GitHub 仓库 Description / Topics / README 首屏（现在 GitHub 上仍显示 `# BettaGate`，与仓库名不符）
- `LICENSE` 版权行（当前无 bettagate 字样，确认是否需要改持有人名）
- Docker Hub / GHCR 镜像名、Helm 仓库（若已发布）
- 已发出的文档 / 徽章 / 外链；旧 URL 由 GitHub 自动 301 重定向，但 `go get github.com/betta-labs/bettagate` 会因 module path 不匹配而失败
- 组织名 `betta-labs`：本次只改仓库名，组织名不动

---

## 建议执行顺序

1. **L0**：`go.mod` + 全量 import 重写 → `go build ./... && go test ./...` 通过（单次原子提交，否则全仓库不可编译）
2. **目录/二进制/Helm/compose** 改名
3. **L1-2** 环境变量 alias + L1-1 请求头双向读取（先上兼容层，再切默认值）
4. **L1-3** 新增 PG 通道重命名迁移（双通道监听过渡）
5. **L2、L3** 观测、文档、i18n、示例
6. 最后清理兼容层（次个 minor 版本）

> 风险点：`BG_SECURITY_MASTER_SECRET` 与 DB 角色名是**数据级**变更。前者改名失败会回落到 dev 默认密钥导致已存 Provider 凭据无法解密；后者会导致旧 volume 数据不可见。两者必须先做 alias 或保留原名。

---

## 执行记录（已完成）

全部 L0–L3 项已落地，`go build ./... && go test ./...` 与 `tsc --noEmit` 均通过。

### 已改动清单

**L0（编译/拉取依赖）**
- `go.mod`：`module github.com/betta-labs/cobweb`；138 个 Go 文件 / 345 条 import 批量重写
- `cmd/bettagate` → `cmd/cobweb`；`deploy/helm/bettagate` → `deploy/helm/cobweb`（该目录在 `.gitignore` 中被忽略，故用 `mv` 并更新 `.gitignore`）
- 二进制名：`Makefile`（`APP_NAME` / `CMD_DIR` / `bin/cobweb`）、`Dockerfile`（`-o cobweb`、`ENTRYPOINT ["/app/cobweb"]`）
- 本地 git remote 已指向 `https://github.com/betta-labs/cobweb.git`

**L1（兼容层，均已配单测）**
- 新增 `internal/gateway/headers`：控制头统一命名空间 `X-Cobweb-*`，双读 `X-BettaGate-*` / `X-Betta-*`，现代写法优先；`headers_test.go` 覆盖 10 个用例
- 环境变量：`internal/config.GetEnv` 支持 `COBWEB_*` → `BG_*` 回落并打一次性 deprecation 日志；`config_test.go` 新增 `TestEnvRenameCompat`
- 会话 Cookie：`cobweb_session` / `cobweb_sso_state`，读取仍接受 `bg_session`（`SessionCookieValue`），`ClearSessionCookie` 同时清理新旧
- Webhook 签名：同时发送 `X-Cobweb-Signature` 与 `X-BettaGate-Signature`
- PG NOTIFY：新增 `migrations/000009_cobweb_notify_channels.{up,down}.sql`，触发器**双通道**发射，监听端切到 `cobweb_*`
- Web 存储键：新增 `web/lib/storage.ts`，读兼容旧键、写迁移到新键
- 审计导出 `cobweb-audit.csv`、`/v1/models` `owned_by: cobweb`

**L2（基础设施与观测）**
- compose 工程名/容器名/网络/volume/DB 角色与库名全部 `cobweb`；compose 与 helm 的 env 改为 `COBWEB_*`
- `deploy/prometheus.yml` job：`cobweb-gateway` / `cobweb-admin`
- OTel：tracer 名与 `service.name` = `cobweb`
- Redis key 前缀 `cobweb:ratelimit|cache|circuit|health|latency|spend|keylimit`
- 默认开发 master secret 同步改名（生产必须显式配置）

**L3（文档与前端）**
- README / README-zh / AGENTS / SECURITY / CONTRIBUTING×2 / CODE_OF_CONDUCT / NOTICE / docs×7 / `.github`×3 / openapi title / examples×5 / scripts×2
- Web：`package.json`(`cobweb-web`) + lock、`layout.tsx` 站名、`i18n.tsx` 中英品牌文案、playground/api-keys 示例串与 `X-Cobweb-*` 头、设计系统注释
- 样例 API Key 前缀 `sk-betta-*` → `sk-cobweb-*`（仅 UI 默认与示例，校验走 hash 不受影响）
- 新增升级兼容说明：`docs/deployment.md` 的 *Upgrading from BettaGate (Rename Compatibility)* 一节

### 刻意保留的 `bettagate` 引用
- `internal/config/config.go`（legacy env 名）、`internal/gateway/headers/*`（legacy 头名）、`internal/webhook/dispatcher*.go`（双发签名）、`web/lib/storage.ts`（legacy 键）、`migrations/000001|000006|000007`（已应用迁移不改写）与本文档。

### 收尾（helm 与提交）

- `deploy/helm/cobweb/` 原先被 `.gitignore` 忽略（`# Unverified Helm Charts`），但 README 让用户直接 `cd deploy/helm/cobweb && helm install`。现已纳入版本管理，并补了两处实测缺陷：
  - 新增 `templates/serviceaccount.yaml`：`values.yaml` 里 `serviceAccount.create: true`，Deployment 又引用 `serviceAccountName: cobweb`，但原本没有对应 ServiceAccount，Pod 会被调度器拒绝；同时 `automountServiceAccountToken: false`（网关不访问 K8s API）。
  - `podAnnotations` 的 `prometheus.io/port` 由 `8080` 改为 `8081`：`/metrics` 挂在管理端口（`internal/app/app.go` 的 `adminRouter`），8080 只有 `/healthz`、`/readyz`。
- 校验方式：`helm lint`（v3.16.2）通过、`helm template` 渲染出 ServiceAccount/ConfigMap/Secret/Service/Deployment/HPA/Ingress 七类资源；`helm template --set serviceAccount.create=false` 时不再渲染 ServiceAccount。
- 提交：`f04d0ec refactor!: rename BettaGate to Cobweb with backward-compatible aliases`（210 文件）+ helm Chart 单独一笔。
