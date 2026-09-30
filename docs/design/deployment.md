# 详细设计文档 —— 部署 (deployment)

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-DD-DEPLOY-001 |
| 版本 | v0.1.0-draft |
| 状态 | 待评审 (Draft / Pending Review) |
| 上游文档 | [架构设计文档 §8](../architecture/ARCHITECTURE.md#8-部署架构)、[数据库 Schema 设计](database-schema.md) |
| 配套文档 | [CI/CD 与环境管理](ci-cd-and-environments.md)（环境晋升流程、GitHub Actions） |
| 最近更新 | 2026-09-30 |

本文档给出可直接使用的 monorepo 目录结构、`docker-compose` 编排文件与环境变量清单。

---

## 1. Monorepo 目录结构

```
xr_crypto/
├── docs/                        # 已有：requirements / architecture / standards / design
├── proto/                       # gRPC/Protobuf 契约（ADR-008），buf 管理
│   ├── buf.yaml
│   ├── buf.gen.yaml
│   └── quantcore/v1/quantcore.proto
├── services/
│   ├── trading-core/            # Go
│   │   ├── cmd/trading-core/main.go
│   │   ├── internal/{account,sentiment,strategy,risk,oms,api,eventbus,audit,platform}/
│   │   ├── go.mod
│   │   └── Dockerfile
│   ├── bot-service/              # Go
│   │   ├── cmd/bot-service/main.go
│   │   ├── internal/
│   │   ├── go.mod
│   │   └── Dockerfile
│   ├── md-gateway/                # Rust
│   │   ├── src/
│   │   ├── Cargo.toml
│   │   └── Dockerfile
│   └── quant-core/                # C++
│       ├── src/
│       ├── CMakeLists.txt
│       ├── vcpkg.json
│       └── Dockerfile
├── frontend/                      # React + TS + Vite
│   ├── src/
│   ├── package.json
│   └── Dockerfile
├── db/
│   └── migrations/                # golang-migrate SQL 文件（见 database-schema.md）
├── deploy/
│   ├── docker-compose.base.yml    # 所有环境共享的服务定义
│   ├── docker-compose.dev.yml     # dev 环境覆盖
│   ├── docker-compose.staging.yml # staging 环境覆盖
│   ├── docker-compose.prod.yml    # production 环境覆盖
│   ├── .env.dev.example
│   ├── .env.staging.example
│   └── .env.prod.example
├── .github/workflows/              # 见 ci-cd-and-environments.md
├── .gitignore
└── README.md
```

- 三套环境共享 `docker-compose.base.yml`（服务定义、网络、镜像名），只有 `.env.<env>` 与对应的 `docker-compose.<env>.yml`（端口映射、卷路径、副本数等差异）不同——遵循架构文档 8.4 节"不允许环境特有代码分支"的原则。
- `services/*/Dockerfile` 均为多阶段构建（builder stage 编译，最终 stage 用精简基础镜像 + 非 root 用户运行，响应《安全开发规范》第 3 节）。

---

## 2. `docker-compose.base.yml`

```yaml
name: xr-crypto

services:
  postgres:
    image: timescale/timescaledb:latest-pg16
    environment:
      POSTGRES_DB: ${POSTGRES_DB}
      POSTGRES_USER: ${POSTGRES_USER}
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U ${POSTGRES_USER}"]
      interval: 10s
      timeout: 5s
      retries: 5

  nats:
    image: nats:latest
    command: ["-js", "-sd", "/data"]     # JetStream 持久化到 /data（ADR-003）
    volumes:
      - natsdata:/data

  migrate:
    image: migrate/migrate
    depends_on:
      postgres:
        condition: service_healthy
    volumes:
      - ../db/migrations:/migrations
    command:
      ["-path", "/migrations", "-database",
       "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}?sslmode=disable",
       "up"]
    restart: "no"    # 一次性任务，跑完即退出

  md-gateway:
    build: ../services/md-gateway
    image: xr-crypto/md-gateway:${IMAGE_TAG:-local}
    depends_on:
      postgres: { condition: service_healthy }
      nats: { condition: service_started }
      migrate: { condition: service_completed_successfully }
    environment:
      DATABASE_URL: postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}
      NATS_URL: nats://nats:4222
      RUST_LOG: ${RUST_LOG:-info}
      EXCHANGE_ENV: ${EXCHANGE_ENV}          # demo | live，控制连哪个 WS 端点

  quant-core:
    build: ../services/quant-core
    image: xr-crypto/quant-core:${IMAGE_TAG:-local}
    depends_on:
      postgres: { condition: service_healthy }
      migrate: { condition: service_completed_successfully }
    environment:
      DATABASE_URL: postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}
    volumes:
      - quantcore-sock:/var/run/quantcore   # Unix Domain Socket 共享给 trading-core

  trading-core:
    build: ../services/trading-core
    image: xr-crypto/trading-core:${IMAGE_TAG:-local}
    depends_on:
      postgres: { condition: service_healthy }
      nats: { condition: service_started }
      quant-core: { condition: service_started }
      migrate: { condition: service_completed_successfully }
    environment:
      DATABASE_URL: postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@postgres:5432/${POSTGRES_DB}
      NATS_URL: nats://nats:4222
      QUANT_CORE_SOCK: /var/run/quantcore/quantcore.sock
      SECRET_MASTER_KEY: ${SECRET_MASTER_KEY}   # AES-256-GCM 主密钥（安全规范 §1）
      TRADING_MODE_DEFAULT: ${TRADING_MODE_DEFAULT:-paper}
    volumes:
      - quantcore-sock:/var/run/quantcore

  bot-service:
    build: ../services/bot-service
    image: xr-crypto/bot-service:${IMAGE_TAG:-local}
    depends_on:
      trading-core: { condition: service_started }
      nats: { condition: service_started }
    environment:
      TRADING_CORE_GRPC_ADDR: trading-core:9090
      NATS_URL: nats://nats:4222
      TELEGRAM_BOT_TOKEN: ${TELEGRAM_BOT_TOKEN}
      TELEGRAM_ALLOWED_CHAT_IDS: ${TELEGRAM_ALLOWED_CHAT_IDS}
      CLAUDE_API_KEY: ${CLAUDE_API_KEY}

  frontend:
    build: ../frontend
    image: xr-crypto/frontend:${IMAGE_TAG:-local}
    depends_on:
      trading-core: { condition: service_started }
    environment:
      API_PROXY_TARGET: http://trading-core:8080

volumes:
  pgdata:
  natsdata:
  quantcore-sock:
```

## 3. 环境覆盖文件示例

### `docker-compose.dev.yml`

```yaml
services:
  frontend:
    ports: ["3000:80"]
  trading-core:
    ports: ["8080:8080"]   # dev 直接暴露方便本机调试，staging/prod 不暴露到宿主机以外
    environment:
      LOG_LEVEL: debug
```

### `docker-compose.staging.yml`

```yaml
name: xr-crypto-staging   # 独立 compose project name，与 prod 完全隔离（架构文档 8.4）
services:
  frontend:
    ports: ["127.0.0.1:3001:80"]
  trading-core:
    ports: ["127.0.0.1:8081:8080"]
```

### `docker-compose.prod.yml`

```yaml
name: xr-crypto-prod
services:
  frontend:
    ports: ["127.0.0.1:3000:80"]   # 仅绑定本机/局域网网段，不做公网映射（ADR-006）
  trading-core:
    restart: unless-stopped
  md-gateway:
    restart: unless-stopped
  quant-core:
    restart: unless-stopped
  bot-service:
    restart: unless-stopped
```

**启动命令约定**：`docker compose -p xr-crypto-<env> -f deploy/docker-compose.base.yml -f deploy/docker-compose.<env>.yml --env-file deploy/.env.<env> up -d`

---

## 4. 环境变量清单

| 变量 | 使用方 | 说明 |
|---|---|---|
| `POSTGRES_DB` / `POSTGRES_USER` / `POSTGRES_PASSWORD` | postgres, migrate, 各服务 | 三套环境各自独立数据库/密码 |
| `SECRET_MASTER_KEY` | trading-core | AES-256-GCM 主密钥，32 字节，**不入库不入代码**，三套环境各自独立生成 |
| `EXCHANGE_ENV` | md-gateway, trading-core | `demo`（连 Testnet/Demo）\| `live`（连实盘 API），staging 固定 `demo`，dev 可选 |
| `TRADING_MODE_DEFAULT` | trading-core | 新增账号默认模式，防止误配置（AC-6 仍要求切换时二次确认，这里只是初始值） |
| `TELEGRAM_BOT_TOKEN` | bot-service | 每个环境使用**不同的 Bot**（dev/staging 用测试 Bot，避免和生产 Bot 的消息混在一起） |
| `TELEGRAM_ALLOWED_CHAT_IDS` | bot-service | 逗号分隔的白名单 Chat ID（FR-BOT-005） |
| `CLAUDE_API_KEY` | bot-service | Claude API 凭证 |
| `IMAGE_TAG` | 所有服务 | CI 构建时传入 git commit sha 或版本号，dev 默认 `local` |
| `RUST_LOG` / `LOG_LEVEL` | 各服务 | 日志级别 |

`.env.<env>.example` 提交到仓库（不含真实值），真实的 `.env.<env>` 文件按《安全开发规范》第 1 节要求不入库（已在 `.gitignore` 中排除）。

---

## 5. Dockerfile 模式（以 `trading-core` 为例，其余服务同构）

```dockerfile
# syntax=docker/dockerfile:1
FROM golang:1.23 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/trading-core ./cmd/trading-core

FROM gcr.io/distroless/static-debian12
COPY --from=builder /out/trading-core /trading-core
USER nonroot:nonroot
ENTRYPOINT ["/trading-core"]
```

- Rust/C++ 服务同样采用 builder + distroless（或 `debian:slim`，C++ 若需要动态链接 vcpkg 产出的 `.so` 则用 `debian:slim` 而非 distroless）两阶段模式。
- 镜像构建产出后在 CI 中跑 `trivy image` 扫描（安全规范第 3 节）。

---

## 6. 运维 Runbook 要点

| 操作 | 命令/步骤 |
|---|---|
| 首次启动 dev 环境 | `cp deploy/.env.dev.example deploy/.env.dev`（填入本机/测试凭证）→ `docker compose -p xr-crypto-dev -f deploy/docker-compose.base.yml -f deploy/docker-compose.dev.yml --env-file deploy/.env.dev up -d` |
| 执行数据库迁移 | `migrate` service 随 `up` 自动执行；单独执行新迁移：`docker compose ... run --rm migrate -path /migrations -database "$DATABASE_URL" up` |
| 备份（响应 NFR-OPS-001） | 每日 cron 调用 `docker compose exec postgres pg_dump -Fc ... > backup_$(date +%F).dump`，异地保存 30 天；WAL 归档配置在 `postgres` 镜像的 `postgresql.conf` 挂载覆盖 |
| 恢复演练 | 在 `dev` 环境用最近备份跑 `pg_restore`，核对关键表行数与 `ops.audit_log` 最新记录时间 |
| 查看 quant-core 健康 | `docker compose exec quant-core grpc_health_probe -addr unix:///var/run/quantcore/quantcore.sock`（详细设计文档 `quant-core.md` 中补充健康检查 RPC 定义） |
| 升级 production | 见 [`ci-cd-and-environments.md`](ci-cd-and-environments.md) 的 `workflow_dispatch` 手动升级流程，不在本文档手工操作 |

---

*请 review 本文档，确认目录结构、compose 拓扑与环境变量清单是否符合预期。下一步：`ci-cd-and-environments.md`。*
