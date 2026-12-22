# xr_crypto

自底向上构建的加密货币交易系统。当前只有第一步:一个本机只读网页控制台,显示 Bybit 的 ANTUSDT 永续实时行情、账户资产、USDT 永续持仓和挂单;右侧 AI 助手每天三次给出操作建议。

## 运行

```bash
# zsh:交互输入,key 不会进入命令历史
read -rs "BYBIT_API_KEY?API Key: "; echo
read -rs "BYBIT_API_SECRET?API Secret: "; echo
export BYBIT_API_KEY BYBIT_API_SECRET

go run ./cmd/console
```

如果直连不上 Bybit(日志里出现 `context deadline exceeded`),先设置代理。Go 程序只读环境变量,不读 macOS 系统代理;端口按你的代理软件填写:

```bash
export HTTPS_PROXY=http://127.0.0.1:7890
```

打开 <http://127.0.0.1:8080>。不设置 key 时只显示行情;自选合约在页面“交易”页管理(拖动每行最左边的手柄排序,最多 10 个,存在 `data/watchlist.json`,`WATCHLIST_FILE` 可改;Bybit 没有自选接口,所以是本地列表),`SYMBOL` 只决定首次启动时的默认合约。`PORT=8081` 可换端口。

## AI 助手

凭据二选一:用 Anthropic 的 `ant auth login` 浏览器登录,或设置 Claude API key(在 [Claude Console](https://platform.claude.com) 创建,按用量付费):

```bash
read -rs "ANTHROPIC_API_KEY?Claude API Key: "; echo; export ANTHROPIC_API_KEY
```

- 默认本机时间 08:00、14:00、20:00 生成(`ADVICE_TIMES` 可改)。启动时如果最近一个时段还没有建议,会立即补一次。
- 默认模型 `claude-opus-5-5`(`ADVICE_MODEL` 可改)。
- 记录保存在 `data/advice.json`。
- **持仓、挂单、账户资产和交易规则会发送给 Anthropic**;API key 和 secret 不会发送。
- 色点:绿 = 开仓/加仓(含开空),灰 = 持有/观望,红 = 减仓/平仓。
- "交易"页顶部的规则检查由程序实时计算,不调用 AI;数据过期或查询失败显示"无法检查"。"今天"从本机时区零点算。
- 自选合约里勾选“AI”的才会交给 AI 给建议,其余只显示行情;有持仓或挂单的合约总会交给 AI。合约越多,每次调用的输入和输出越多。
- AI 助手的"立即生成"按钮用当前行情和账户数据马上生成一条(每次都是一次付费调用;生成中不能重复点,两次至少间隔 1 分钟)。
- "复盘"页签汇总近 7 天或 30 天的已平仓盈亏、胜率、手续费、开仓次数,以及你离开期间(页面超过 1 小时没开着)发生的平仓。只读,不调用 AI。
- 页面分"交易""账户""交易规则"三个页签,AI 助手固定在右侧。交易规则在"交易规则"页签查看和修改,存在 `data/rules.json`(`RULES_FILE` 可改),不进仓库,下次生成时生效。
- 每条建议在 6 小时和 24 小时后回填价格,和"不操作"比较方向(不计金额和手续费)。
- 建议仅供参考,程序不会下单。

## 安全

- 只发送 GET 请求,代码里没有下单、划转、提现接口。
- 启动时检查 key,不是只读就不查询账户。请使用主网的只读 key。
- 只监听本机。

## 测试

```bash
go test -race ./...
```

开发流程见 [开发指导](docs/DEVELOPMENT.md),设计见 [`docs/superpowers/specs/`](docs/superpowers/specs/)。
