# xr_crypto

加密货币量化交易系统 —— 面向 BTCUSDT / ETHUSDT 永续合约的多交易所（Bybit / OKX，后续接入 Binance）
账户管理、行情聚合、市场情绪分析、策略与回测系统。

- 初始资金：1000 USDT，先模拟盘验证，后切换实盘
- 信号频率：小时级评估，交易频率：日级别（低频）
- 技术栈：Go / Rust / C++ + PostgreSQL
- 开发方法：文档驱动（需求 → 架构 → 详细设计）+ 测试驱动开发（TDD）

## 文档

项目所有需求、架构与设计决策见 [`docs/`](docs/README.md)，请先阅读 [需求文档 SRS](docs/requirements/SRS.md)。

当前阶段：**需求文档已完成初稿，等待 review**，尚未开始编码。
