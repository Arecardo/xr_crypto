# Go 技术开发规范

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-STD-GO-001 |
| 版本 | v0.1.0 |
| 适用范围 | `trading-core`、`bot-service` 及未来所有 Go 子系统 |
| 上游文档 | [架构设计文档](../architecture/ARCHITECTURE.md)（ADR-001, 4.2, 4.4） |

本规范响应 SRS `NFR-MAINT-002`，与《Rust 技术开发规范》《C++ 技术开发规范》并列，是三份并行的语言级工程规范之一。未覆盖的细节默认遵循 [Effective Go](https://go.dev/doc/effective_go) 与 [Google Go Style Guide](https://google.github.io/styleguide/go/)。

## 1. 版本与工具链

- Go 版本：使用最新的稳定 Go 版本（`go.mod` 中显式声明，通过 `go.dev/dl` 跟踪安全更新，每季度评估升级）。
- 强制工具（CI 中执行，任一失败即阻断合并）：`gofmt`/`goimports`（格式化）、`golangci-lint`（含 `govet`、`staticcheck`、`errcheck`、`gosec`、`revive`）、`go vet`。
- 依赖管理：`go mod`，禁止 vendor 目录入库（除非离线构建强需求）；新增依赖需在 PR 描述中说明理由，`govulncheck` 作为 CI 步骤扫描已知漏洞（响应安全规范）。

## 2. 项目结构

遵循 [golang-standards/project-layout](https://github.com/golang-standards/project-layout) 的核心约定：

```
trading-core/
  cmd/trading-core/main.go        # 入口，仅做依赖装配（wiring），不含业务逻辑
  internal/
    account/                      # 见架构文档 4.2 模块清单，每个模块一个包
    sentiment/
    strategy/
    risk/
    oms/
    api/
    eventbus/
    audit/
  internal/platform/              # 跨模块基础设施：db、config、logger、nats client
  proto/                          # 生成的 pb.go（由 buf generate 产出，不手工编辑，见 ADR-008）
```

- `internal/` 下的包只能被本模块内引用，禁止其他服务（如未来拆分出的独立进程）直接 import `trading-core/internal/*`——若确需共享代码，提炼到顶层 `pkg/`（当前阶段应尽量避免，优先保持模块边界清晰而非过早抽象）。
- 模块间调用一律通过 Go interface（在消费方包中定义 interface，而非在实现方包中定义后到处传递具体类型），便于测试时替换为 mock/fake。

## 3. 错误处理

- 使用标准库 `errors.Is`/`errors.As` + `fmt.Errorf("...: %w", err)` 做错误包装，禁止吞掉错误（`if err != nil { return }` 不加处理是禁止的模式，`golangci-lint` 的 `errcheck` 强制检查）。
- 领域错误（如"风控拒绝""余额不足""交易所限流"）定义为 `internal/<module>` 包内的哨兵错误变量或自定义错误类型，供上层用 `errors.Is`/`errors.As` 判断分支，而不是解析错误字符串。
- 涉及资金操作的路径（`internal/oms`、`internal/risk`）中，任何未预期的错误都必须导致该次操作**中止并告警**，不允许"忽略错误继续执行"的降级路径（宁可跳过一次信号评估，也不允许在错误状态下下单）。

## 4. 日志

- 统一使用 `zap`（`SugaredLogger` 仅用于开发调试，生产路径用结构化 `Logger`），日志格式为 JSON，字段至少含 `timestamp`, `service`, `level`, `trace_id`。
- `trace_id` 在信号产生时生成（如 `signal_id` 本身即可复用），沿 `Signal → RiskDecision → Order` 全链路透传，写日志与写 DB 记录都带上，便于按一次交易决策做全链路检索。
- **严禁**记录：API Secret 明文、Telegram Bot Token、Claude API Key、完整的交易所响应体中可能包含的敏感字段。日志中的密钥字段必须先过 `internal/platform/secretmask` 处理。

## 5. 并发与调度

- 定时任务（策略小时级评估、账户轮询、情绪拉取）使用 `robfig/cron`，每个任务的执行必须有超时控制（`context.WithTimeout`），避免单次任务挂起影响后续调度。
- 涉及计数器类风控状态（如"当日已开仓笔数"）必须通过数据库事务（`SELECT ... FOR UPDATE` 或乐观锁 + 重试）保证原子性，不使用进程内内存变量做跨请求计数（进程重启会丢状态，且未来可能拆分多进程）。
- 避免裸 `go func()` 不管理生命周期；所有后台 goroutine 通过 `errgroup` 或自建的 supervisor 管理，服务优雅退出（`SIGTERM`）时必须等待正在进行的下单/风控事务完成或明确超时终止。

## 6. 测试规范（响应 NFR-TEST-001/002）

- 单元测试：`testing` + `testify/assert`、`testify/require`；表驱动测试是默认风格。核心目标：`internal/risk` 的每条规则（AC-3 频率限制、资金上限、熔断、红线判定）、`internal/oms` 的订单状态机、`internal/strategy` 的信号规则解释器，覆盖率目标 ≥ 80%（CI 中用 `go test -cover` 度量并在 PR 中展示）。
- 集成测试：使用 `testcontainers-go` 启动真实 PostgreSQL+TimescaleDB 做仓储层测试；用 `httptest`/自建 mock WebSocket server 模拟交易所响应测试 `ExchangeAdapter` 实现，覆盖限流、超时、断线等异常路径。
- 所有涉及金额/仓位计算使用 `decimal`（如 `shopspring/decimal`）而非 `float64`，测试用例需覆盖精度边界（避免浮点误差导致风控判断错误）。
- 遵循 TDD：新增/修改 `internal/risk`、`internal/oms` 的行为前，先写失败的测试用例，再实现使其通过。

## 7. API 与鉴权

- REST/WebSocket（面向 `frontend`）与 gRPC（面向 `bot-service`/`quant-core`）分离：`internal/api` 内部按 `httpapi` 与 `grpcapi` 子包组织。
- 所有会修改状态的 API（模式切换、策略启停、紧急停止）必须记录到 `internal/audit`，且是 `internal/risk`/`internal/oms` 已有校验逻辑的唯一调用入口（不允许 HTTP handler 里重新实现一遍校验逻辑，见 NFR-SEC-004）。

## 8. Commit / PR 规范

- Commit message 遵循 [Conventional Commits](https://www.conventionalcommits.org/)（`feat:`/`fix:`/`docs:`/`refactor:`/`test:` 等前缀）。
- PR 描述需注明涉及的 SRS 需求编号（`FR-xxx`/`NFR-xxx`）与架构文档章节，便于追溯（响应文档驱动的追溯性要求）。
- PR 合并前必须通过 CI（lint + 单元测试 + 集成测试）与至少一次独立 Review（见 `docs/standards/agentic-development-process.md`）。
