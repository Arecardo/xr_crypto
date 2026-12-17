# Bybit 只读控制台 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 本机网页显示 ANTUSDT 实时行情、Bybit 账户资产和 USDT 永续持仓。

**Architecture:** 单个 Go 进程。`internal/bybit` 负责只读 REST 和公共行情 WebSocket,`internal/web` 把两者的状态经 SSE 推给内嵌的单页 HTML。

**Tech Stack:** Go 1.26,标准库,`github.com/coder/websocket`。

**Spec:** `docs/superpowers/specs/2026-12-17-bybit-console-design.md`

## Global Constraints

- 模块路径 `github.com/Arecardo/xr_crypto`
- 只实现 GET 请求;不存在任何下单、划转、提现代码
- key 只从 `BYBIT_API_KEY`、`BYBIT_API_SECRET` 读取,不出现在日志、错误、页面中
- 监听 `127.0.0.1:8080`,校验 Host 头
- REST `https://api.bybit.com`,WS `wss://stream.bybit.com/v5/public/linear`
- 默认交易对 `ANTUSDT`,环境变量 `SYMBOL` 可改
- 账户数据每 10 秒刷新
- 测试不连接真实 Bybit

## Review Focus

- delta 消息缺少字段:保留旧值,不能清空 (Task 2)
- 连接没断但长时间无消息:判为中断并重连 (Task 2)
- Bybit 返回非 0 retCode (key 错误、过期、时钟偏差):显示原因,不能显示成"没有资产/持仓" (Task 1)
- 持仓分页:多页全部取回 (Task 1)
- 账户刷新失败:保留上次数据并标出错误和时间 (Task 3)

---

### Task 1: 只读 REST 客户端

**Files:**
- Create: `go.mod`, `internal/bybit/rest.go`, `internal/bybit/account.go`
- Test: `internal/bybit/rest_test.go`

**Interfaces (Produces):**
- `NewClient(baseURL, key, secret string) *Client`
- `Sign(secret, timestamp, key, recvWindow, query string) string`
- `(*Client) CheckReadOnly(ctx) error` — `GET /v5/user/query-api`,`result.readOnly != 1` 返回 `ErrNotReadOnly`
- `(*Client) UnifiedWallet(ctx) (Wallet, error)` — `accountType=UNIFIED`
- `(*Client) FundingCoins(ctx) ([]FundingCoin, error)` — `accountType=FUND`
- `(*Client) Positions(ctx) ([]Position, error)` — `category=linear&settleCoin=USDT&limit=200`,跟随 `nextPageCursor`,丢弃 `size` 为 0 的项
- `Wallet{TotalEquity, AvailableBalance, WalletBalance, PerpUPL string; Coins []Coin}`,`Coin{Coin, Equity, WalletBalance, USDValue, UnrealisedPnl string}`
- `FundingCoin{Coin, WalletBalance, TransferBalance string}`
- `Position{Symbol, Side, Size, AvgPrice, MarkPrice, PositionValue, UnrealisedPnl, Leverage, LiqPrice string}`

数值保持 Bybit 返回的字符串,只做展示,不做运算。

- [ ] **Step 1: 写失败测试** (`httptest.Server` 模拟)
  - `TestSign`: `Sign("testsecret","1700000000000","testkey","5000","category=linear&settleCoin=USDT") == "a81f5536f55e5c748e179a26ff5bfa56e957740ec7c59616ff942a944a58a69d"`
  - `TestCheckReadOnly`: `readOnly:1` 返回 nil;`readOnly:0` 返回 `errors.Is(err, ErrNotReadOnly)`;请求方法为 GET 且带 `X-BAPI-SIGN`
  - `TestRetCodeError`: `retCode:10003` 时返回的 error 含 `10003` 和 `retMsg`,不含 key 和 secret
  - `TestPositionsPaginates`: 两页各一条、第二页另含一条 `size:"0"`,结果长度 2
  - `TestWalletAndFundingParse`: 字段逐一断言
- [ ] **Step 2:** `go test ./...` 预期编译失败
- [ ] **Step 3:** 实现,HTTP 超时 10 秒,`recvWindow` 5000
- [ ] **Step 4:** `go test ./...` 预期 PASS
- [ ] **Step 5:** 提交 `feat: read-only Bybit REST client`

### Task 2: 行情订阅

**Files:**
- Create: `internal/bybit/ticker.go`
- Test: `internal/bybit/ticker_test.go`

**Interfaces (Produces):**
- `Ticker{Symbol, LastPrice, MarkPrice, Price24hPcnt, HighPrice24h, LowPrice24h, FundingRate string}`
- `Quote{Ticker Ticker; Connected bool; UpdatedAt time.Time}`
- `NewStream(url, symbol string) *Stream`;字段 `PingEvery`(默认 20s)、`StaleAfter`(默认 30s)
- `(*Stream) Run(ctx)`、`(*Stream) Latest() Quote`

- [ ] **Step 1: 写失败测试** (本地 WS 服务模拟)
  - `TestSnapshotThenDelta`: snapshot 后只含 `lastPrice` 的 delta,`LastPrice` 更新而 `MarkPrice` 保留;订阅报文 args 为 `tickers.ANTUSDT`
  - `TestReconnectAfterDrop`: 服务端断开后客户端第二次连接并再次订阅;断开期间 `Connected == false`
  - `TestSilentConnectionIsStale`: `StaleAfter=100ms`,服务端不发数据,`Connected == false` 且发生重连
- [ ] **Step 2:** `go test ./internal/bybit/` 预期失败
- [ ] **Step 3:** 实现。发 `{"op":"ping"}` 保活;读超时用 `StaleAfter`(pong 不算行情);退避 1s 起翻倍到 30s;`Connected` 仅在收到行情后为 true
- [ ] **Step 4:** `go test -race ./...` 预期 PASS
- [ ] **Step 5:** 提交 `feat: Bybit ticker stream`

### Task 3: 网页控制台与入口

**Files:**
- Create: `internal/web/account.go`, `internal/web/server.go`, `internal/web/index.html`, `cmd/console/main.go`
- Modify: `README.md`
- Test: `internal/web/server_test.go`

**Interfaces:**
- Consumes: Task 1、2 全部
- Produces: `Section[T]{Data T; Error string; UpdatedAt time.Time}`;`AccountView{Configured bool; Wallet Section[bybit.Wallet]; Funding Section[[]bybit.FundingCoin]; Positions Section[[]bybit.Position]}`;`Handler(quote func() bybit.Quote, account func() AccountView) http.Handler`;路由 `/` 和 `/events` (SSE,每秒一条 `{"quote":…,"account":…}`)

- [ ] **Step 1: 写失败测试**
  - `TestRejectsForeignHost`: `Host: evil.example` 对 `/` 和 `/events` 返回 403;`127.0.0.1:8080`、`localhost:8080` 返回 200
  - `TestEventsCarryState`: 首条事件含 quote 的 `LastPrice`
  - `TestRefreshKeepsLastDataOnError`: 第一次成功、第二次失败后,`Data` 不变、`Error` 非空、`UpdatedAt` 为成功时刻
  - `TestNotReadOnlyNeverQueriesAccount`: `CheckReadOnly` 失败时不请求钱包和持仓接口,三个区域 `Error` 含原因
- [ ] **Step 2:** `go test ./internal/web/` 预期失败
- [ ] **Step 3:** 实现。未配置 key:`Configured=false`,行情照常。只读检查因网络失败时下一周期重试,检查通过前不查账户。页面用 `textContent` 写入数据;行情中断显示"行情已中断"和最后更新时间;SSE 断开时页面同样标出。README 写运行方法
- [ ] **Step 4:** `go test -race ./... && go vet ./...` 预期 PASS
- [ ] **Step 5:** 实跑:`go run ./cmd/console`,浏览器打开 `http://127.0.0.1:8080`,无 key 时价格实时跳动、账户区显示未配置
- [ ] **Step 6:** 提交 `feat: web console`
