# 详细设计文档 —— CI/CD 与环境管理 (ci-cd-and-environments)

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-DD-CICD-001 |
| 版本 | v0.1.0-draft |
| 状态 | 待评审 (Draft / Pending Review) |
| 上游文档 | [架构设计文档 §8.4、§10.2/10.3](../architecture/ARCHITECTURE.md)、[部署详细设计](deployment.md) |
| 响应需求 | NFR-CICD-001、NFR-INFRA-001、NFR-DEVPROC-001、NFR-MAINT-003（ADR-008） |
| 最近更新 | 2026-09-30 |

---

## 1. 仓库与分支策略

- 远程仓库：`git@github.com:Arecardo/xr_crypto.git`（monorepo，用户已创建）。
- 分支模型：
  - `main`：受保护分支，只能通过 PR 合并；要求 CI 全绿 + 至少一次 Review 通过（响应《Agentic 开发流程规范》）。
  - `feature/<module>-<short-desc>`：功能分支，对应批次 0~4 的每个模块。
  - 不使用长期存在的 `develop` 分支——`main` 直接对应 `staging` 自动部署的来源，保持简单（规模不需要 GitFlow 的复杂度）。
- Commit 规范：Conventional Commits（`feat:`/`fix:`/`docs:`/`refactor:`/`test:`），PR 描述必须列出涉及的 SRS 需求编号（各语言规范已有此要求，此处重申为仓库级别的 PR 模板）。
- `.github/pull_request_template.md` 内容包含：涉及需求编号、涉及架构文档章节、测试情况（单元/集成/回归）、是否需要人工在 staging 验证。

## 2. GitHub Environments 配置

利用 GitHub 的 **Environments** 功能对应架构文档 8.4 节的三套环境，用于secret 隔离与部署审批门槛：

| GitHub Environment | 对应本机环境 | Secrets | 部署审批 |
|---|---|---|---|
| `staging` | `xr-crypto-staging`（本机 compose project） | Demo/Testnet API Key、staging 专用 Telegram Bot Token、staging DB 密码、`SECRET_MASTER_KEY` | 无需人工审批，`main` 合并后自动部署 |
| `production` | `xr-crypto-prod`（本机 compose project） | 生产 API Key（模拟盘或实盘，取决于当前 AC-5 模式）、生产 Bot Token、生产 DB 密码 | **必须配置 Required reviewers**（至少用户本人），对应资金安全的人工关卡 |

`dev` 环境不需要 GitHub Environment，纯本地开发使用，不接入 CI/CD。

## 3. Workflow 设计

### 3.1 `.github/workflows/ci.yml`（PR / push 触发）

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  proto:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: bufbuild/buf-setup-action@v1
      - run: buf lint proto
      - run: buf breaking proto --against '.git#branch=main'   # ADR-008：破坏性变更检测
      - run: buf generate proto
      - run: git diff --exit-code   # 生成产物必须与已提交的一致（不手工改 stub）

  go:
    runs-on: ubuntu-latest
    strategy:
      matrix: { service: [trading-core, bot-service] }
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version-file: "services/${{ matrix.service }}/go.mod" }
      - run: golangci-lint run ./...
        working-directory: services/${{ matrix.service }}
      - run: govulncheck ./...
        working-directory: services/${{ matrix.service }}
      - run: go test -race -cover ./...
        working-directory: services/${{ matrix.service }}

  rust:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: dtolnay/rust-toolchain@stable
        with: { components: "clippy, rustfmt" }
      - run: cargo fmt --check
        working-directory: services/md-gateway
      - run: cargo clippy --all-targets --all-features -- -D warnings
        working-directory: services/md-gateway
      - run: cargo audit
        working-directory: services/md-gateway
      - run: cargo test
        working-directory: services/md-gateway

  cpp:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: lukka/run-vcpkg@v11
      - run: cmake --preset=ci && cmake --build build --parallel
        working-directory: services/quant-core
      - run: ctest --test-dir build --output-on-failure
        working-directory: services/quant-core

  frontend:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
      - run: npm ci && npm run lint && npm run test
        working-directory: frontend

  image-scan:
    needs: [go, rust, cpp, frontend]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Build images
        run: docker compose -f deploy/docker-compose.base.yml build
      - name: Trivy scan
        uses: aquasecurity/trivy-action@master
        with: { scan-type: "image", severity: "HIGH,CRITICAL" }
```

所有 job 必须全部成功才允许合并（`main` 分支保护规则中勾选这些 job 为必需状态检查）。

### 3.2 `.github/workflows/cd-staging.yml`（`main` 合并后自动触发）

```yaml
name: Deploy Staging
on:
  push:
    branches: [main]

jobs:
  deploy-staging:
    runs-on: [self-hosted, xr-crypto-local]   # 自建 runner，见第 4 节
    environment: staging
    steps:
      - uses: actions/checkout@v4
      - name: Build & tag images
        run: docker compose -f deploy/docker-compose.base.yml build
        env: { IMAGE_TAG: ${{ github.sha }} }
      - name: Deploy to staging compose project
        run: |
          docker compose -p xr-crypto-staging \
            -f deploy/docker-compose.base.yml -f deploy/docker-compose.staging.yml \
            --env-file deploy/.env.staging up -d
        env: { IMAGE_TAG: ${{ github.sha }} }
      - name: Run integration + regression suite
        run: ./scripts/run-integration-tests.sh staging
      - name: Notify result via Telegram
        if: always()
        run: ./scripts/notify-telegram.sh "${{ job.status }}" "${{ github.sha }}"
```

- `run-integration-tests.sh` 对应架构文档 10.1 节的集成测试 + 回归测试套件，针对 `staging` 环境（真实 Bybit Testnet / OKX Demo）运行端到端场景。
- 失败时不自动回滚（回滚策略在积累一定运维经验后再补充自动化，MVP 阶段人工介入排查）。

### 3.3 `.github/workflows/promote-production.yml`（手动触发，资金安全关卡）

```yaml
name: Promote to Production
on:
  workflow_dispatch:
    inputs:
      confirm:
        description: '输入 "PROMOTE" 确认升级生产环境'
        required: true

jobs:
  promote:
    if: github.event.inputs.confirm == 'PROMOTE'
    runs-on: [self-hosted, xr-crypto-local]
    environment: production   # 触发 GitHub Environment 的 Required reviewers 审批
    steps:
      - uses: actions/checkout@v4
      - name: Deploy to production compose project
        run: |
          docker compose -p xr-crypto-prod \
            -f deploy/docker-compose.base.yml -f deploy/docker-compose.prod.yml \
            --env-file deploy/.env.prod up -d
        env: { IMAGE_TAG: ${{ github.sha }} }
      - name: Notify via Telegram
        run: ./scripts/notify-telegram.sh "promoted" "${{ github.sha }}"
```

- 从模拟盘切到实盘（AC-6）是**独立于本 workflow 的另一个关卡**：即使代码升级到了 production，`exchange_account.mode` 仍需要在看板/Bot 上单独二次确认才会切换，代码发布 ≠ 实盘开关。

## 4. Self-hosted Runner（响应架构文档"部署目标是本地机器"）

- 因为部署目标是用户本地机器（AC-13），GitHub 托管的 runner 无法访问它，所以在本机注册一个 **self-hosted runner**，打上标签 `xr-crypto-local`。
- 安全约束（响应《安全开发规范》第 6 节）：
  - Runner 只在本仓库范围内使用，不设置为组织级共享 runner。
  - 仓库设置中关闭"Fork pull requests 可运行 workflow"（默认已关闭，需确认未被放宽）。
  - Runner 进程使用独立的系统账号运行，不与运行交易服务的账号共用，降低横向渗透风险。
  - Runner 上不长期缓存生产凭证；`staging`/`production` 所需的 `.env` 文件由部署脚本在运行时从 GitHub Environment Secrets 写入，workflow 结束后清理临时文件。

## 5. 测试层级 ↔ CI 阶段映射（呼应架构文档 10.1 表格）

| 测试层级 | 执行位置 |
|---|---|
| 单元测试 | `ci.yml`（每次 PR/push，各语言 job） |
| 依赖安全扫描 / 镜像扫描 | `ci.yml`（`image-scan` job） |
| 集成测试（mock 交易所/真实 Testnet） | `cd-staging.yml`（部署后自动跑） |
| 回归测试套件 | `cd-staging.yml`（同上，固定场景用例集） |
| 手动验收 | 用户在 `staging` 环境通过看板/Bot 人工验证后，触发 `promote-production.yml` |

## 6. 与 `docs/standards/agentic-development-process.md` 的衔接

- Dev Agent 产出的 PR 触发 `ci.yml`；
- Review Agent（`code-review` 技能）在 PR 页面留下 finding，作为合并前的第二道关卡；
- Test Agent 补充的集成/回归测试脚本最终体现为 `scripts/run-integration-tests.sh` 的内容，在 `cd-staging.yml` 中被执行——即 Test Agent 的产出不是"临时跑一次"，而是沉淀为仓库里可重复执行的脚本。

---

*请 review 本文档。批次 0（`database-schema.md` + `deployment.md` + `ci-cd-and-environments.md`）review 通过后，建议立即初始化项目代码骨架（monorepo 目录、`proto/`、`db/migrations/` 初始迁移、`.github/workflows/`），随后进入批次 1（`market-data-gateway.md` + `account-gateway.md`）。*
