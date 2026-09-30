# 详细设计文档 —— 数据库 Schema (database-schema)

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-DD-DB-001 |
| 版本 | v0.1.0-draft |
| 状态 | 待评审 (Draft / Pending Review) |
| 上游文档 | [架构设计文档 §6](../architecture/ARCHITECTURE.md#6-数据架构)（Schema 分组）、[SRS §8](../requirements/SRS.md)（核心数据实体） |
| 迁移工具 | [`golang-migrate`](https://github.com/golang-migrate/migrate)，SQL 迁移文件按 `NNNN_description.up.sql`/`.down.sql` 命名，存放于仓库 `db/migrations/` |
| 最近更新 | 2026-09-30 |

> 本文档给出可直接落地的 DDL。标注 **[设计假设]** 的地方是本文档新增的、SRS/架构文档未明确规定细节的设计决策，请在 review 时重点关注，必要时我会回写调整 SRS/架构文档。

---

## 1. Schema 总览

| Schema | 内容 | 对应架构文档 |
|---|---|---|
| `core` | 交易所、标的等参考/维度数据（低频变更） | 新增，架构文档 6.1 节的 `Exchange`/`Instrument` 从 `trading` 拆出，避免 `market`/`sentiment`/`trading`/`backtest` 都要各自 FK 到一个业务重的 schema |
| `market`（Hypertable） | K 线、资金费率、OI | 架构文档 6.1 |
| `sentiment`（Hypertable） | 情绪原始指标、综合分数 | 架构文档 6.1 |
| `trading`（业务表） | 账号、策略、信号、风控、订单、持仓 | 架构文档 6.1 |
| `backtest`（业务表） | 回测任务与结果 | 架构文档 6.1 |
| `ops`（运维表） | 审计日志、告警事件、系统指标 | 架构文档 6.1、9.1 |

**[设计假设 #1]** 将 `Exchange`/`Instrument` 独立为 `core` schema：架构文档原先把它们放在 `trading` schema，但 `market`/`sentiment` 也需要 FK 到它们，为避免"时序 schema 依赖业务 schema"的方向倒置，拆成独立的参考数据 schema。不影响任何已确认的 FR/NFR，纯粹是实现层面的组织方式。

---

## 2. `core` schema —— 交易所与标的参考数据

```sql
CREATE SCHEMA IF NOT EXISTS core;

CREATE TYPE core.exchange_code AS ENUM ('bybit', 'okx', 'binance');

CREATE TABLE core.exchange (
    id          SMALLSERIAL PRIMARY KEY,
    code        core.exchange_code NOT NULL UNIQUE,   -- 'bybit' / 'okx' / 'binance'
    display_name TEXT NOT NULL,
    is_enabled  BOOLEAN NOT NULL DEFAULT TRUE,          -- AC-8/9：Binance 初始 is_enabled=false
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE core.instrument (
    id               BIGSERIAL PRIMARY KEY,
    symbol           TEXT NOT NULL,                     -- 系统内部统一代码，如 'BTCUSDT'
    exchange_id      SMALLINT NOT NULL REFERENCES core.exchange(id),
    exchange_symbol  TEXT NOT NULL,                      -- 该交易所的原始代码（通常同 'BTCUSDT'，预留差异）
    contract_type    TEXT NOT NULL DEFAULT 'perpetual',  -- 目前只有 perpetual（AC-1），预留扩展
    tick_size        NUMERIC(20,8) NOT NULL,
    min_qty          NUMERIC(20,8) NOT NULL,
    qty_step         NUMERIC(20,8) NOT NULL,
    is_enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    spec_updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(), -- 供未来 FR-SYS-004 合约规格监控使用
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (exchange_id, exchange_symbol)
);
CREATE INDEX idx_instrument_symbol ON core.instrument (symbol);

-- MVP 种子数据（迁移脚本内直接 INSERT，而非应用代码里硬编码）
INSERT INTO core.exchange (code, display_name, is_enabled) VALUES
    ('bybit', 'Bybit', true),
    ('okx',   'OKX',   true),
    ('binance', 'Binance', false);  -- AC-9：P1 才启用
```

---

## 3. `market` schema —— 行情与衍生品数据（TimescaleDB Hypertable）

```sql
CREATE SCHEMA IF NOT EXISTS market;

CREATE TYPE market.timeframe AS ENUM ('1m', '5m', '15m', '1h');

CREATE TABLE market.candle (
    time         TIMESTAMPTZ NOT NULL,      -- K线开盘时间
    exchange_id  SMALLINT NOT NULL REFERENCES core.exchange(id),
    instrument_id BIGINT NOT NULL REFERENCES core.instrument(id),
    timeframe    market.timeframe NOT NULL,
    open         NUMERIC(20,8) NOT NULL,
    high         NUMERIC(20,8) NOT NULL,
    low          NUMERIC(20,8) NOT NULL,
    close        NUMERIC(20,8) NOT NULL,
    volume       NUMERIC(24,8) NOT NULL,
    is_final     BOOLEAN NOT NULL DEFAULT true,  -- false=尚未收盘的实时K线，策略评估只读 is_final=true 的行，防止未来函数
    ingested_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (instrument_id, timeframe, time)
);
SELECT create_hypertable('market.candle', 'time', chunk_time_interval => INTERVAL '7 days');
CREATE INDEX idx_candle_exchange ON market.candle (exchange_id, instrument_id, timeframe, time DESC);

CREATE TABLE market.funding_rate (
    time            TIMESTAMPTZ NOT NULL,
    exchange_id     SMALLINT NOT NULL REFERENCES core.exchange(id),
    instrument_id   BIGINT NOT NULL REFERENCES core.instrument(id),
    rate            NUMERIC(12,8) NOT NULL,       -- 结算费率
    predicted_rate  NUMERIC(12,8),                -- 下一期预测费率（如交易所提供）
    PRIMARY KEY (instrument_id, exchange_id, time)
);
SELECT create_hypertable('market.funding_rate', 'time', chunk_time_interval => INTERVAL '30 days');

CREATE TABLE market.open_interest (
    time          TIMESTAMPTZ NOT NULL,
    exchange_id   SMALLINT NOT NULL REFERENCES core.exchange(id),
    instrument_id BIGINT NOT NULL REFERENCES core.instrument(id),
    oi_value      NUMERIC(24,8) NOT NULL,   -- 以标的计价（如 BTC 张数/币本位数量，具体单位在 market-data-gateway.md 中统一）
    oi_value_usd  NUMERIC(24,8),
    PRIMARY KEY (instrument_id, exchange_id, time)
);
SELECT create_hypertable('market.open_interest', 'time', chunk_time_interval => INTERVAL '30 days');

-- FR-MKT-004 多数据源交叉校验依赖同一 instrument 在不同 exchange 都有数据，
-- 通过 symbol 关联查询即可，不需要额外的映射表。
```

**[设计假设 #2]** `candle.is_final` 字段：架构文档未提及，但 `md-gateway` 通常会先推送"进行中"的当前 K 线（用于看板实时价格展示），若策略评估或回测直接读到未收盘的 K 线数据，就是一种隐蔽的未来函数风险（NFR-TEST-002）。加这个布尔字段，`internal/strategy` 与 `quant-core` 的历史数据查询**必须**过滤 `is_final = true`，看板展示价格则可以读最新一行（不管是否 final）。

---

## 4. `sentiment` schema —— 市场情绪数据（Hypertable）

```sql
CREATE SCHEMA IF NOT EXISTS sentiment;

CREATE TABLE sentiment.indicator (
    time          TIMESTAMPTZ NOT NULL,
    source        TEXT NOT NULL,         -- 'fear_greed_index' / 'funding_rate_extreme' / 'long_short_ratio' 等
    instrument_id BIGINT REFERENCES core.instrument(id),  -- NULL = 全市场级指标（如恐惧贪婪指数）
    indicator_key TEXT NOT NULL,
    value         NUMERIC(12,4) NOT NULL,
    raw_payload   JSONB,                 -- 原始响应，便于事后排查数据源问题
    PRIMARY KEY (source, indicator_key, time, COALESCE(instrument_id, 0))
);
SELECT create_hypertable('sentiment.indicator', 'time', chunk_time_interval => INTERVAL '1 day');

CREATE TABLE sentiment.score (
    time          TIMESTAMPTZ NOT NULL,
    instrument_id BIGINT REFERENCES core.instrument(id),  -- NULL = 全市场综合分数
    score         NUMERIC(6,2) NOT NULL,   -- FR-SENT-003：-100 ~ +100
    components    JSONB NOT NULL,          -- 各原始指标的权重与贡献明细，供看板/审计展示
    PRIMARY KEY (COALESCE(instrument_id, 0), time)
);
SELECT create_hypertable('sentiment.score', 'time', chunk_time_interval => INTERVAL '1 day');
```

---

## 5. `trading` schema —— 账户、策略、信号、风控、订单、持仓

```sql
CREATE SCHEMA IF NOT EXISTS trading;

CREATE TYPE trading.account_mode AS ENUM ('paper', 'live');       -- AC-5
CREATE TYPE trading.account_status AS ENUM ('active', 'disabled');

CREATE TABLE trading.exchange_account (
    id                   BIGSERIAL PRIMARY KEY,
    exchange_id          SMALLINT NOT NULL REFERENCES core.exchange(id),
    label                TEXT NOT NULL,                 -- 用户自定义备注名
    mode                 trading.account_mode NOT NULL,
    status               trading.account_status NOT NULL DEFAULT 'active',
    api_key_masked       TEXT NOT NULL,                 -- 展示用掩码，如 'sk-a***f8x2'（FR-ACC-002）
    api_secret_ciphertext BYTEA NOT NULL,                -- AES-256-GCM 密文
    api_secret_nonce     BYTEA NOT NULL,
    passphrase_ciphertext BYTEA,                          -- OKX 需要，Bybit/Binance 为 NULL
    passphrase_nonce     BYTEA,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TYPE trading.strategy_kind AS ENUM ('rule_based', 'ai_advisory');  -- ADR-007
CREATE TYPE trading.strategy_status AS ENUM ('enabled', 'disabled');

CREATE TABLE trading.strategy (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    kind        trading.strategy_kind NOT NULL DEFAULT 'rule_based',
    status      trading.strategy_status NOT NULL DEFAULT 'disabled',
    instrument_id BIGINT NOT NULL REFERENCES core.instrument(id),
    config      JSONB NOT NULL,           -- 指标参数、阈值规则（FR-STRAT-001）
    version     INT NOT NULL DEFAULT 1,   -- 参数热更新时递增（FR-STRAT-004），配合下方 history 表留痕
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE trading.strategy_config_history (   -- 响应 FR-SYS-003 配置版本化
    id          BIGSERIAL PRIMARY KEY,
    strategy_id BIGINT NOT NULL REFERENCES trading.strategy(id),
    version     INT NOT NULL,
    config      JSONB NOT NULL,
    changed_by  TEXT NOT NULL,
    changed_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TYPE trading.signal_direction AS ENUM ('long', 'short', 'flat');

CREATE TABLE trading.signal (
    id              BIGSERIAL PRIMARY KEY,
    strategy_id     BIGINT NOT NULL REFERENCES trading.strategy(id),
    instrument_id   BIGINT NOT NULL REFERENCES core.instrument(id),
    generated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    direction       trading.signal_direction NOT NULL,
    strength        NUMERIC(5,2),                 -- 信号强度，具体量纲在 strategy-engine.md 定义
    suggested_size  NUMERIC(20,8),                -- 建议仓位（张数/币数量，在 strategy-engine.md 定义单位）
    details         JSONB NOT NULL,               -- FR-STRAT-006：触发指标值、情绪分数、命中规则；ai_advisory 类型还含 FR-AISTRAT-004 的推理依据
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_signal_instrument_time ON trading.signal (instrument_id, generated_at DESC);

CREATE TYPE trading.risk_decision_status AS ENUM ('approved', 'rejected');

CREATE TABLE trading.risk_decision (
    id           BIGSERIAL PRIMARY KEY,
    signal_id    BIGINT NOT NULL REFERENCES trading.signal(id),
    status       trading.risk_decision_status NOT NULL,
    reasons      JSONB NOT NULL,      -- 拒绝原因/通过时的关键检查项快照（FR-RISK-004）
    evaluated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 风控可配置参数（资金上限、频率限额、红线阈值等），FR-RISK-001、FR-BT-005
CREATE TABLE trading.risk_config (
    key         TEXT PRIMARY KEY,       -- 如 'capital_cap_usdt' / 'max_daily_open_per_instrument' / 'admission_max_drawdown'
    value       JSONB NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  TEXT NOT NULL
);

INSERT INTO trading.risk_config (key, value, updated_by) VALUES
    ('capital_cap_usdt',              '1000',  'system_default'),         -- AC-4
    ('max_daily_open_per_instrument', '3',     'system_default'),         -- AC-3
    ('admission_min_backtest_months', '6',     'system_default'),         -- FR-BT-005 ①
    ('admission_stress_drawdown_pct', '20',    'system_default'),         -- FR-BT-005 ①
    ('admission_max_drawdown_pct',    '20',    'system_default'),         -- FR-BT-005 ②
    ('admission_min_sharpe',          '1.0',   'system_default'),         -- FR-BT-005 ③
    ('admission_min_annual_return',   '0',     'system_default'),         -- FR-BT-005 ④
    ('daily_loss_circuit_breaker_pct','10',    'system_default'),         -- FR-RISK-003，初始默认 10%，待用户确认
    ('order_limit_timeout_seconds',   '300',   'system_default');         -- FR-OMS-001，默认 5 分钟

-- AC-3：每日/每标的开仓计数器，用行级锁保证原子性，避免多进程/多协程竞态（见 Go 开发规范 §5）
CREATE TABLE trading.daily_trade_counter (
    trade_date    DATE NOT NULL,
    instrument_id BIGINT NOT NULL REFERENCES core.instrument(id),
    opened_count  INT NOT NULL DEFAULT 0,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (trade_date, instrument_id)
);

-- FR-RISK-003：日内熔断状态。[设计假设 #3] 熔断按“组合级”（exchange_account_id IS NULL）
-- 与“单账户级”（exchange_account_id 非空）两个粒度维护，因为 AC-4 的 1000 USDT
-- 是一个逻辑资金池，可能分布在 Bybit + OKX 两个账户上；组合级用于回答“今天总共亏了多少”，
-- 账户级用于隔离单一交易所故障（如 API 异常导致误判亏损）。请在 review 时确认这个粒度是否符合预期。
CREATE TABLE trading.circuit_breaker_state (
    id                  BIGSERIAL PRIMARY KEY,
    exchange_account_id BIGINT REFERENCES trading.exchange_account(id),  -- NULL = 组合级
    tripped             BOOLEAN NOT NULL DEFAULT false,
    tripped_reason      TEXT,
    tripped_at          TIMESTAMPTZ,
    reset_at            TIMESTAMPTZ,
    UNIQUE (exchange_account_id)
);

CREATE TYPE trading.order_side AS ENUM ('buy', 'sell');
CREATE TYPE trading.order_type AS ENUM ('limit', 'market');
CREATE TYPE trading.order_status AS ENUM
    ('new', 'partially_filled', 'filled', 'cancel_pending', 'cancelled', 'rejected');

CREATE TABLE trading."order" (
    id                  BIGSERIAL PRIMARY KEY,
    exchange_account_id BIGINT NOT NULL REFERENCES trading.exchange_account(id),
    signal_id           BIGINT REFERENCES trading.signal(id),   -- NULL 允许人工/Bot 直接下单（如紧急平仓）
    instrument_id       BIGINT NOT NULL REFERENCES core.instrument(id),
    client_order_id     TEXT NOT NULL UNIQUE,   -- FR-OMS-004 幂等去重键
    exchange_order_id   TEXT,                    -- 交易所返回的订单号，下单成功后回填
    side                trading.order_side NOT NULL,
    order_type          trading.order_type NOT NULL,
    price               NUMERIC(20,8),           -- market 单可为 NULL
    quantity            NUMERIC(20,8) NOT NULL,
    post_only           BOOLEAN NOT NULL DEFAULT true,   -- FR-OMS-001 默认 maker
    status              trading.order_status NOT NULL DEFAULT 'new',
    filled_quantity     NUMERIC(20,8) NOT NULL DEFAULT 0,
    avg_fill_price      NUMERIC(20,8),
    reject_reason       TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_order_account_time ON trading."order" (exchange_account_id, created_at DESC);

CREATE TABLE trading.order_status_history (   -- append-only，FR-OMS-002
    id         BIGSERIAL PRIMARY KEY,
    order_id   BIGINT NOT NULL REFERENCES trading."order"(id),
    status     trading.order_status NOT NULL,
    raw_payload JSONB,                          -- 交易所原始回执，便于排查
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE trading.position (   -- 当前持仓快照（每个账户每个标的一行，upsert）
    exchange_account_id BIGINT NOT NULL REFERENCES trading.exchange_account(id),
    instrument_id       BIGINT NOT NULL REFERENCES core.instrument(id),
    side                trading.order_side,          -- NULL = 空仓
    quantity            NUMERIC(20,8) NOT NULL DEFAULT 0,
    entry_price         NUMERIC(20,8),
    unrealized_pnl      NUMERIC(20,8),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (exchange_account_id, instrument_id)
);

CREATE TABLE trading.position_history (   -- 持仓变化流水，FR-UI-006 时间线展示 + 对账用
    id                  BIGSERIAL PRIMARY KEY,
    exchange_account_id BIGINT NOT NULL REFERENCES trading.exchange_account(id),
    instrument_id       BIGINT NOT NULL REFERENCES core.instrument(id),
    side                trading.order_side,
    quantity            NUMERIC(20,8) NOT NULL,
    entry_price         NUMERIC(20,8),
    source_order_id     BIGINT REFERENCES trading."order"(id),
    recorded_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

---

## 6. `backtest` schema

```sql
CREATE SCHEMA IF NOT EXISTS backtest;

CREATE TYPE backtest.run_status AS ENUM ('pending', 'running', 'succeeded', 'failed');

CREATE TABLE backtest.run (
    id            BIGSERIAL PRIMARY KEY,
    strategy_id   BIGINT NOT NULL REFERENCES trading.strategy(id),
    params        JSONB NOT NULL,        -- 本次回测使用的参数（可能覆盖策略默认配置，用于 FR-BT-006 网格搜索）
    start_time    TIMESTAMPTZ NOT NULL,
    end_time      TIMESTAMPTZ NOT NULL,
    status        backtest.run_status NOT NULL DEFAULT 'pending',
    requested_by  TEXT NOT NULL,
    requested_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at  TIMESTAMPTZ,
    error_message TEXT
);

CREATE TABLE backtest.result (
    id                   BIGSERIAL PRIMARY KEY,
    run_id               BIGINT NOT NULL REFERENCES backtest.run(id) UNIQUE,
    total_return_pct     NUMERIC(10,4) NOT NULL,
    annualized_return_pct NUMERIC(10,4) NOT NULL,
    max_drawdown_pct     NUMERIC(10,4) NOT NULL,
    sharpe_ratio         NUMERIC(10,4) NOT NULL,
    win_rate_pct         NUMERIC(6,2) NOT NULL,
    profit_factor        NUMERIC(10,4),
    trade_count          INT NOT NULL,
    avg_holding_period_hours NUMERIC(10,2),
    covers_stress_drawdown  BOOLEAN NOT NULL,   -- FR-BT-005① 是否覆盖过 ≥20% 回撤区间
    meets_admission_redline BOOLEAN NOT NULL,   -- 汇总判定，供 internal/risk 直接读取
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE backtest.equity_curve_point (   -- 净值曲线，FR-BT-004
    run_id  BIGINT NOT NULL REFERENCES backtest.run(id),
    time    TIMESTAMPTZ NOT NULL,
    equity  NUMERIC(20,8) NOT NULL,
    drawdown_pct NUMERIC(10,4) NOT NULL,
    PRIMARY KEY (run_id, time)
);

CREATE TABLE backtest.parameter_sweep_result (   -- FR-BT-006
    id           BIGSERIAL PRIMARY KEY,
    sweep_id     BIGINT NOT NULL,     -- 一次网格搜索的分组 ID（不单独建表，用同一个 UUID/序列分组即可）
    run_id       BIGINT NOT NULL REFERENCES backtest.run(id),
    param_set    JSONB NOT NULL,
    rank_by_sharpe INT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

---

## 7. `ops` schema

```sql
CREATE SCHEMA IF NOT EXISTS ops;

CREATE TABLE ops.audit_log (   -- append-only
    id          BIGSERIAL PRIMARY KEY,
    actor       TEXT NOT NULL,        -- 'operator' / 'bot:<chat_id>' / 'system'
    action      TEXT NOT NULL,        -- 'account.create' / 'risk_config.update' / 'mode.switch' 等
    target      TEXT,                 -- 受影响的实体标识
    details     JSONB NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_log_time ON ops.audit_log (occurred_at DESC);

CREATE TYPE ops.alert_level AS ENUM ('P0', 'P1', 'P2');   -- 架构文档 9.1 节

CREATE TABLE ops.alert_event (
    id           BIGSERIAL PRIMARY KEY,
    level        ops.alert_level NOT NULL,
    source       TEXT NOT NULL,        -- 'md-gateway' / 'trading-core.risk' / 'quant-core' 等
    event_type   TEXT NOT NULL,        -- 详细设计文档 bot-ai-assistant.md 中维护完整的事件类型清单
    message      TEXT NOT NULL,
    details      JSONB,
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ           -- bot-service 成功推送 Telegram 后回填，NULL 表示尚未送达/需要重推
);
CREATE INDEX idx_alert_event_undelivered ON ops.alert_event (delivered_at) WHERE delivered_at IS NULL;

CREATE TABLE ops.system_metric (   -- NFR-SYS-002 轻量指标，非 Prometheus 的补充展示
    time        TIMESTAMPTZ NOT NULL,
    metric_name TEXT NOT NULL,        -- 'market_data_latency_ms' / 'order_latency_ms' / 'ntp_offset_ms' 等
    value       NUMERIC(20,6) NOT NULL,
    tags        JSONB,
    PRIMARY KEY (metric_name, time)
);
SELECT create_hypertable('ops.system_metric', 'time', chunk_time_interval => INTERVAL '1 day');
```

---

## 8. 保留与压缩策略（响应架构文档 6.2 节）

```sql
-- market/sentiment 的历史数据不自动删除（FR-BT-005 依赖 ≥6 个月历史），
-- 仅对较旧数据启用列压缩以控制磁盘占用。
ALTER TABLE market.candle SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'instrument_id, timeframe'
);
SELECT add_compression_policy('market.candle', INTERVAL '90 days');

ALTER TABLE sentiment.indicator SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'source, indicator_key'
);
SELECT add_compression_policy('sentiment.indicator', INTERVAL '30 days');

-- ops.system_metric 属于运维监控数据，允许有限保留（30 天）后直接丢弃
SELECT add_retention_policy('ops.system_metric', INTERVAL '30 days');
```

## 9. 与各模块的对应关系（追溯表）

| 表 | 主要读写方 |
|---|---|
| `core.*` | `md-gateway`、`internal/account`（只读）；由迁移脚本/运维手动维护 |
| `market.*` | `md-gateway` 写；`quant-core`、`internal/strategy`、`internal/api`（看板）读 |
| `sentiment.*` | `internal/sentiment` 读写；`internal/strategy`、`internal/api` 读 |
| `trading.exchange_account` | `internal/account` 读写 |
| `trading.strategy*` | `internal/strategy` 读写 |
| `trading.signal`/`risk_decision`/`risk_config`/`daily_trade_counter`/`circuit_breaker_state` | `internal/strategy`、`internal/risk` 读写 |
| `trading.order*`/`position*` | `internal/oms` 读写；`internal/account` 对账时读 |
| `backtest.*` | `quant-core` 写（通过 `trading-core` 转发）/`internal/strategy` 读写 run 记录 |
| `ops.*` | 全部模块写；`bot-service`、`internal/api` 读 |

---

*请 review 本文档，尤其是标注的 3 处 **[设计假设]**（`core` schema 拆分、`candle.is_final` 防未来函数字段、熔断状态的组合级/账户级双粒度）。确认后进入批次 0 下一份文档：`deployment.md` 与 `ci-cd-and-environments.md`。*
