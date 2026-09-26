# Rust 技术开发规范

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-STD-RUST-001 |
| 版本 | v0.1.0 |
| 适用范围 | `md-gateway` 及未来所有 Rust 子系统 |
| 上游文档 | [架构设计文档](../architecture/ARCHITECTURE.md)（4.1） |

本规范响应 SRS `NFR-MAINT-002`，与《Go 技术开发规范》《C++ 技术开发规范》并列。未覆盖细节默认遵循官方 [Rust API Guidelines](https://rust-lang.github.io/api-guidelines/) 与 [Rust Style Guide](https://doc.rust-lang.org/nightly/style-guide/)。

## 1. 版本与工具链

- 使用最新的 Rust stable 版本（`rust-toolchain.toml` 锁定，避免"本机能跑、CI 跑不了"的漂移）。
- 强制工具（CI 阻断项）：`cargo fmt --check`、`cargo clippy --all-targets --all-features -- -D warnings`（**warning 视为 error**）、`cargo test`、`cargo audit`（依赖漏洞扫描，响应安全规范）、`cargo deny`（许可证与依赖来源检查）。
- 依赖：`Cargo.lock` 入库（二进制项目，锁定可复现构建）；新增依赖需在 PR 中说明理由，优先选择维护活跃、无 `unsafe` 滥用历史的 crate。

## 2. 项目结构

```
md-gateway/
  src/
    main.rs                # 启动装配
    adapters/               # 每个交易所一个模块：bybit.rs / okx.rs / binance.rs（P1）
      mod.rs                # 定义 MarketDataAdapter trait（见架构文档第 12 章）
    normalize.rs            # 统一 schema 转换
    persistence.rs          # TimescaleDB 写入（sqlx）
    reconciler.rs           # 历史缺口检测与回填
    rate_limiter.rs         # 交易所 REST 限流保护（NFR-OPS-002）
    eventbus.rs             # NATS JetStream 发布封装（ADR-003）
    config.rs
  tests/                    # 集成测试（与 src 分离，走 cargo 约定）
```

- `adapters/` 下每个交易所实现同一个 `MarketDataAdapter` trait，新增交易所（如 Binance）只新增一个文件 + 注册，不修改其他模块（响应 AC-10）。

## 3. 错误处理

- 库/模块内部错误使用 `thiserror` 定义结构化错误类型（每类失败原因一个 variant：`ConnectionError`、`ParseError`、`RateLimited` 等），应用层入口（`main.rs`）用 `anyhow` 聚合与附加上下文。
- **禁止** `unwrap()`/`expect()` 用于处理外部输入（网络响应、交易所报文解析）——仅允许用于"逻辑上不可能失败"且有单元测试验证该不变式的场景，并附注释说明原因。
- WebSocket 断线、心跳超时、交易所返回错误码等都是**预期中的正常事件**，不应 panic，必须走重连/退避逻辑（见第 5 节）。

## 4. 异步与并发

- 统一使用 `tokio` 运行时；每个交易所连接是独立的 `tokio::spawn` 任务，任务 panic 不应导致整个进程退出（`tokio::spawn` 默认行为已隔离 panic，但需要在任务外层捕获并触发重启逻辑，而非静默丢失该连接）。
- 断线重连：指数退避（如 1s → 2s → 4s → ... 上限 60s），重连成功后立即触发 `reconciler` 检查数据缺口（响应 FR-MKT-002/004、NFR-REL-001）。
- 避免在异步任务中做阻塞 CPU 计算（如复杂的数值处理应交给 `quant-core`，`md-gateway` 只做归一化和落库，不做指标计算）。

## 5. 网络与限流

- 所有交易所 REST 调用经过 `rate_limiter` 模块（令牌桶实现），按各交易所公开的速率限制文档配置权重，主动退避优先于"被限流后再重试"。
- WebSocket 心跳按各交易所要求的周期发送，超过 N 个心跳周期无响应视为断线，主动重连而非被动等待底层 TCP 超时。

## 6. 数据与序列化

- 使用 `serde` + `serde_json` 处理交易所报文；反序列化到强类型结构体（禁止在业务逻辑中大量使用 `serde_json::Value` 动态取值，只在归一化的边界层短暂使用）。
- 价格/数量字段使用 `rust_decimal::Decimal`，禁止用 `f64` 表示金额（避免浮点精度问题传导到下游风控/回测计算）。
- 数据库访问使用 `sqlx`（编译期校验 SQL），迁移脚本与 Go 侧共用同一套迁移工具（`golang-migrate`，在详细设计文档中确定），避免两套迁移机制并存。

## 7. 测试规范（响应 NFR-TEST-001）

- 单元测试：报文解析/归一化逻辑使用**固定报文样本**做快照测试（真实交易所报文样本存放在 `tests/fixtures/`，覆盖正常、异常、边界字段缺失等场景）。
- 集成测试：本地起一个 mock WebSocket server（如用 `tokio-tungstenite` 自建）模拟断线、乱序、心跳超时，验证重连与缺口回填逻辑（对应架构文档第 10.1 节"行情断线重连后数据无缺口"用例）。
- 覆盖率目标 ≥ 80%（`cargo llvm-cov` 或等价工具在 CI 中度量）。

## 8. Commit / PR 规范

- 与 Go 规范一致：Conventional Commits 前缀；PR 描述注明涉及的 SRS 需求编号（`FR-MKT-*`/`NFR-*`）。
- `unsafe` 代码块（如有）必须单独说明必要性并在 PR 中重点标注，需要额外一轮审查。
