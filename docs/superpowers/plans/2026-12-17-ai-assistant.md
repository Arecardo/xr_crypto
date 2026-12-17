# AI 助手栏 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans.

**Goal:** 页面右侧每天三次显示 Claude 给出的操作建议。

**Architecture:** `internal/advisor` 负责时段、输入、Claude 调用和记录;`internal/web` 增加 `/advice` 和右侧栏。

**Tech Stack:** Go,`github.com/anthropics/anthropic-sdk-go/v2`。

**Spec:** `docs/superpowers/specs/2026-12-17-ai-assistant-design.md`

## Global Constraints
- 只读:只有 GET 请求访问 Bybit
- 模型默认 `claude-opus-5-5`;凭据由 SDK 从环境读取,不进页面和日志
- 测试不访问真实 Bybit 或 Claude

## Review Focus
- 持仓查询失败被当成空仓 (Task 2)
- 失败后反复调用付费接口 (Task 2)
- 重启后重复生成同一时段 (Task 2)
- 拒答或截断的响应被当成建议 (Task 3)
- 记录文件损坏导致启动失败或历史被覆盖 (Task 2)

### Task 1: 公共行情 REST
`internal/bybit/market.go`:`(*Client) Ticker(ctx, symbol) (Ticker, error)`、`(*Client) Candles(ctx, symbol, interval string, limit int) ([]Candle, error)`,按时间从旧到新;`Candle{Time, Open, High, Low, Close, Volume string}`。`key == ""` 时不带认证头。
测试:`TestCandlesOldestFirst`、`TestPublicRequestUnsigned`、`TestTickerUnknownSymbol`。

### Task 2: 调度与记录
`internal/advisor/`:
- `Item{Symbol, Action, Reason, Levels, Risk string}`、`Advice{Summary string; Items []Item}`、`Record{At time.Time; Model string; Advice}`
- `ParseTimes(string) ([]Slot, error)`、`LastSlot(now time.Time, []Slot) time.Time`
- `Analyst func(ctx, Snapshot) (Advice, error)`、`Gather func(ctx) (Snapshot, error)`;`ErrNotReady`
- `New(Config{Times, Path, Model, Gather, Analyst, Now}) *Advisor`、`Run(ctx)`、`Tick(ctx)`、`View() View{Records []Record(新在前); Error string; Running bool; Next time.Time}`
- `NewGather(market *bybit.Client, symbol string, account func() Account) Gather`,`Account{Configured bool; PositionsOK bool; Positions, Wallet, Funding}`

测试:`TestLastSlot`、`TestOncePerSlotAcrossRestart`、`TestRetryLimit`、`TestNotReadyNotCounted`、`TestKeeps90`、`TestCorruptFilePreserved`、`TestGatherRefusesUnknownPositions`、`TestGatherSymbolsAndNoSecrets`。

### Task 3: Claude 调用
`internal/advisor/claude.go`:`NewClaude(client anthropic.Client, model string) Analyst`。
测试(假服务器):`TestClaudeRequestAndParse`、`TestClaudeRefusal`、`TestClaudeTruncated`、`TestClaudeMissingPosition`(持仓合约没有对应建议视为失败)。

### Task 4: 页面与接线
`Handler(quote, account, advice func() advisor.View)`,`GET /advice` 返回 JSON;`index.html` 两栏布局(窄屏时下移),用 `textContent`;`main.go` 接线;`.gitignore` 加 `/data/`;README。
测试:`TestAdviceEndpoint`(含外部 Host 403)。
验证:`gofmt`、`go vet`、`go test -race ./...`,实跑看页面。
