# 项目文档索引

本项目遵循"文档驱动 + 测试驱动"的开发流程，所有实现均需先有对应文档与测试用例。

## 文档体系与产出顺序

1. **需求文档（SRS）** — [`requirements/SRS.md`](requirements/SRS.md)
   定义系统范围、功能/非功能需求（`FR-xxx` / `NFR-xxx` 编号），是所有下游文档与测试用例的唯一依据。当前状态：**v0.4.0 已确认基线**。
2. **架构设计文档（ARCHITECTURE）** — [`architecture/ARCHITECTURE.md`](architecture/ARCHITECTURE.md)
   基于 SRS 展开系统分层、服务拆分（Go/Rust/C++ 边界）、技术选型对比、数据库设计、部署拓扑。当前状态：**v1.0.0 已确认基线**。
3. **工程规范文档（Standards）** — [`standards/`](standards/)
   与架构文档并行的落地规范：[Go 开发规范](standards/go-development-standard.md)、[Rust 开发规范](standards/rust-development-standard.md)、[C++ 开发规范](standards/cpp-development-standard.md)、[安全开发规范](standards/security-standard.md)、[Agentic 开发流程规范](standards/agentic-development-process.md)。
4. **详细设计文档（Design Docs）** — [`design/`](design/README.md)
   按批次拆分（批次 0：数据库/部署/CI-CD；批次 1~4：账户网关、行情网关、情绪分析、策略引擎、风控、OMS、看板、Bot/AI 助手），每份文档需回链 SRS 中的需求编号，进度见 [design/README.md](design/README.md)。
5. **测试策略文档** — 待创建，定义单元/集成/端到端测试分层与 TDD 工作流。

## 追溯规则

- 需求编号格式：`FR-<模块缩写>-<序号>`（功能需求）、`NFR-<分类>-<序号>`（非功能需求）。
- 架构文档与详细设计文档中引用需求时必须标注编号，禁止引入无编号来源的"隐性需求"。
- 需求变更须先修改 SRS 并升版本号，再同步下游文档。

## 当前状态

| 文档 | 状态 |
|---|---|
| SRS v0.4.0 | 已确认基线 |
| 架构设计文档 v1.0.0 | **已确认基线** |
| 工程规范文档（standards/*） | v0.1.0，已确认基线 |
| 详细设计文档 —— 批次 0（database-schema/deployment/ci-cd） | v0.1.0-draft，待 review |
| 详细设计文档 —— 批次 1~4 | 未开始 |

**M0（文档基线 + 工程基座）阶段已完成，代码已托管至 [github.com/Arecardo/xr_crypto](https://github.com/Arecardo/xr_crypto)。** 当前进度：详细设计批次 0 待 review，通过后初始化项目代码骨架并进入批次 1。
