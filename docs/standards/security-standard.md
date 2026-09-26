# 安全开发规范

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-STD-SEC-001 |
| 版本 | v0.1.0 |
| 适用范围 | 全部子系统（Go/Rust/C++）、CI/CD、部署环境 |
| 上游文档 | [需求规格说明书](../requirements/SRS.md)（NFR-SEC-001~005, NFR-OPS-001~002）、[架构设计文档](../architecture/ARCHITECTURE.md)（第 7、8.5 章） |

本系统持有交易所 API Key（可下单）与 Telegram/Claude API 凭证，安全是**第一优先级**的非功能属性——任何功能开发在安全规范面前都要让路。本规范定义具体、可执行的规则，而非泛泛的安全原则。

## 1. 凭证与密钥管理

| 凭证类型 | 存储方式 | 访问方式 |
|---|---|---|
| 交易所 API Key/Secret/Passphrase | PostgreSQL 中 AES-256-GCM 加密存储，密文 + nonce 入库 | 解密密钥（master key）来自环境变量/Docker secret，**不入库、不入代码库**；仅 `internal/account` 模块在需要签名请求时短暂持有明文，用完立即清零内存（Go 中用 `[]byte` 并在 `defer` 中清零，避免明文长期驻留在堆上） |
| Telegram Bot Token | 环境变量/Docker secret 注入 `bot-service` | 不落库、不写日志 |
| Claude API Key | 环境变量/Docker secret 注入 `bot-service` | 同上 |
| PostgreSQL 密码、master key 本身 | 宿主机的 secret 管理（如 `.env`，不入 git；生产环境可升级为 `age`/`sops` 加密的配置文件） | 通过 Docker Compose 的 `env_file`/`secrets` 机制注入容器，不写入镜像 layer |

- **最小权限原则**（AC-7）：申请交易所 API Key 时只勾选"交易 + 查询"权限，**不勾选提现权限**；`internal/account`/`internal/oms` 的代码路径中不存在任何提现相关的 API 封装（NFR-SEC-003），即便误配置了具备提现权限的 Key 也无法被系统触发。
- **密钥轮换**（NFR-SEC-005）：
  - 交易所 API Key：建议每 90 天轮换一次；轮换流程为"在交易所创建新 Key → 系统内新增账号记录并验证连通性 → 切流 → 禁用旧 Key"，全程不需要停机。
  - Telegram Bot Token / Claude API Key：出现疑似泄露时立即轮换（Telegram 可直接 revoke 重新生成，Claude API Key 在控制台 revoke 后重新生成），轮换后需要重启 `bot-service` 使新凭证生效，可接受短暂中断。
  - 每次轮换记录到 `internal/audit`（谁在何时轮换了哪个凭证，不记录明文）。

## 2. 日志与展示脱敏

- **严禁**在任何日志、看板、Telegram 消息、异常堆栈、导出文件中输出完整的 API Key/Secret/Passphrase/Bot Token/Claude API Key。
- 展示时统一使用掩码格式：`{前4位}***{后4位}`（如 `sk-a***f8x2`），由 `internal/platform/secretmask`（Go）/等价工具函数统一处理，禁止在各处手写掩码逻辑（避免遗漏）。
- 结构化日志字段名单中明确列出"永不记录"的字段名（`api_secret`、`passphrase`、`bot_token`、`claude_api_key` 等），日志封装层做字段级别的自动过滤兜底。

## 3. 网络与部署边界

- Web 看板（`frontend` + `trading-core` 的 HTTP API）默认只绑定 `127.0.0.1`/局域网网段，**不做公网端口映射**（架构文档 ADR-006）；如用户后续确需公网访问，需补充独立的认证加固方案评审，不在当前基线内。
- 容器间通信在 Docker 内部 bridge 网络中进行；`quant-core` 使用 Unix Domain Socket（不监听 TCP 端口），减少攻击面。
- 数据库端口默认不对外映射，仅容器网络内可访问。
- 容器安全基线：所有自建镜像使用非 root 用户运行（`USER` 指令），使用精简基础镜像（`distroless`/`alpine`），定期用 `trivy`（或等价工具）扫描镜像已知漏洞（作为 CI 步骤）。

## 4. 依赖与供应链安全

- CI 中对每种语言执行依赖漏洞扫描：Go 用 `govulncheck`，Rust 用 `cargo audit` + `cargo deny`，C++ 用 `vcpkg` 的审计能力或 OWASP Dependency-Check；发现高危漏洞阻断合并。
- 新增第三方依赖需要在 PR 中说明用途，优先选择维护活跃、star 数与下载量正常、无已知恶意投毒历史的库。
- 禁止从非官方源安装依赖（如非 crates.io/npm/proxy.golang.org 的镜像需经过评估）。

## 5. Telegram Bot / AI 助手安全（响应 FR-BOT-005, NFR-SEC-004）

- Chat ID 白名单：`bot-service` 启动时加载配置中登记的 Chat ID 列表，任何非白名单来源的消息一律拒绝并记录到 `internal/audit`，超过阈值的异常尝试（如短时间大量非法请求）触发告警。
- 操作型指令（策略启停、模式切换、紧急停止）必须走 `trading-core` 的唯一操作入口并二次确认，**不允许** `bot-service` 自行实现一套更宽松的执行逻辑（架构文档 ADR-005）。
- AI 助手的工具调用（Tool use）范围必须显式声明白名单（哪些工具可读、哪些工具可触发确认流程），不允许模型"自由发挥"调用未声明的内部 API；Prompt 中需要明确告知模型"不能编造数据""操作类请求必须走确认工具"，并在 `internal/risk`/`internal/api` 层做**代码级**兜底校验（不能只依赖 Prompt 层面的约束，因为 Prompt 约束可能被绕过或模型出错）。
- 警惕提示注入（Prompt Injection）：AI 助手读取的"系统真实数据"（如信号的 details 字段、行情备注）如果未来包含外部来源的自由文本（如新闻标题），需要在 Prompt 设计中明确区分"数据"与"指令"，避免恶意构造的文本数据被模型误当作指令执行。

## 6. CI/CD 安全（响应 NFR-CICD-001）

- Self-hosted GitHub Actions runner（部署在用户本地机器）只允许执行本仓库定义的 workflow，不接受 fork 仓库的 PR 自动触发 workflow（GitHub Actions 默认对 fork PR 有更严格的 secret 访问限制，需确认配置未被放宽）。
- CI 中用到的部署凭证（如部署到 `staging`/`production` 所需的 SSH key/Docker 权限）通过 GitHub Actions Secrets 管理，不出现在 workflow 文件明文中。
- "升级 production"的 workflow 必须是 `workflow_dispatch`（手动触发），不允许自动化流水线未经人工确认直接改变生产环境的交易模式或凭证。

## 7. 审计与事件响应

- 所有账户变更、模式切换、风控红线调整、密钥轮换、Bot/AI 异常访问尝试统一记录到 `ops.audit_log`（架构文档 6.1），只追加不可篡改。
- **凭证泄露应急预案**（Runbook 要点，详细版留待运维文档）：
  1. 立即在交易所控制台禁用/删除受影响的 API Key；
  2. 检查该 Key 期间的账户变动，确认是否有非预期操作；
  3. 轮换所有关联凭证（见第 1 节）；
  4. 复盘泄露途径（日志泄露？代码库误提交？依赖投毒？），补充对应的检测规则防止复发。
- **防止密钥误入代码库**：仓库根目录配置 pre-commit hook（如 `gitleaks`）扫描待提交内容中的疑似密钥模式，CI 中也运行同样的扫描作为兜底。

## 8. 与各语言规范的关系

本规范定义安全**原则与流程**；具体到每种语言的安全编码细节（如 Go 的 `gosec`、Rust 的 `unsafe` 使用限制、C++ 的内存安全规则）已分别写入 [Go 技术开发规范](go-development-standard.md)、[Rust 技术开发规范](rust-development-standard.md)、[C++ 技术开发规范](cpp-development-standard.md)，本文档不重复展开，两者需保持一致，如有冲突以本文档的安全原则为准。
