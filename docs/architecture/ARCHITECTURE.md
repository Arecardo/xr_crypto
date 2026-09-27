# 加密货币量化交易系统 — 架构设计文档 (ARCHITECTURE)

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-ARCH-001 |
| 版本 | v1.0.0 |
| 状态 | **已确认基线 (Baselined)** |
| 上游文档 | [需求规格说明书 SRS v0.4.0](../requirements/SRS.md) |
| 下游文档 | [详细设计文档](../design/README.md)（待创建） |
| 最近更新 | 2026-09-27 |

> 变更记录
>
> | 版本 | 日期 | 说明 |
> |---|---|---|
> | v0.1.0-draft | 2026-09-26 | 初稿，待用户 review |
> | v0.2.0-draft | 2026-09-27 | 响应用户 11 项反馈：ADR-003 改为 NATS JetStream；新增 ADR-007（AI 参与策略挖掘/信号生成的原则）、ADR-008（proto 契约管理）；quant-core 重试/熔断设计；OMS 内置撮合模拟器降级 P2；预留 Prometheus 指标端点；新增环境隔离/CI-CD/备份/限流设计 |
> | v1.0.0 | 2026-09-27 | 用户完成最终 review，无遗留意见：新增 NTP 时钟同步设计、告警分级（P0/P1/P2）、合约规格变更监控的未来扩展说明；C++ 依赖管理最终确定为 vcpkg。**文档基线阶段（M0）完成，转为正式基线**，下一步进入详细设计文档与代码骨架阶段 |

---

## 1. 文档目的与阅读方法

本文档基于 [SRS v0.4.0](../requirements/SRS.md) 展开系统架构设计，回答"如何满足需求"：系统分几个部署单元、每个单元用什么语言实现、单元之间如何通信、数据如何存储、如何保证安全与可观测性。

阅读约定：

- 每个设计决策尽量标注其满足的需求编号（`FR-xxx` / `AC-xxx` / `NFR-xxx`），便于追溯。
- 重大取舍以 **ADR（架构决策记录）** 的形式单独列出，说明背景、选项、结论与理由，避免后续"为什么这么设计"无据可查。
- 本文档产出后，下一步是按第 15 章清单拆分《详细设计文档》，每个部署单元/模块一份。

---

## 2. 架构总览

### 2.1 系统上下文（Context）

```mermaid
graph LR
    User((用户 / 操作员))
    TG[Telegram]
    Exch1[Bybit API]
    Exch2[OKX API]
    Exch3[Binance API<br/>P1]
    FGI[Alternative.me<br/>Fear&Greed API]
    LLM[Claude API<br/>AI 助手引擎]

    User -->|浏览器,本机/局域网| Sys[加密货币量化交易系统]
    User -->|Telegram App| TG
    TG <--> Sys
    Sys <--> Exch1
    Sys <--> Exch2
    Sys -.P1.-> Exch3
    Sys --> FGI
    Sys --> LLM
```

系统对外边界：交易所 REST/WebSocket API（行情、账户、下单）、免费公开情绪数据 API、Telegram Bot API、Claude API（AI 助手）。系统**不**对公网暴露 Web 看板（见 ADR-006）。

### 2.2 部署单元（Container）总览

```mermaid
graph TB
    subgraph Host["单机部署（本地机器，Docker Compose，见 AC-13）"]
        MD["md-gateway (Rust)<br/>行情/资金费率/OI 网关"]
        TC["trading-core (Go)<br/>账户/情绪/策略/风控/执行/看板API"]
        QC["quant-core (C++)<br/>指标计算 + 回测引擎"]
        BOT["bot-service (Go)<br/>Telegram Bot + AI 助手"]
        FE["frontend<br/>静态 SPA（Nginx）"]
        NATS["NATS + JetStream<br/>持久化事件总线"]
        PG[("PostgreSQL + TimescaleDB")]
    end

    MD -- "写入行情/资金费率" --> PG
    MD -- "发布行情事件" --> NATS
    NATS -- "订阅(可断线重放)" --> TC
    NATS -- "订阅(告警事件)" --> BOT
    TC -- gRPC(UDS) 指标/回测请求 --> QC
    QC -- 读历史行情 --> PG
    TC -- 读写业务数据 --> PG
    TC -- 发布告警事件 --> NATS
    TC -- gRPC 内部API(操作/查询) --> BOT
    FE -- REST/WebSocket --> TC
    BOT -- Telegram Bot API --> Internet1[Telegram]
    BOT -- HTTPS --> Internet2[Claude API]
    TC -- REST --> Internet3["Bybit / OKX / (Binance)"]
```

五个部署单元 + NATS 事件总线 + 一个数据库，均以 Docker Compose 编排在同一台主机（见第 8 章）。

---

## 3. 架构决策记录（ADR）

### ADR-001：Go 侧采用"模块化单体"而非多个微服务

- **背景**：账户管理、情绪分析、策略引擎、风控、执行（OMS）、看板 API 在 SRS 中是 6 个独立模块，直觉上可拆成 6 个微服务。
- **决策**：这 6 个模块合并为**一个 Go 进程 `trading-core`**，内部以清晰的包边界（`internal/account`、`internal/sentiment`、`internal/strategy`、`internal/risk`、`internal/oms`、`internal/api`）隔离，模块间通过 Go interface 调用，关键中间状态（信号、风控决策、订单、持仓）落库 PostgreSQL 保证可审计（对应 FR-STRAT-003/006、FR-RISK-004）。
- **理由**：系统面向单用户、单机部署、1000 USDT 规模（NFR-COST-001 要求控制成本与复杂度）。拆成多个微服务会引入分布式状态一致性问题（例如"每日最大开仓笔数"若分散在两个进程中维护计数器，需要额外的分布式锁/协调），而合并为一个进程后，风控计数器只需一个本地事务即可保证原子性。策略与执行的"解耦"（FR-STRAT-003）通过代码级接口 + 持久化中间状态实现，而非强制要求物理进程隔离。
- **后果**：若未来需要独立扩展/独立重启某个模块（如 OMS 需要比策略引擎更高的可用性保证），可以按包边界低成本拆分为独立进程，因为对外接口已经是清晰的 interface。

### ADR-002：C++ `quant-core` 作为常驻 gRPC 服务，被"实盘评估"与"回测"共用同一套指标/撮合数值核心

- **背景**：AC-11 要求 C++ 承担"回测引擎与数值计算密集型模块"。同时存在一个常见的量化系统风险：如果指标计算/撮合模拟在实盘路径（Go）和回测路径各实现一遍，两者容易出现数值差异（如浮点误差、指标窗口对齐方式不同），导致"回测通过、实盘表现不一致"且难以排查。
- **决策**：将**技术指标计算库**（MA/EMA/RSI/ATR 等）与**事件驱动的撮合/成本模拟器**（手续费、滑点、资金费率结算）都实现在 C++ `quant-core` 中，通过本地 gRPC（Unix Domain Socket，进程间零网络开销）暴露给 `trading-core`。`trading-core` 的策略引擎在**小时级实盘信号评估**时调用 `quant-core` 计算指标；**回测**时同样调用 `quant-core`（一次性传入整段历史数据，由 C++ 内部循环执行撮合模拟，避免逐 K 线 RPC 往返的性能损耗），策略的高层判断规则（阈值、多因子组合逻辑）以声明式配置描述，由 Go 侧统一解释执行——保证"信号判断逻辑"和"数值计算核心"都只有一份实现，从架构上消除实盘/回测不一致的风险类别。
- **理由**：这是本项目中 C++ 的数值计算职责最有意义的落点，即便当前数据量（2 个标的、小时级）本身并不需要 C++ 级别的性能，选择常驻服务而非"一次性可执行文件"也是为了让实盘评估路径可以低延迟调用同一套数值代码，同时为 FR-BT-006（参数网格搜索）预留扩展到高性能计算的空间。
- **后果**：需要维护 Go↔C++ 的 gRPC/Protobuf 契约（详细设计文档中定义），增加了一定的跨语言接口维护成本，用 ADR 记录以便后续评估是否值得。

### ADR-003（v0.2.0 修订）：进程间实时事件分发采用 NATS + JetStream（持久化消息队列），不使用 Kafka

- **背景**：v0.1.0 初稿曾提议用 PostgreSQL `LISTEN/NOTIFY` 做进程间事件通知，延迟上足够，但用户 review 指出：`LISTEN/NOTIFY` **不持久化**——订阅方（如 `bot-service`、看板 WebSocket 网关）短暂离线/重启期间发生的通知会直接丢失、无法重放，而行情事件、尤其是**告警事件**（风控拒绝、熔断触发）如果因为 `bot-service` 恰好重启而漏推送，是不可接受的；同时 Kafka（需要 ZooKeeper/KRaft、JVM、多分区运维）对单机个人项目而言过重。
- **决策**：改用 **NATS（启用 JetStream 持久化能力）** 作为内部事件总线：
  - `md-gateway` 将行情/资金费率/OI 更新发布到 JetStream Stream（如 `MARKET.candle.*`）；
  - `trading-core`、`bot-service` 以持久化 Consumer 身份订阅，支持 ack、断线重连后从上次消费位点续订，不丢事件；
  - 告警事件（`ops.alert_event`）同样经由 JetStream 发布，`bot-service` 短暂下线重启后仍能收到期间产生的告警（重放）。
  - PostgreSQL 始终是所有事件/状态的**最终真相来源**（先写表、再发布 JetStream，具体的"写表+发布"原子性方案——如 Outbox 模式——在详细设计文档中定），JetStream 只承担"实时分发 + 断线重放"，不作为唯一存储，数据不会因为 JetStream 数据丢失而不可恢复。
- **与 Redis Streams 的比较**：Redis Streams 同样支持持久化 + Consumer Group，若项目已有其他理由引入 Redis（如缓存）会更具协同效应；但本项目当前没有规划引入 Redis，而 NATS 是单一小体积二进制（~20MB）、原生提供 Go/Rust/C++ 客户端（`nats.go`、`async-nats`、`nats.c`），运维心智负担更低，因此选择 NATS。
- **理由**：在"持久化 + 轻量 + 多语言客户端友好"之间取得平衡，同时仍遵循 NFR-COST-001（避免引入 Kafka 级别的重型基础设施）。
- **后果**：Docker Compose 新增一个 `nats`（JetStream 模式）容器；`trading-core.internal/eventbus` 与 `md-gateway` 的发布/订阅封装改为 NATS 客户端，接口签名保持不变，替换对上层模块透明（这正是当初把 eventbus 设计为独立接口的原因）。

### ADR-004：时序数据与业务数据共用一个 PostgreSQL 实例（PostgreSQL + TimescaleDB），不单独引入时序数据库

- **决策**：使用 **TimescaleDB**（PostgreSQL 扩展）管理 K 线、资金费率、OI、情绪指标等时序数据（Hypertable），业务数据（账户、订单、策略、风控、审计）使用普通表，二者在同一 PostgreSQL 实例内。（对应已确认的 AC-12）
- **理由**：单机部署下只运维一个数据库实例，同时获得时序数据的自动分区（chunk）、压缩、保留策略能力；业务表与时序表可以用同一事务/同一套备份策略处理，避免跨库一致性问题。

### ADR-005：Telegram Bot + AI 助手独立为 `bot-service` 进程，但操作类指令必须回调 `trading-core` 的同一套风控入口

- **决策**：`bot-service`（Go）独立部署，通过内部 gRPC/HTTP API 调用 `trading-core`。所有状态变更类操作（策略启停、模式切换、紧急停止）必须走 `trading-core` 暴露的**同一个操作入口**（与看板 API 复用同一段代码路径），`bot-service` 自身不直接连接交易所或修改数据库。
- **理由**：隔离 Telegram Bot API / Claude API 的外部依赖抖动（限流、超时、Webhook 故障）不影响核心交易循环的稳定性；同时通过"唯一操作入口"从架构上保证 NFR-SEC-004（Bot 通道不能绕过风控）。

### ADR-006：Web 看板默认不对公网暴露，移动端访问统一走 Telegram Bot

- **决策**：`frontend` 与 `trading-core` 的 API 默认只绑定本机/局域网地址，不做公网反向代理、不做移动端适配（对应已确认的 FR-UI-009）。远程/移动场景的查询与操作通过 `bot-service`（Telegram）完成。
- **理由**：系统持有交易所 API Key 与资金操作权限，减少攻击面优先于随时随地访问 Web 看板的便利性；Telegram 已提供其官方 App 的加密传输与身份体系，复用它作为"移动端"性价比更高，避免自建移动端认证体系。

### ADR-007（v0.2.0 新增）：AI Agent 参与策略挖掘与信号生成——只做"受管策略提供方"，不做特权组件

- **背景**：用户希望在策略阶段引入 AI Agent 做策略挖掘、辅助信号生成（SRS FR-AISTRAT-001~005）。这类设计常见的风险是让 LLM 直接输出可执行交易指令或直接修改风控参数，一旦模型幻觉或被提示注入攻击，可能直接导致资金损失且难以追责。
- **决策**：
  1. AI 只能以两种身份参与：①**离线策略挖掘工具**（不在实时交易关键路径上，产出声明式策略配置供人工评审后手动启用）；②`internal/strategy` 中的一个**受管策略实现**（`ai-advisory-strategy`），与其他人工策略一样产出 `Signal`，经过完全相同的 `internal/risk` 校验与 FR-BT-005 红线检验，**没有任何旁路特权**。
  2. AI 生成的每个 `Signal` 必须把推理依据（引用的数据、关键 Prompt 摘要、模型原始输出）持久化到 `signal.details` JSON 字段，弥补 LLM 决策不可逆推的问题（FR-AISTRAT-004）。
  3. 由于 LLM 输出不完全可复现，`internal/risk` 对 `strategy.kind = 'ai_advisory'` 类型的策略采用**不同于**规则型策略的准入路径：不能仅凭一次回测通过就允许实盘，必须叠加更长的模拟盘观察期（FR-AISTRAT-005），在 `internal/risk` 内按 `strategy.kind` 分支处理。
  4. 离线策略挖掘**不作为新的常驻部署单元**，而是 `trading-core` 的一个离线子命令（如 `trading-core research mine-strategies`），复用已有的 PostgreSQL 历史数据与 Claude API 凭证，避免为一个非实时功能新增微服务（延续 ADR-001 的复杂度控制原则）。
- **理由**：与 6.10 模块中"Bot AI 助手不能绕过操作确认"（FR-BOT-004）保持同一套设计哲学——AI 的不确定性只允许它"提建议"，一切最终执行仍必须经过确定性、可审计的规则引擎（风控）。
- **后果**：AI 策略的传统回测数值参考意义有限（无法在回测时精确复现彼时的模型状态），FR-BT-005 系统红线需要为 `ai_advisory` 类型补充一套同样严格但形式不同的准入标准（模拟盘观察期为主），在详细设计阶段制定；此限制需要在看板/Bot 上明确告知用户，避免误以为 AI 策略的回测报告与规则型策略同等可信。

### ADR-008（v0.2.0 新增）：gRPC/Protobuf 契约管理——monorepo 内 `proto/` 目录 + buf，不使用独立仓库/submodule

- **背景**：`trading-core`（Go）与 `quant-core`（C++）之间通过 gRPC 通信，`.proto` 契约需要被两种语言消费并保持版本一致。用户建议参考业界常见做法，评估是否应将协议放到独立仓库、由 Go/C++ 各自 pin 特定 commit。
- **决策**：采用**方案 A（已采纳）**——`.proto` 文件放在主 monorepo 顶层 `proto/` 目录，用 [buf](https://buf.build) 做 lint 与 breaking-change 检测；Go/C++ 的桩代码在各自的构建流程中通过 `buf generate` **现生成**，不手工提交生成产物到仓库，也不使用独立仓库/git submodule。
- **对比过的方案**：

  | 方案 | 说明 | 取舍 |
  |---|---|---|
  | **A（采纳）** | monorepo 内 `proto/` + buf 现生成 | 版本天然与主仓库 commit 对齐，不存在"两个仓库版本不同步"的经典 submodule 陷阱；单人项目下操作成本最低 |
  | B（用户初始建议） | 独立 `xr-crypto-proto` 仓库 + git submodule，Go/C++ 各自 pin commit | 更贴近"多团队独立发布节奏"的场景，但为单人项目引入了 submodule 更新遗忘、双仓库 PR 协调等运维成本，当前规模用不上 |
  | C | 独立仓库 + Buf Schema Registry（BSR）托管、版本化发布 | 更工程化，但需要额外的 BSR 账号与网络依赖，超出当前单机/低成本定位（NFR-COST-001） |

- **理由**：项目当前只有一个开发者、两个消费 gRPC 契约的语言、单一部署环境，方案 A 用最少的移动部件换取"契约与代码版本自动一致"这一核心诉求；未来若项目规模扩大（多人协作、需要独立发布节奏），可平滑升级到方案 B/C，因为 `.proto` 文件本身的组织方式不需要改变，只是仓库边界的调整。
- **后果**：`trading-core` 与 `quant-core` 的 CI 流水线都需要一个"生成并校验 stub 是否为最新"的步骤（`buf generate` 后 `git diff --exit-code`），防止有人手改生成代码导致跨语言契约漂移。

---

## 4. 部署单元详细设计

### 4.1 `md-gateway`（Rust）—— 行情与衍生品数据网关

**满足需求**：FR-MKT-001~006, AC-1, AC-8/9。

职责：
- 对 Bybit、OKX（P1: Binance）建立 WebSocket 长连接，订阅 `BTCUSDT`/`ETHUSDT` 永续合约的：逐笔成交、K 线（1m/5m/15m/1h）、最优买卖价、资金费率、未平仓合约量。
- 提供 REST 历史回填能力：服务启动/断线重连后自动检测数据缺口并调用交易所 REST K 线接口补齐（FR-MKT-002）。
- 统一交易所差异（不同的 symbol 命名、K 线字段顺序、时间戳精度）为内部标准 schema，写入 TimescaleDB。
- 多数据源交叉校验：同一标的在 Bybit / OKX 的最新价偏离超过阈值（可配置，默认 0.5%）时触发 `AlertEvent`（FR-MKT-004）。
- 每次成功写入最新 tick/K 线后向 **NATS JetStream**（见 ADR-003）发布事件，供 `trading-core` 订阅用于看板实时推送与告警。
- **REST 调用限流保护**（NFR-OPS-002）：内置令牌桶限流器，按各交易所公布的速率限制（如 Bybit/OKX 的权重制）分配配额，触发限流阈值前主动退避，避免被交易所封禁。

内部结构（详细设计阶段细化）：`exchange_adapter` trait（`connect`/`subscribe`/`normalize`）+ 每个交易所一个实现模块 + `persistence` 模块（写 TimescaleDB）+ `reconciler` 模块（缺口检测与回填）+ `rate_limiter` 模块。

技术选型：`tokio`（异步运行时）、`tokio-tungstenite`（WebSocket）、`sqlx`（PostgreSQL 异步驱动，编译期 SQL 校验）、`async-nats`（NATS 客户端）、`serde`（序列化）。

### 4.2 `trading-core`（Go）—— 业务编排核心

**满足需求**：FR-ACC-\*, FR-SENT-\*, FR-STRAT-\*, FR-RISK-\*, FR-OMS-\*, FR-UI-\*（后端部分）, AC-2~7, AC-10, AC-11。

内部模块（同进程、包级隔离）：

| 模块 | 职责 | 关键接口/说明 |
|---|---|---|
| `internal/account` | 交易所账号 CRUD、凭证加密存储、余额/持仓/挂单轮询（默认 30s，AC-4）、REST 限流保护（NFR-OPS-002） | 统一接口 `ExchangeAdapter`（见第 12 章），实现 Bybit/OKX/(Binance) |
| `internal/sentiment` | 拉取 Fear&Greed Index，结合 `md-gateway` 已入库的资金费率/OI/多空持仓比计算衍生指标与综合情绪分数 | 定时任务（默认每小时），可插拔数据源接口（FR-SENT-004） |
| `internal/strategy` | 加载策略配置，小时级调度评估，调用 `quant-core` 取指标（含重试/熔断，见下方"quant-core 容错设计"），执行声明式规则，产出 `Signal` 并持久化；内置一个受管的 `ai-advisory-strategy` 实现（P2，见 ADR-007），与规则型策略走同一套评估→风控流程 | 策略配置：标的、周期、指标参数、阈值规则（YAML/JSON，存 Postgres），`strategy.kind ∈ {rule_based, ai_advisory}` |
| `internal/risk` | 校验 `Signal`：资金充足性、单标的仓位上限、每日开仓笔数上限（AC-3）、日内熔断、策略上线红线检查（FR-BT-005，`ai_advisory` 类型走差异化准入路径，见 ADR-007） | 纯函数式校验 + 基于 Postgres 事务的计数器，避免竞态 |
| `internal/oms` | 风控通过后的下单执行：限价 post-only 优先、超时（默认 5min）撤单回退（FR-OMS-001）、订单状态机、幂等去重（FR-OMS-004）、模拟盘对接交易所 Demo/Testnet（FR-OMS-003） | MVP 阶段**不**实现内置本地撮合模拟器（已降级 P2，见 SRS v0.3.0），模拟盘 100% 对接 Bybit Testnet / OKX Demo Trading |
| `internal/api` | 面向 `frontend` 的 REST + WebSocket API；面向 `bot-service` 的内部 gRPC API（唯一操作入口，见 ADR-005） | 鉴权：看板用简单的单用户 session；内部 gRPC 用 mTLS 或共享密钥（详细设计确定） |
| `internal/eventbus` | 封装 NATS JetStream 的发布订阅接口（见 ADR-003），供看板 WebSocket 推送、告警触发使用 | 对上层屏蔽底层实现（Publish/Subscribe/Ack），便于未来替换消息中间件而不影响调用方 |
| `internal/audit` | 记录账户变更、风控红线调整、模式切换等审计日志（AC-6, FR-ACC-007, FR-BT-005） | 只追加（append-only）表 |

技术选型：`chi`/`gin`（HTTP）、`gorilla/websocket`、`grpc-go`、`pgx`（PostgreSQL 驱动）、`robfig/cron`（调度）、`nats.go`（NATS 客户端）、`golang-jwt` 或自定义 session（看板鉴权）。

**`quant-core` 调用容错设计**（响应用户反馈第 10 项）：`internal/strategy` 调用 `quant-core.ComputeIndicators` 失败（超时/连接拒绝）时，按**指数退避重试 3 次**（默认 1s/2s/4s，可配置）；若全部重试仍失败，则：① **跳过本次小时级评估**（不使用过期指标数据强行计算信号，避免产生基于陈旧数据的错误信号）；② 触发**最高级别（P0/紧急）告警**，通过 `internal/eventbus` 发布并由 `bot-service` 立即推送 Telegram，要求人工介入排查 `quant-core` 故障；③ **不自动触发平仓或全局熔断**——`quant-core` 不可用只影响"新信号生成"，已有持仓的风险状态未变，自动平仓属于更激进的操作，不应在"指标计算服务故障"这一单一诱因下自动触发。若故障持续超过可配置时长（默认连续 3 个评估周期，即 3 小时），额外触发"策略引擎持续不可用"的独立告警等级，提示用户可能需要人工暂停策略。

### 4.3 `quant-core`（C++）—— 指标计算与回测引擎

**满足需求**：FR-BT-001~006（见 ADR-002 的设计理由）。

> **为什么指标需要自己算**（响应用户反馈第 4 项）：确认过 Bybit/OKX/Binance 的公开 API 只提供**原始数据**（K 线 OHLCV、逐笔成交、盘口、资金费率、OI），**不提供**计算好的技术指标（RSI/MACD/EMA/布林带等）作为可查询的 API 端点；交易所网页图表上看到的指标是 TradingView 图表库在**客户端**基于原始 K 线计算并渲染的，并非交易所侧的数据服务。因此指标计算必须由本系统自行实现，`quant-core` 的指标库职责成立且必要。

职责：
1. **指标库**：常用技术指标（MA/EMA/RSI/ATR/布林带等），基于 `md-gateway` 落地的原始 K 线自行计算，供实盘评估与回测共用。
2. **回测撮合模拟器**：事件驱动地重放历史 K 线 + 资金费率，按策略规则模拟开平仓，计入手续费（maker/taker 可配置）、滑点模型、资金费率结算，产出 `BacktestResult`（累计/年化收益率、最大回撤、夏普比率、胜率、盈亏比、交易笔数、平均持仓时长，FR-BT-003）。
3. **策略上线红线校验的数值部分**：计算 FR-BT-005 所需的量化指标（是否覆盖 ≥20% 回撤压力区间、最大回撤、夏普比率、年化收益率），供 `trading-core` 的 `internal/risk` 做红线判定。
4. **参数网格搜索**（FR-BT-006）：接受参数空间定义，内部并行执行多组回测（利用 C++ 多线程/线程池），返回结果矩阵。

对外接口：gRPC over Unix Domain Socket（`/var/run/quant-core.sock`），Protobuf 契约在详细设计文档中定义，主要 RPC：`ComputeIndicators`、`RunBacktest`、`RunParameterSweep`。

技术选型：C++20、CMake（构建系统）、**vcpkg**（依赖管理，已确定，不再是"CMake+vcpkg 或 conan 二选一"）、gRPC C++、Protobuf、`libpqxx`（读取 TimescaleDB 历史数据）、线程池（`std::thread`/`taskflow` 视详设阶段评估）。

### 4.4 `bot-service`（Go）—— Telegram Bot 与 AI 智能体助手

**满足需求**：FR-BOT-001~006, FR-SYS-001, NFR-SEC-004。

职责：
- 通过 Telegram Bot API（长轮询或 Webhook，视本机是否有公网可达地址，MVP 默认长轮询，无需公网/证书）接收用户消息。
- **鉴权**：仅响应配置中登记的 Chat ID（FR-BOT-005），其余一律拒绝并记录审计。
- **查询类指令**：直接调用 `trading-core` 的只读 API（余额、持仓、信号、盈亏、风控状态）。
- **操作类指令**：策略启停/模式切换/紧急停止，统一调用 `trading-core` `internal/api` 暴露的操作入口，附带二次确认流程（Telegram inline keyboard 确认按钮 + 操作码），确认后才真正提交（FR-BOT-002）。
- **AI 助手**：接收自然语言消息后，通过 **Claude API 的工具调用（tool use）机制**，将"查询账户""查询信号""解读回测报告"等封装为工具（Tool），由模型决定调用哪个工具获取真实数据后再回答（FR-BOT-003），避免模型凭空杜撰数据；若模型识别为操作意图，只能调用"发起操作确认"工具，不能直接执行（FR-BOT-004），确认步骤仍由用户在 Telegram 内完成。
- **主动告警**：`trading-core` 的关键事件（下单、风控拒绝、熔断、连接异常）通过内部事件（Postgres 表 `alert_event` + LISTEN/NOTIFY 或轮询）触发 `bot-service` 主动推送消息给用户。

技术选型：`go-telegram-bot-api` 或 `telebot`、Anthropic Go SDK（Claude API 调用）。

### 4.5 `frontend`（静态 SPA）

**满足需求**：FR-UI-001~008。

- 技术选型：React + TypeScript + Vite，图表使用 `lightweight-charts`（K 线/净值曲线）或详细设计阶段确定的替代方案，状态管理用 React Query（REST 轮询/缓存）+ 原生 WebSocket（实时推送）。
- 构建为静态资源，由 Nginx 容器托管，反向代理 `/api` 到 `trading-core`。
- 不做移动端专门适配（见 ADR-006 / FR-UI-009）。

### 4.6 未来扩展部署单元（P2，不纳入当前部署拓扑）

- **`contract-watcher`（Go，FR-SYS-004，M8）**：独立的轻量 Go 服务，定期检查 Bybit/OKX/Binance 的合约规格接口与官方公告（最小下单量、tick size、杠杆倍数等变更），发现变更时发布 P1 级告警。设计为独立进程而非塞进 `trading-core`，是因为它的职责（监控外部信息源）与核心交易循环完全解耦、故障域独立，即使该服务挂掉也不应影响下单链路；但当前优先级低于核心交易链路，MVP 阶段不实现，也不出现在第 8.1 节的 Docker Compose 拓扑中。

---

## 5. 关键数据流与时序

### 5.1 行情摄取与看板实时展示

```
Bybit/OKX WS --> md-gateway(normalize) --> TimescaleDB(写入)
                                        └--发布事件--> NATS JetStream --> trading-core.eventbus --> WebSocket --> frontend
```

### 5.2 小时级信号生成 → 风控 → 执行（核心交易闭环）

```
cron(每小时 :00:05) --> strategy 模块：拉取最新K线/情绪分数
                     --> gRPC quant-core.ComputeIndicators
                          --> 失败：重试3次(退避1/2/4s)
                               --> 仍失败：跳过本次评估 + 发布P0级告警 --> bot-service 推送，流程终止
                          --> 成功：继续
                     --> 按策略规则判定信号（规则型 或 ai-advisory，见ADR-007）--> 持久化 Signal
                     --> risk 模块校验（资金/仓位/频率AC-3/熔断/红线，ai_advisory走差异化准入）
                          --> 未通过：持久化 RiskDecision(rejected)+原因，流程终止
                          --> 通过：持久化 RiskDecision(approved)
                     --> oms 模块：按模式（模拟盘/实盘）下单
                          --> 模拟盘：Bybit Testnet / OKX Demo Trading
                          --> 实盘：限价 post-only，超时5min未成交则撤单回退策略重新评估
                     --> 订单状态持久化 --> 告警(如需要) --> bot-service 推送
```

### 5.3 回测流程

```
用户（看板或 Bot）发起回测请求 --> trading-core.internal/strategy
    --> gRPC quant-core.RunBacktest(策略规则+参数+历史区间)
    --> quant-core 读取 TimescaleDB 历史数据，事件驱动重放
    --> 返回 BacktestResult --> 持久化 --> 看板可视化 / FR-BT-005 红线判定
```

### 5.4 Telegram 操作指令（以"紧急停止"为例）

```
用户 Telegram 发送 /stop
  --> bot-service 鉴权 Chat ID --> 请求 trading-core.internal/api.RequestEmergencyStop()
  --> trading-core 生成一次性确认码，bot-service 展示确认按钮
  --> 用户确认 --> bot-service 调用 trading-core.internal/api.ConfirmEmergencyStop(code)
  --> trading-core: risk模块置为熔断状态 + oms模块对所有持仓下平仓单（超时转市价，见FR-OMS-001例外）
  --> 审计日志记录 --> 结果通过 bot-service 回复用户
```

---

## 6. 数据架构

### 6.1 Schema 分组（PostgreSQL + TimescaleDB，单实例）

| Schema | 内容 | 存储形态 |
|---|---|---|
| `market`（Hypertable） | `candle`、`funding_rate`、`open_interest`、`orderbook_snapshot`（如需要） | TimescaleDB Hypertable，按时间分区（chunk，默认 7 天），历史数据默认不过期（回测需要），近端数据可选压缩策略 |
| `sentiment`（Hypertable） | `sentiment_indicator`（原始）、`sentiment_score`（综合分数快照） | 同上，chunk 默认 1 天 |
| `trading`（业务表） | `exchange_account`、`instrument`、`strategy`、`signal`、`risk_decision`、`order`、`position` | 普通表，按需加索引（如 `signal(instrument_id, created_at)`） |
| `backtest`（业务表） | `backtest_run`、`backtest_result`、`parameter_sweep_result` | 普通表 |
| `ops`（运维表） | `audit_log`、`alert_event` | 普通表，append-only |

### 6.2 关键设计点

- `exchange_account.api_secret_encrypted`：使用 AES-256-GCM，密钥来自环境变量注入的 master key（不入库），满足 FR-ACC-002、AC-7。
- `signal` 表需存储决策依据的结构化 JSON（触发的指标值、情绪分数、规则命中详情），满足 FR-STRAT-006 的"可解释"要求。
- `risk_decision` 记录审批/拒绝及原因，供看板 FR-UI-007 直接查询展示。
- TimescaleDB 数据保留策略：`market`/`sentiment` schema 默认**不设自动删除**（回测与红线校验依赖至少 6 个月历史，FR-BT-005），仅对早期数据启用列压缩（`compress_after`）以控制磁盘占用；具体保留/压缩参数在详细设计文档中给出。

---

## 7. 安全架构

| 关注点 | 设计 |
|---|---|
| 交易所 API Key/Secret | 静态加密存储（见 6.2），日志/看板/Bot 一律掩码展示（FR-ACC-002, NFR-SEC-002） |
| 提现权限 | 架构层面不实现提现相关的任何 API 调用封装，即使误配置了具备提现权限的 Key，代码路径中也不存在可触达的提现调用（NFR-SEC-003） |
| 模拟盘/实盘隔离 | `exchange_account.mode` 字段驱动 `internal/oms` 选择执行路径；模式切换需二次确认 + 审计（AC-6） |
| Web 看板访问面 | 仅绑定 `127.0.0.1`/局域网网段，不做公网端口映射（ADR-006） |
| Telegram/AI 助手鉴权 | Chat ID 白名单（FR-BOT-005）；操作类指令统一走 `trading-core` 唯一入口，与看板复用同一风控代码路径（NFR-SEC-004） |
| 进程间通信 | 单机 Docker 内部网络，`quant-core` 用 Unix Domain Socket（不监听 TCP 端口）；跨容器 gRPC 走 Docker bridge 网络，MVP 阶段不加 TLS（同机可信边界），若未来跨机部署需补充 mTLS（对应 SRS NFR-SEC-001 的待定项） |
| Claude API Key / Telegram Bot Token | 通过环境变量/Docker secret 注入 `bot-service`，不写入代码库或日志 |

---

## 8. 部署架构

### 8.1 Docker Compose 拓扑（本地机器，AC-13）

```yaml
services:
  postgres:      # postgres + timescaledb 镜像
  nats:          # nats-server，启用 -js（JetStream）
  md-gateway:    # Rust 二进制镜像
  quant-core:    # C++ 二进制镜像，挂载 unix socket 卷
  trading-core:  # Go 二进制镜像，依赖 postgres, nats, quant-core
  bot-service:   # Go 二进制镜像，依赖 trading-core, nats
  frontend:      # Nginx 托管静态资源，反向代理 /api 到 trading-core
```

（完整 `docker-compose.yml` 在项目初始化时产出，此处仅列出拓扑关系；网络：所有服务共享一个 Docker bridge 网络，仅 `frontend` 的 80 端口映射到宿主机局域网地址，`postgres` 端口默认不对外映射。）

### 8.2 资源预估（单机，供选购/复用现有机器参考）

- CPU：4 核以内可满足（`quant-core` 回测/网格搜索为 CPU 密集但非常驻高负载）。
- 内存：建议 ≥ 4GB（PostgreSQL + 5 个服务 + TimescaleDB 索引缓存）。
- 磁盘：K 线等时序数据体量小（2 标的、小时/分钟级），预估前两年 < 5GB，预留 20GB+ 即可，长期视是否接入更细粒度行情再评估。

### 8.3 未来迁移云主机的解耦要求

- 所有服务通过环境变量配置数据库连接、密钥来源，不硬编码本机路径（除 `quant-core` 的 Unix Socket，需在迁移时确认目标环境支持）。
- 存储卷（PostgreSQL 数据目录）需可迁移（标准 Docker volume 或绑定目录），便于换机时整体迁移。

### 8.4 环境隔离：dev / staging / production（响应 NFR-INFRA-001）

同一台本地机器上通过**不同的 Docker Compose 工程名 + 独立 `.env` 文件 + 独立数据库/端口**隔离三套环境，而不是三台机器：

| 环境 | 用途 | 交易所凭证 | 数据库 | 触发方式 |
|---|---|---|---|---|
| `dev`（开发） | 本地开发调试，可用 mock 交易所/回放数据 | 无需真实凭证或使用交易所 Demo | 独立 Postgres 实例/schema（`xr_crypto_dev`） | 手动 `docker compose -p xr-dev up` |
| `staging`（测试） | CI/CD 自动部署后跑集成测试/回归测试 | Bybit Testnet / OKX Demo（AC-5, AC-8） | 独立实例（`xr_crypto_staging`），可定期清空重建 | GitHub Actions CD 自动部署（见下） |
| `production`（生产） | 用户日常使用，模拟盘/实盘二选一（AC-5/6） | 模拟盘：Demo/Testnet；实盘：真实 API Key（最小权限，AC-7） | 生产实例（`xr_crypto_prod`），纳入备份计划（见 8.5） | 人工在 `staging` 验证通过后手动确认升级 |

三套环境共享同一份代码与镜像构建产物，仅配置（`.env`、端口映射、数据库连接串）不同，避免"环境特有代码分支"。

### 8.5 备份与灾难恢复（响应 NFR-OPS-001）

- **备份策略**：PostgreSQL 每日全量 `pg_dump`（或 `pg_basebackup`）+ 持续 WAL 归档，备份文件保留至少 30 天，存放在与数据库不同的物理磁盘/外部存储（避免单点磁盘故障导致数据与备份同时丢失）。
- **恢复演练**：至少每季度做一次恢复演练（在 `dev` 环境用最近一份备份重建数据库并验证数据完整性），演练记录写入运维文档。
- **严重级别**：账户余额/持仓/订单等交易状态数据丢失按**最高严重级别事故**处理，优先级高于功能开发。

### 8.6 时钟同步（响应 NFR-OPS-003）

- 部署主机启用系统级 NTP 客户端（如 `chrony` 或 `systemd-timesyncd`），保证宿主机时钟本身是准的；容器默认继承宿主机时钟，不在容器内单独跑 NTP 客户端。
- `trading-core` 增加一个轻量定时检查（默认每小时，与策略评估同频率）：查询一个可信 NTP 服务器（或对比多个交易所行情时间戳的服务器时间）与本机时钟的偏差，超过阈值（默认 500ms，可配置）时触发 **P1 级告警**（见第 9 章告警分级）——因为小时级 K 线边界对齐、订单时间戳、审计日志排序都依赖准确的系统时钟，时钟漂移是容易被忽视但影响数据正确性的风险点。
- 该检查逻辑归属 `internal/platform`（Go），不新增独立部署单元。

---

## 9. 可观测性与运维

| 需求 | 设计 |
|---|---|
| NFR-OBS-001 结构化日志 | 各服务统一 JSON 日志格式（Go: `zap`；Rust: `tracing` + JSON subscriber；C++: `spdlog` JSON sink），字段至少含 `timestamp`, `service`, `level`, `trace_id`（贯穿 信号→风控→订单 的关联 ID） |
| NFR-OBS-002 预留 Prometheus/Grafana 接口 | 各服务从第一版起即暴露 `/metrics`（Prometheus exposition 格式）：Go 用 `prometheus/client_golang`，Rust 用 `metrics` + `metrics-exporter-prometheus`，C++ 用 `prometheus-cpp`。MVP 阶段**不部署** Prometheus/Grafana 容器（无人抓取该端点也不影响服务运行），未来只需新增 `prometheus` + `grafana` 两个容器并配置抓取目标即可接入，零代码改造 |
| NFR-SYS-002 基础监控指标 | 除 `/metrics` 外，关键业务指标（行情延迟、下单延迟、风控拒绝率）额外写入 `ops` schema 的轻量表，由看板直接查询展示（不依赖 Prometheus 也能看到基础监控） |
| NFR-REL-002 对账（Reconciliation） | `trading-core.internal/account` 每次轮询余额/持仓后与本地缓存比对，发现不一致（如本地记录有持仓但交易所无）写 `alert_event` 并推送 Telegram |
| 告警链路 | 各模块通过 `internal/eventbus` 发布到 NATS JetStream（`ops.alert_event` 同时落库） → `bot-service` 持久化订阅 → Telegram 推送（FR-SYS-001），断线重启不丢告警（见 ADR-003） |
| NFR-OPS-001 备份与灾难恢复 | 见第 8.5 节 |
| NFR-OPS-002 交易所限流保护 | 见第 4.1/4.2 节的 `rate_limiter` 设计 |
| NFR-OPS-003 时钟同步 | 见第 8.6 节 |

### 9.1 告警分级（响应 FR-SYS-001）

`ops.alert_event` 落库时打上严重级别标签，`bot-service` 据此决定 Telegram 推送方式（如 P0 用 `@everyone`/加急格式 + 无免打扰，P1/P2 走常规推送，可支持免打扰时段）：

| 级别 | 定义 | 示例事件 |
|---|---|---|
| **P0（最高，需立刻处理）** | 涉及资金/持仓安全或系统对市场"失明"的场景 | 对账不一致（本地持仓与交易所不符）、`quant-core` 连续多个周期不可用（4.2 节）、紧急停止已触发、交易所 API Key 疑似失效/权限异常 |
| **P1（重要，需关注）** | 影响单次操作但不代表系统性风险 | 行情源断线重连、多数据源价格偏离告警（FR-MKT-004）、订单超时撤单、时钟偏差超阈值（8.6 节）、未来的合约规格变更监控（FR-SYS-004） |
| **P2（一般提醒）** | 日常信息性通知 | 常规风控拒绝信号、策略参数变更、每日运行状态汇总 |

具体"事件类型 → 级别"的完整映射表在详细设计文档（`design/bot-ai-assistant.md`）中维护，新增告警事件时必须显式声明级别，不允许默认降级为 P2 以规避设计。

---

## 10. 测试架构与 CI/CD（响应 NFR-TEST-001/002、NFR-CICD-001、NFR-DEVPROC-001）

### 10.1 测试金字塔

按语言使用各自生态的标准工具，遵循 TDD（先写测试）：

| 层级 | Go (`trading-core`, `bot-service`) | Rust (`md-gateway`) | C++ (`quant-core`) |
|---|---|---|---|
| 单元测试 | `testing` + `testify`，表驱动测试；风控规则、订单状态机为重点覆盖对象 | `cargo test`，交易所报文解析/归一化逻辑用固定报文样本做快照测试 | GoogleTest；指标计算对照已知参考值（如与 TA-Lib 输出比对） |
| 集成测试 | `testcontainers-go` 拉起真实 PostgreSQL+TimescaleDB 做仓储层测试；用 mock 交易所 HTTP/WS server 测试 `ExchangeAdapter` 实现 | 用本地 mock WebSocket server 验证重连/心跳/缺口回填 | 用固定历史数据集验证回测撮合结果的确定性（同输入必须同输出，可重复） |
| 端到端 | Docker Compose（`staging` 环境）拉起全部服务 + mock/Testnet 交易所，跑通"信号→风控→模拟盘下单→订单状态"全链路 | — | — |
| 回归测试 | 维护一组固定场景用例（正常信号链路、风控拒绝、熔断触发、Bot 鉴权拒绝、`quant-core` 不可用降级等），每次部署到 `staging` 后自动重跑，防止已修复问题复现 | 同左，纳入同一回归套件 | 同左 |
| 关键不变式测试 | 每日开仓笔数上限（AC-3）、资金上限、熔断触发后拒绝新信号等风控规则边界用例必须逐条覆盖，一条 FR/NFR 对应至少一条测试 | 行情断线重连后数据无缺口 | 回测结果与"实盘同一套指标计算"数值一致性测试（防止 ADR-002 的风险重新出现） |
| **未来函数测试**（NFR-TEST-002） | — | — | 专项测试：用"故意在历史某时点提前暴露未来数据"的畸形测试集，断言回测结果必须检测/拒绝而非静默使用，防范 look-ahead bias（量化系统最容易产生且最难察觉的一类 bug） |

### 10.2 环境晋升流水线（结合第 8.4 节环境隔离）

```
本地开发(dev, 手动) --PR--> main 分支
   --> GitHub Actions CI：按 Go/Rust/C++ 矩阵跑 lint + 单元测试（PR 合并前必须全绿）
   --> 合并后 CD：构建镜像 --> 部署到 staging 环境（Bybit Testnet/OKX Demo）
   --> 自动执行集成测试 + 回归测试套件
   --> 人工 review 测试报告，确认后手动触发 production 环境配置升级（同一机器，仅切换 .env）
```

- 任何变更进入 `production` 前必须完整走过"单元测试 → 集成测试 → 回归测试"三层，且 `staging` 已用 Demo/Testnet 验证过，符合用户"测试环境先跑通"的要求。
- `production` 从模拟盘切换到实盘仍需 AC-6 的二次人工确认，与代码发布流程是两个独立的关卡。

### 10.3 代码托管与 GitHub Actions CI/CD（响应 NFR-CICD-001）

- 代码托管在远程 **GitHub 仓库**（monorepo，含 `proto/` 见 ADR-008）；仓库由用户在正式进入代码实现前自行创建（含命名、公开/私有、账号/组织归属），本阶段不由系统自动创建。`main` 分支受保护，禁止直接 push，只能通过 PR 合并。
- **CI workflow**：`push`/`pull_request` 触发，按语言矩阵（Go/Rust/C++）并行跑 `lint`（`golangci-lint`/`clippy`/`clang-tidy`）+ 单元测试 + `buf generate` 一致性校验（ADR-008）+ 依赖安全扫描（`govulncheck`/`cargo audit`/`vcpkg` 或 OWASP dependency-check，见《安全开发规范》）。
- **CD workflow**：`main` 分支合并后触发，构建各服务 Docker 镜像 → 通过 **self-hosted runner**（部署在用户本地机器上，因为部署目标是本地机器而非公有云，GitHub 托管的 runner 无法直接访问本机）拉取镜像并部署到 `staging` → 自动跑集成/回归测试 → 测试报告通知（Telegram）→ 人工确认后手动执行"升级 production"的 workflow（`workflow_dispatch` 手动触发，不自动化，作为面向资金安全的人工关卡）。
- 具体 workflow YAML 在项目代码骨架初始化阶段产出。

### 10.4 Agentic 开发流程（响应 NFR-DEVPROC-001）

开发与测试流程引入 AI Agent 分工，角色相互独立以形成有效的交叉检查：

| 角色 | 职责 | 承接方式（Claude Code 场景） |
|---|---|---|
| **Dev Agent** | 按详细设计文档 + TDD 实现功能：先写测试后写实现 | 主会话或 `general-purpose` 子 Agent，产出代码 + 单元测试 |
| **Review Agent** | 独立于 Dev Agent 的视角做代码审查（正确性、安全、简化、是否偏离详细设计） | 使用 `code-review` 技能（含正确性/简化/安全维度），不能是同一次实现过程中的"自我审查" |
| **Test Agent** | 执行/补充集成测试与回归测试，验证覆盖率是否达到 NFR-TEST-001/002 的要求，在 `staging` 环境验证端到端场景 | 独立子 Agent 或 CI 流水线中的自动化测试阶段 |

任何功能合并进 `main` 前必须完整走过这三个阶段，三个阶段的产出（测试结果、审查意见、覆盖率报告）需要留痕（PR 描述/CI 日志），具体协作细节在 `docs/standards/agentic-development-process.md` 中定义。

---

## 11. 交易所接入抽象设计（响应 AC-10，指导详细设计文档）

为满足"新增交易所不修改策略/风控/看板代码"，定义两层适配接口：

```
// Go 侧（trading-core/internal/account, internal/oms）
type ExchangeAccountAdapter interface {
    GetBalance(ctx context.Context) (Balance, error)
    GetPositions(ctx context.Context) ([]Position, error)
    GetOpenOrders(ctx context.Context) ([]Order, error)
    PlaceOrder(ctx context.Context, req OrderRequest) (Order, error)
    CancelOrder(ctx context.Context, orderID string) error
}

// Rust 侧（md-gateway）
trait MarketDataAdapter {
    async fn connect(&mut self) -> Result<()>;
    async fn subscribe(&mut self, symbols: &[Symbol]) -> Result<()>;
    fn normalize(&self, raw: RawMessage) -> Result<NormalizedEvent>;
}
```

新增 Binance（FR-MKT-005, AC-9）时，只需分别在两侧新增一个实现（`binance_adapter`），并在配置中注册，不改动 `internal/strategy`、`internal/risk`、`quant-core`、`frontend` 的任何代码——这是详细设计文档需要验证的架构验收标准之一（对应里程碑 M6）。

---

## 12. 非功能需求满足性映射表

| NFR 编号 | 架构对应设计 |
|---|---|
| NFR-PERF-001 | NATS JetStream 实时推送（ADR-003）+ Rust 高性能行情网关 |
| NFR-PERF-002 | 策略引擎小时级调度 + `quant-core` 本地 gRPC（UDS，无网络往返）计算指标 + 重试/熔断兜底（4.2） |
| NFR-REL-001 | `md-gateway` 内建重连/心跳（4.1） |
| NFR-REL-002 | `internal/account` 对账机制（第 9 章） |
| NFR-SEC-001~003 | 第 7 章安全架构 |
| NFR-SEC-004 | ADR-005（Bot 操作复用唯一入口） |
| NFR-SEC-005 | 密钥轮换流程见《安全开发规范》`docs/standards/security-standard.md` |
| NFR-MAINT-001/002 | 第 11 章适配接口设计 + 各语言独立构建（第 10.3 章 CI） |
| NFR-MAINT-003 | ADR-008（proto 契约管理） |
| NFR-TEST-001 | 第 10.1 节测试金字塔 |
| NFR-TEST-002 | 第 10.1 节"未来函数测试" |
| NFR-OBS-001 | 第 9 章结构化日志设计 |
| NFR-OBS-002 | 第 9 章 Prometheus `/metrics` 预留设计 |
| NFR-OPS-001 | 第 8.5 节备份与灾难恢复 |
| NFR-OPS-002 | 第 4.1/4.2 节 `rate_limiter` 设计 |
| NFR-OPS-003 | 第 8.6 节时钟同步设计 |
| NFR-INFRA-001 | 第 8.4 节环境隔离 |
| NFR-CICD-001 | 第 10.2/10.3 节环境晋升流水线与 GitHub Actions |
| NFR-DEVPROC-001 | 第 10.4 节 Agentic 开发流程 |
| NFR-COST-001 | ADR-001/003/004（避免不必要的微服务/重型中间件），第 8.2 资源预估 |
| NFR-COMPLIANCE-001 | 模式切换二次确认（ADR-006 附近 + AC-6），看板风险提示（详细设计文档中定义具体文案位置） |

---

## 13. 风险与待决问题

### 13.1 已在 v0.2.0 中解决

1. ~~跨语言 gRPC 契约维护成本~~ —— 已由 ADR-008 明确管理方案（monorepo + buf）。
2. ~~`quant-core` 的失败降级策略未定~~ —— 已在第 4.2 节明确重试 3 次 + 跳过本次评估 + P0 告警的设计。
3. ~~内置撮合模拟器的滑点模型算法~~ —— 已决策降级为 P2，MVP 不实现，不再是 v0.2.0 阶段的待决问题。

### 13.2 仍待跟踪的风险

1. **AI 策略的回测可复现性有限**（ADR-007）：`ai_advisory` 类型策略依赖实时 LLM 调用，历史回测无法精确复现彼时的模型输出，其准入标准无法完全套用 FR-BT-005 的传统量化红线，需要在详细设计阶段制定"以模拟盘观察期为主"的补充标准，且要向用户清晰传达这一限制。
2. **NATS Outbox 一致性**（ADR-003）：`trading-core`/`md-gateway` 需要"先写 Postgres、再发布 JetStream"的原子性保证（Outbox 模式或等价机制），若实现不当可能出现写库成功但事件未发布的静默失配，需在详细设计文档中给出具体实现（如轮询 outbox 表 + 独立 publisher 协程）。
3. **Self-hosted GitHub Actions runner 的安全边界**：runner 运行在用户本地机器上并持有部署到 `staging`/`production` 的权限，需要遵循《安全开发规范》中关于 runner 隔离、密钥注入方式的规定，避免 CI 配置成为攻击面。
4. **Bybit/OKX Testnet 与实盘的行为差异**：Testnet 环境的行情深度、撮合延迟与实盘存在差异，FR-OMS-003 的模拟盘验证结果不能 100% 代表实盘表现，这是选择依赖 Demo/Testnet（而非自研本地撮合器）必须接受的已知局限，留待积累实盘/Demo 观察数据后重新评估（见 SRS FR-OMS-003）。
5. **SRS 遗留的 2 个细节项**（云主机候选、模拟盘观察期时长）在详细设计/运维文档阶段进一步细化（AI 助手模型选型已确认默认 Claude API）。

---

## 14. 下一步：详细设计文档拆分清单

1. `design/account-gateway.md` —— `internal/account` + `ExchangeAccountAdapter`（Bybit/OKX 具体实现细节、字段映射表）
2. `design/market-data-gateway.md` —— `md-gateway` 内部结构、断线重连状态机、缺口检测算法
3. `design/sentiment-engine.md` —— 综合情绪分数计算公式与权重配置
4. `design/strategy-engine.md` —— 策略配置 schema、规则 DSL、示例策略
5. `design/risk-engine.md` —— 风控规则清单、红线判定算法、熔断状态机
6. `design/oms.md` —— 订单状态机、幂等设计、模拟撮合滑点模型
7. `design/quant-core.md` —— gRPC 契约（Protobuf 定义）、指标算法清单、回测撮合引擎设计
8. `design/dashboard-api.md` —— REST/WebSocket 接口清单
9. `design/bot-ai-assistant.md` —— Telegram 指令清单、Claude API 工具（Tool）定义、二次确认流程详设
10. `design/database-schema.md` —— 完整 DDL、索引、TimescaleDB 策略、迁移工具选型（如 `golang-migrate`）
11. `design/deployment.md` —— 完整 `docker-compose.yml`（含 NATS）、环境变量清单、密钥管理操作手册、dev/staging/production 配置差异
12. `design/ai-strategy-lab.md` —— AI 策略挖掘离线工作流、`ai-advisory-strategy` 的 Prompt/工具设计、`strategy.kind` 差异化风控准入细则
13. `design/ci-cd-and-environments.md` —— GitHub Actions workflow 定义、self-hosted runner 配置、环境晋升流水线细则

`docs/standards/` 下的工程规范文档（Go/Rust/C++/安全/Agentic 开发流程）已随本文档一并完成并通过 review。

---

*本文档（v1.0.0）与 `docs/standards/` 工程规范文档已通过用户最终 review，文档基线阶段（M0）完成。下一步：按第 14 章清单编写各详细设计文档，并初始化项目代码骨架（多语言 monorepo 结构、`proto/` 目录、CI 配置、TDD 测试框架脚手架）；GitHub 远程仓库由用户在进入代码实现前自行创建。*
