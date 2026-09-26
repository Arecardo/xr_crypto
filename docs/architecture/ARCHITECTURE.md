# 加密货币量化交易系统 — 架构设计文档 (ARCHITECTURE)

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-ARCH-001 |
| 版本 | v0.1.0-draft |
| 状态 | 待评审 (Draft / Pending Review) |
| 上游文档 | [需求规格说明书 SRS v0.2.0](../requirements/SRS.md) |
| 下游文档 | [详细设计文档](../design/README.md)（待创建） |
| 最近更新 | 2026-09-26 |

> 变更记录
>
> | 版本 | 日期 | 说明 |
> |---|---|---|
> | v0.1.0-draft | 2026-09-26 | 初稿，待用户 review |

---

## 1. 文档目的与阅读方法

本文档基于 [SRS v0.2.0](../requirements/SRS.md) 展开系统架构设计，回答"如何满足需求"：系统分几个部署单元、每个单元用什么语言实现、单元之间如何通信、数据如何存储、如何保证安全与可观测性。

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
        PG[("PostgreSQL + TimescaleDB")]
    end

    MD -- "共享 Postgres 写入行情/资金费率" --> PG
    MD -- "LISTEN/NOTIFY 推送新行情" --> TC
    TC -- gRPC(UDS) 指标/回测请求 --> QC
    QC -- 读历史行情 --> PG
    TC -- 读写业务数据 --> PG
    TC -- gRPC 内部API(操作/查询) --> BOT
    FE -- REST/WebSocket --> TC
    BOT -- Telegram Bot API --> Internet1[Telegram]
    BOT -- HTTPS --> Internet2[Claude API]
    TC -- REST --> Internet3["Bybit / OKX / (Binance)"]
```

五个部署单元 + 一个数据库，均以 Docker Compose 编排在同一台主机（见第 9 章）。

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

### ADR-003：进程间实时事件分发使用 PostgreSQL `LISTEN/NOTIFY`，不引入独立消息中间件

- **背景**：`md-gateway`（Rust）产生的最新行情需要让 `trading-core`（Go，用于看板 WebSocket 推送）及时感知；策略引擎的小时级评估则不需要实时推送（定时查询即可）。
- **决策**：MVP 阶段使用 PostgreSQL 原生的 `LISTEN/NOTIFY` 机制做进程间事件通知，不引入 NATS/Kafka/Redis 等独立消息中间件。
- **理由**：满足 NFR-PERF-001（<2s 端到端延迟）綽绰有余；系统已经强依赖 PostgreSQL，复用同一组件可减少一个需要运维（备份、监控、升级）的独立中间件，符合 NFR-COST-001 与单机部署的定位（AC-13）。
- **后果**：若未来标的数量、推送频率显著增长（如接入更多交易对或亚秒级推送需求），`LISTEN/NOTIFY` 的吞吐/扇出能力有限，届时需评估引入 Redis Pub/Sub 或 NATS——由于 `trading-core` 内部已将"事件发布/订阅"封装为独立接口（`internal/eventbus`），替换实现对上层模块透明。

### ADR-004：时序数据与业务数据共用一个 PostgreSQL 实例（PostgreSQL + TimescaleDB），不单独引入时序数据库

- **决策**：使用 **TimescaleDB**（PostgreSQL 扩展）管理 K 线、资金费率、OI、情绪指标等时序数据（Hypertable），业务数据（账户、订单、策略、风控、审计）使用普通表，二者在同一 PostgreSQL 实例内。（对应已确认的 AC-12）
- **理由**：单机部署下只运维一个数据库实例，同时获得时序数据的自动分区（chunk）、压缩、保留策略能力；业务表与时序表可以用同一事务/同一套备份策略处理，避免跨库一致性问题。

### ADR-005：Telegram Bot + AI 助手独立为 `bot-service` 进程，但操作类指令必须回调 `trading-core` 的同一套风控入口

- **决策**：`bot-service`（Go）独立部署，通过内部 gRPC/HTTP API 调用 `trading-core`。所有状态变更类操作（策略启停、模式切换、紧急停止）必须走 `trading-core` 暴露的**同一个操作入口**（与看板 API 复用同一段代码路径），`bot-service` 自身不直接连接交易所或修改数据库。
- **理由**：隔离 Telegram Bot API / Claude API 的外部依赖抖动（限流、超时、Webhook 故障）不影响核心交易循环的稳定性；同时通过"唯一操作入口"从架构上保证 NFR-SEC-004（Bot 通道不能绕过风控）。

### ADR-006：Web 看板默认不对公网暴露，移动端访问统一走 Telegram Bot

- **决策**：`frontend` 与 `trading-core` 的 API 默认只绑定本机/局域网地址，不做公网反向代理、不做移动端适配（对应已确认的 FR-UI-009）。远程/移动场景的查询与操作通过 `bot-service`（Telegram）完成。
- **理由**：系统持有交易所 API Key 与资金操作权限，减少攻击面优先于随时随地访问 Web 看板的便利性；Telegram 已提供其官方 App 的加密传输与身份体系，复用它作为"移动端"性价比更高，避免自建移动端认证体系。

---

## 4. 部署单元详细设计

### 4.1 `md-gateway`（Rust）—— 行情与衍生品数据网关

**满足需求**：FR-MKT-001~006, AC-1, AC-8/9。

职责：
- 对 Bybit、OKX（P1: Binance）建立 WebSocket 长连接，订阅 `BTCUSDT`/`ETHUSDT` 永续合约的：逐笔成交、K 线（1m/5m/15m/1h）、最优买卖价、资金费率、未平仓合约量。
- 提供 REST 历史回填能力：服务启动/断线重连后自动检测数据缺口并调用交易所 REST K 线接口补齐（FR-MKT-002）。
- 统一交易所差异（不同的 symbol 命名、K 线字段顺序、时间戳精度）为内部标准 schema，写入 TimescaleDB。
- 多数据源交叉校验：同一标的在 Bybit / OKX 的最新价偏离超过阈值（可配置，默认 0.5%）时触发 `AlertEvent`（FR-MKT-004）。
- 每次成功写入最新 tick/K 线后执行 `NOTIFY market_data_channel`，供 `trading-core` 消费用于看板实时推送。

内部结构（详细设计阶段细化）：`exchange_adapter` trait（`connect`/`subscribe`/`normalize`）+ 每个交易所一个实现模块 + `persistence` 模块（写 TimescaleDB）+ `reconciler` 模块（缺口检测与回填）。

技术选型：`tokio`（异步运行时）、`tokio-tungstenite`（WebSocket）、`sqlx`（PostgreSQL 异步驱动，编译期 SQL 校验）、`serde`（序列化）。

### 4.2 `trading-core`（Go）—— 业务编排核心

**满足需求**：FR-ACC-\*, FR-SENT-\*, FR-STRAT-\*, FR-RISK-\*, FR-OMS-\*, FR-UI-\*（后端部分）, AC-2~7, AC-10, AC-11。

内部模块（同进程、包级隔离）：

| 模块 | 职责 | 关键接口/说明 |
|---|---|---|
| `internal/account` | 交易所账号 CRUD、凭证加密存储、余额/持仓/挂单轮询（默认 30s，AC-4） | 统一接口 `ExchangeAdapter`（见第 12 章），实现 Bybit/OKX/(Binance) |
| `internal/sentiment` | 拉取 Fear&Greed Index，结合 `md-gateway` 已入库的资金费率/OI/多空持仓比计算衍生指标与综合情绪分数 | 定时任务（默认每小时），可插拔数据源接口（FR-SENT-004） |
| `internal/strategy` | 加载策略配置，小时级调度评估，调用 `quant-core` 取指标，执行声明式规则，产出 `Signal` 并持久化 | 策略配置：标的、周期、指标参数、阈值规则（YAML/JSON，存 Postgres） |
| `internal/risk` | 校验 `Signal`：资金充足性、单标的仓位上限、每日开仓笔数上限（AC-3）、日内熔断、策略上线红线检查（FR-BT-005） | 纯函数式校验 + 基于 Postgres 事务的计数器，避免竞态 |
| `internal/oms` | 风控通过后的下单执行：限价 post-only 优先、超时（默认 5min）撤单回退（FR-OMS-001）、订单状态机、幂等去重（FR-OMS-004）、模拟盘撮合（FR-OMS-003） | 模拟盘：优先对接交易所 Demo/Testnet，否则用内置模拟撮合器（读 `md-gateway` 实时价 + 滑点模型） |
| `internal/api` | 面向 `frontend` 的 REST + WebSocket API；面向 `bot-service` 的内部 gRPC API（唯一操作入口，见 ADR-005） | 鉴权：看板用简单的单用户 session；内部 gRPC 用 mTLS 或共享密钥（详细设计确定） |
| `internal/eventbus` | 封装 Postgres LISTEN/NOTIFY 的发布订阅接口（见 ADR-003），供看板 WebSocket 推送、告警触发使用 | 对上层屏蔽底层实现，便于未来替换为 NATS/Redis |
| `internal/audit` | 记录账户变更、风控红线调整、模式切换等审计日志（AC-6, FR-ACC-007, FR-BT-005） | 只追加（append-only）表 |

技术选型：`chi`/`gin`（HTTP）、`gorilla/websocket`、`grpc-go`、`pgx`（PostgreSQL 驱动）、`robfig/cron`（调度）、`golang-jwt` 或自定义 session（看板鉴权）。

### 4.3 `quant-core`（C++）—— 指标计算与回测引擎

**满足需求**：FR-BT-001~006（见 ADR-002 的设计理由）。

职责：
1. **指标库**：常用技术指标（MA/EMA/RSI/ATR/布林带等），供实盘评估与回测共用。
2. **回测撮合模拟器**：事件驱动地重放历史 K 线 + 资金费率，按策略规则模拟开平仓，计入手续费（maker/taker 可配置）、滑点模型、资金费率结算，产出 `BacktestResult`（累计/年化收益率、最大回撤、夏普比率、胜率、盈亏比、交易笔数、平均持仓时长，FR-BT-003）。
3. **策略上线红线校验的数值部分**：计算 FR-BT-005 所需的量化指标（是否覆盖 ≥20% 回撤压力区间、最大回撤、夏普比率、年化收益率），供 `trading-core` 的 `internal/risk` 做红线判定。
4. **参数网格搜索**（FR-BT-006）：接受参数空间定义，内部并行执行多组回测（利用 C++ 多线程/线程池），返回结果矩阵。

对外接口：gRPC over Unix Domain Socket（`/var/run/quant-core.sock`），Protobuf 契约在详细设计文档中定义，主要 RPC：`ComputeIndicators`、`RunBacktest`、`RunParameterSweep`。

技术选型：C++20、gRPC C++、Protobuf、`libpqxx`（读取 TimescaleDB 历史数据）、线程池（`std::thread`/`taskflow` 视详设阶段评估）。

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

---

## 5. 关键数据流与时序

### 5.1 行情摄取与看板实时展示

```
Bybit/OKX WS --> md-gateway(normalize) --> TimescaleDB(写入)
                                        └--NOTIFY--> trading-core.eventbus --> WebSocket --> frontend
```

### 5.2 小时级信号生成 → 风控 → 执行（核心交易闭环）

```
cron(每小时 :00:05) --> strategy 模块：拉取最新K线/情绪分数
                     --> gRPC quant-core.ComputeIndicators
                     --> 按策略规则判定信号 --> 持久化 Signal
                     --> risk 模块校验（资金/仓位/频率AC-3/熔断/红线）
                          --> 未通过：持久化 RiskDecision(rejected)+原因，流程终止
                          --> 通过：持久化 RiskDecision(approved)
                     --> oms 模块：按模式（模拟盘/实盘）下单
                          --> 模拟盘：Demo/Testnet 或内置撮合器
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
  md-gateway:    # Rust 二进制镜像
  quant-core:    # C++ 二进制镜像，挂载 unix socket 卷
  trading-core:  # Go 二进制镜像，依赖 postgres, quant-core
  bot-service:   # Go 二进制镜像，依赖 trading-core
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

---

## 9. 可观测性与运维

| 需求 | 设计 |
|---|---|
| NFR-OBS-001 结构化日志 | 各服务统一 JSON 日志格式（Go: `zap`；Rust: `tracing` + JSON subscriber；C++: `spdlog` JSON sink），字段至少含 `timestamp`, `service`, `level`, `trace_id`（贯穿 信号→风控→订单 的关联 ID） |
| NFR-SYS-002 基础监控指标 | 各服务暴露 `/healthz`；关键指标（行情延迟、下单延迟、风控拒绝率）写入 `ops` schema 的轻量表，由看板直接查询展示，MVP 不引入 Prometheus/Grafana（P1 可选增强，成本考虑 NFR-COST-001） |
| NFR-REL-002 对账（Reconciliation） | `trading-core.internal/account` 每次轮询余额/持仓后与本地缓存比对，发现不一致（如本地记录有持仓但交易所无）写 `alert_event` 并推送 Telegram |
| 告警链路 | 各模块写 `ops.alert_event` → `bot-service` 轮询/订阅该表 → Telegram 推送（FR-SYS-001） |

---

## 10. 测试架构（响应 NFR-TEST-001，细化留待测试策略文档）

采用测试金字塔，按语言使用各自生态的标准工具，遵循 TDD（先写测试）：

| 层级 | Go (`trading-core`, `bot-service`) | Rust (`md-gateway`) | C++ (`quant-core`) |
|---|---|---|---|
| 单元测试 | `testing` + `testify`，表驱动测试；风控规则、订单状态机为重点覆盖对象 | `cargo test`，交易所报文解析/归一化逻辑用固定报文样本做快照测试 | GoogleTest；指标计算对照已知参考值（如与 TA-Lib 输出比对） |
| 集成测试 | `testcontainers-go` 拉起真实 PostgreSQL+TimescaleDB 做仓储层测试；用 mock 交易所 HTTP/WS server 测试 `ExchangeAdapter` 实现 | 用本地 mock WebSocket server 验证重连/心跳/缺口回填 | 用固定历史数据集验证回测撮合结果的确定性（同输入必须同输出，可重复） |
| 端到端 | Docker Compose 拉起全部服务 + mock 交易所，跑通"信号→风控→模拟盘下单→订单状态"全链路 | — | — |
| 关键不变式测试 | 每日开仓笔数上限（AC-3）、资金上限、熔断触发后拒绝新信号 等风控规则的边界用例必须逐条覆盖，一条 FR/NFR 对应至少一条测试 | 行情断线重连后数据无缺口 | 回测结果与"实盘同一套指标计算"数值一致性测试（防止 ADR-002 的风险重新出现） |

CI：GitHub Actions（或等价工具）按语言矩阵跑 lint + test，PR 合并前必须全部通过（后续在项目仓库初始化时落地）。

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
| NFR-PERF-001 | LISTEN/NOTIFY 实时推送（ADR-003）+ Rust 高性能行情网关 |
| NFR-PERF-002 | 策略引擎小时级调度 + `quant-core` 本地 gRPC（UDS，无网络往返）计算指标 |
| NFR-REL-001 | `md-gateway` 内建重连/心跳（4.1） |
| NFR-REL-002 | `internal/account` 对账机制（第 9 章） |
| NFR-SEC-001~003 | 第 7 章安全架构 |
| NFR-MAINT-001/002 | 第 11 章适配接口设计 + 各语言独立构建（第 10 章 CI） |
| NFR-TEST-001 | 第 10 章测试架构 |
| NFR-OBS-001 | 第 9 章结构化日志设计 |
| NFR-COST-001 | ADR-001/003/004（避免不必要的微服务/中间件），第 8.2 资源预估 |
| NFR-COMPLIANCE-001 | 模式切换二次确认（ADR-006 附近 + AC-6），看板风险提示（详细设计文档中定义具体文案位置） |
| NFR-SEC-004 | ADR-005（Bot 操作复用唯一入口） |

---

## 13. 风险与待决问题

1. **跨语言 gRPC 契约维护成本**（ADR-002）：`trading-core` (Go) ↔ `quant-core` (C++) 的 Protobuf 契约变更需要双端同步升级，详细设计文档需明确契约版本管理方式（如是否引入 buf 做 schema 校验）。
2. **`quant-core` 的失败降级策略未定**：若 `quant-core` 进程崩溃/无响应，小时级策略评估是否跳过本次评估、还是阻塞重试，需要在详细设计文档中定义超时与降级行为，避免影响 NFR-PERF-002。
3. **模拟盘 Demo/Testnet 可用性差异**：Bybit/OKX 的 Testnet 环境行情深度、稳定性与实盘有差异，FR-OMS-003 的内置撮合模拟器作为兜底方案需要在详细设计文档中明确滑点模型的具体算法。
4. **SRS 遗留的 3 个细节项**（AI 助手模型选型已在本文档默认采用 Claude API、云主机候选、模拟盘观察期时长）在详细设计/运维文档阶段进一步细化。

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
11. `design/deployment.md` —— 完整 `docker-compose.yml`、环境变量清单、密钥管理操作手册

---

*请 review 本文档。确认后我将按第 14 章清单开始编写各详细设计文档，并同步初始化项目代码骨架（多语言 monorepo 结构、CI 配置、TDD 测试框架脚手架）。*
