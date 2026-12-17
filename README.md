# xr_crypto

自底向上构建的加密货币交易系统。当前只有第一步:一个本机只读网页控制台,显示 Bybit 的 ANTUSDT 永续实时行情、账户资产和 USDT 永续持仓。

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

打开 <http://127.0.0.1:8080>。不设置 key 时只显示行情;`SYMBOL=BTCUSDT` 可换交易对。

## 安全

- 只发送 GET 请求,代码里没有下单、划转、提现接口。
- 启动时检查 key,不是只读就不查询账户。请使用主网的只读 key。
- 只监听本机。

## 测试

```bash
go test -race ./...
```

开发流程见 [开发指导](docs/DEVELOPMENT.md),设计见 [`docs/superpowers/specs/`](docs/superpowers/specs/)。
