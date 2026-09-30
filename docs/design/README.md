# 详细设计文档索引

按 [架构设计文档 §14](../architecture/ARCHITECTURE.md#14-下一步详细设计文档拆分清单) 的清单，分批次编写，避免对远期 P2 功能过早做详细设计。

## 批次 0：地基（数据库 / 部署 / CI-CD）

| 文档 | 状态 |
|---|---|
| [database-schema.md](database-schema.md) | v0.1.0-draft，待 review |
| [deployment.md](deployment.md) | v0.1.0-draft，待 review |
| [ci-cd-and-environments.md](ci-cd-and-environments.md) | v0.1.0-draft，待 review |

## 批次 1：M1 数据与账户基座

| 文档 | 状态 |
|---|---|
| `market-data-gateway.md` | 未开始 |
| `account-gateway.md` | 未开始 |

## 批次 2：M2 情绪与策略 MVP

| 文档 | 状态 |
|---|---|
| `quant-core.md`（先定 gRPC/Protobuf 契约） | 未开始 |
| `sentiment-engine.md` | 未开始 |
| `strategy-engine.md` | 未开始 |

## 批次 3：M3 风控 + 模拟盘执行

| 文档 | 状态 |
|---|---|
| `risk-engine.md` | 未开始 |
| `oms.md` | 未开始 |

## 批次 4：M4 看板 + Bot/AI 助手

| 文档 | 状态 |
|---|---|
| `dashboard-api.md` | 未开始 |
| `bot-ai-assistant.md` | 未开始 |

## 暂缓（等对应里程碑临近再写）

- `ai-strategy-lab.md`（M7，P2）
- 合约规格监控 `contract-watcher` 详设（M8，P2，FR-SYS-004）

## 工作方式

写完一批 → 用户 review 确认 → 按 TDD 实现该批次对应代码 → 再开始下一批，而非一次性写完全部详设。
