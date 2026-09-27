# C++ 技术开发规范

| 项目 | 内容 |
|---|---|
| 文档编号 | DOC-STD-CPP-001 |
| 版本 | v0.1.0 |
| 适用范围 | `quant-core` 及未来所有 C++ 子系统 |
| 上游文档 | [架构设计文档](../architecture/ARCHITECTURE.md)（ADR-002, 4.3） |

本规范响应 SRS `NFR-MAINT-002`，与《Go 技术开发规范》《Rust 技术开发规范》并列。未覆盖细节默认遵循 [Google C++ Style Guide](https://google.github.io/styleguide/cppguide.html) 与 [C++ Core Guidelines](https://isocpp.github.io/CppCoreGuidelines/CppCoreGuidelines)。

## 1. 版本与工具链

- 标准：**C++20**（利用 concepts、ranges 简化数值/指标计算代码）。
- 构建系统：**CMake**（≥ 3.20）。依赖管理：**vcpkg**（已确定，通过 `vcpkg.json` manifest 模式声明依赖，CI 中缓存 vcpkg 编译产物加速构建），禁止手工下载/提交第三方库源码到仓库。
- 强制工具（CI 阻断项）：`clang-format`（格式化，配置文件基于 Google 风格微调）、`clang-tidy`（静态检查，开启 `bugprone-*`、`cppcoreguidelines-*`、`performance-*` 检查组）、`ctest`（测试执行）、依赖漏洞扫描（`vcpkg` 的 `x-audit` 或等价工具）。

## 2. 内存与所有权

- **禁止裸指针表达所有权**：所有权用 `std::unique_ptr`/`std::shared_ptr`，非所有权的观察引用用裸指针或 `std::reference_wrapper`/引用本身，杜绝手工 `new`/`delete`（除非在明确注释说明理由的极少数性能热点，且需 Review Agent 额外确认）。
- 遵循 RAII：所有资源（gRPC 连接、数据库连接、线程池）生命周期绑定到对象作用域，禁止手动"忘记释放就会泄漏"的裸资源管理模式。
- 数值计算（指标库）优先使用值语义（`std::vector<double>`/自定义 `Series` 类型）而非手工内存管理的数组，除非经 profiling 证明是热点瓶颈。

## 3. 项目结构

```
quant-core/
  src/
    indicators/         # MA/EMA/RSI/ATR 等指标实现，每个指标一个文件 + 对应单元测试
    backtest/           # 事件驱动撮合模拟器（手续费/滑点/资金费率结算）
    grpc_service/       # ComputeIndicators / RunBacktest / RunParameterSweep 的 gRPC handler
    storage/            # libpqxx 封装，读取 TimescaleDB 历史数据
  proto/                # 由 buf generate 产出的 C++ 桩代码（不手工编辑，见 ADR-008）
  tests/                # GoogleTest 单元/集成测试
```

## 4. 数值计算规范（量化系统关键）

- 金额/价格计算优先使用定点数（如 `boost::multiprecision` 或自定义 `Decimal` 封装）而非裸 `double`，避免浮点误差累积导致回测/风控判定失真；若性能敏感路径确需 `double`，必须有明确的误差容忍度说明与测试覆盖。
- **指标计算的窗口对齐方式必须与文档明确定义一致**（如"RSI(14)"是否包含当前未收盘 K 线），这是实盘/回测数值不一致的常见根源（见 ADR-002），详细设计文档中需给出每个指标的精确数学定义与边界条件，并配套单元测试逐一验证。
- **未来函数（look-ahead bias）防范**（响应 NFR-TEST-002）：回测撮合模拟器在时间 T 只能访问 T 时刻及之前的数据，任何指标/信号计算函数的接口设计上应通过类型系统或断言约束"不能传入未来数据"，例如历史数据以只读、按时间顺序前进的迭代器形式提供，而非把整个 DataFrame 暴露给策略规则求值逻辑。
- 回测结果必须具备**确定性**：同一份历史数据 + 同一组参数，多次运行的回测结果必须完全一致（不依赖未初始化内存、不依赖非确定的并发执行顺序影响数值结果），这是 CI 中的强制测试项。

## 5. 并发与线程池

- 参数网格搜索（FR-BT-006）使用线程池并行执行独立的回测任务；线程间不共享可变状态，每个回测任务操作自己的数据副本或只读共享数据（历史 K 线可安全只读共享）。
- gRPC service 层需要处理并发请求（`trading-core` 可能同时发起指标计算与回测请求），确保 `storage` 模块的数据库连接池线程安全。

## 6. 错误处理

- 使用异常处理**不可恢复的编程错误**（不变式违反），使用返回值（如 `absl::StatusOr<T>` 或自定义 `Result<T, Error>`）处理**可预期的失败**（数据库连接失败、gRPC 请求参数非法、历史数据不足）。
- gRPC handler 必须捕获所有异常并转换为合适的 gRPC status code + 错误详情返回给 `trading-core`，不允许异常穿透导致进程崩溃（`quant-core` 崩溃会触发架构文档 4.2 节描述的重试/熔断链路，应尽量避免不必要地触发它）。

## 7. 测试规范（响应 NFR-TEST-001/002）

- 单元测试：GoogleTest，每个指标对照已知参考值（如与 TA-Lib 或权威文献给出的样例数据比对，允许极小的浮点误差容忍度）。
- 未来函数检测测试：构造"未来数据不应可见"的畸形测试用例，断言撮合模拟器/指标计算在该场景下的行为符合预期（拒绝或明确报错，而非静默使用）。
- 确定性测试：同一输入运行两次回测，断言逐字段相等。
- 覆盖率目标 ≥ 80%（`gcovr`/`llvm-cov` 在 CI 中度量）。

## 8. Commit / PR 规范

- 与 Go/Rust 规范一致：Conventional Commits 前缀；PR 描述注明涉及的 SRS 需求编号（`FR-BT-*`）。
- 涉及数值计算公式变更（指标定义、撮合成本模型）的 PR，必须附带"变更前后数值对比"说明，因为这类改动可能影响历史已通过红线检验的策略结论。
