# ocservia 项目指引

## 任务范围

- 仅修改当前目标所需代码及直接受影响调用方；保持范围外行为，禁止无关重构、预防性抽象、额外功能及擅自扩大验证范围。查询、分析与审阅默认只读。
- 修改前检查工作树并保留已有改动。丢弃已有工作、破坏性或不可逆操作、推送、创建或合并 PR、打标签、发布及部署均须明确授权。
- 仅维护根目录 `AGENTS.md`，`CLAUDE.md` 通过 `@AGENTS.md` 导入。

## 架构与真相源

- 通用能力依次复用标准库与平台原生能力、现有依赖、成熟轻量第三方组件，最后才手写。新增依赖须持续维护、许可证明确、接口稳定、版本可审查锁定，且能减少手写生产源码或显著降低安全维护成本。
- 同一信任边界的等价规则只实现一次；跨事务状态复验、跨进程鉴权及独立安全校验分别保留。接口须承载消费方隔离或独立测试替身，Package/Crate 须有独立职责；禁止纯透传接口、镜像模型及退化抽象，移除时同步清理直接相关引用。不以搬运代码、压缩格式、删除注释或扩大生成范围制造源码减量。
- 按[职责与调用方向](docs/architecture.md#ownership-and-task-navigation)定位模块，保持领域、装配及进程边界。节点二进制、hook 与 systemd 单元由原生 DEB/RPM 管理。
- 代码为实时真相源，`proto/`、`openapi/openapi.yaml` 为协议权威源。禁手改 `control-plane/gen/proto`、`rust/crates/contracts/src/generated`、`web/src/api/generated`；生成前确认其无未提交改动，再 `make generate` 并审阅差异。干净提交上的生成一致性及外部兼容检查见[契约与生成](docs/reference/stable-contracts.md#schema-sources-and-generation)。
- 文档以当前源码及协议为准；每条规则或流程只维护一个完整描述位置，其余保留必要摘要及链接。删除过时说明和重复论证，保留冻结契约及代码仍消费的历史证据。协议、CLI/环境变量、部署配置或硬契约变化须同步文档并执行 `make docs-check`。

## 项目硬契约

- 生产仅支持单 Controller、一个 PostgreSQL 18.x 数据库、一个 Signer 和一个专用 Relay，见[支持范围](docs/operations/production-deployment.md#support-scope)。
- 三层独立鉴权：HTTP 校验会话与 `Origin`，领域事务内复验身份、归属与状态，节点验证命令签名、`SessionGrantV1` 及连接所有权 fence。Go 无 Iroh，`transportd` 无数据库，`privd` 无网络、数据库及通用 Shell 表面；修改一层须保留其余层校验。
- 接受或派发不证明执行成功；`unknown` 先按原命令 ID `RECONCILE_ONLY` 幂等对账，保留 Agent journal 和签名 `privd` 回执。命令签名、语义哈希及回执转录统一使用 RFC 8949 确定性 CBOR，禁用 Protobuf 序列化字节及旧非 CBOR 格式，见[命令与恢复](docs/reference/stable-contracts.md#commands-and-recovery)。
- Goose 迁移遵循[数据库滚动基线与升级规则](docs/reference/stable-contracts.md#database)：owner 经 `--migrate-only` 在 PostgreSQL 会话咨询锁内验版本并迁移；Controller 以最小权限运行时角色只读校验迁移历史。禁止自动清库、改写 Goose 记录、为 pre-v2 形态增加兼容分支或双重哈希。
- 非密码学、非完整性场景禁用 SHA-256；启动及热路径禁止随历史增长的无界 `O(N)` 全量扫描。

## 极简测试

- 常规重构复用已有测试；仅为核心行为变化、真实缺陷，或高危的安全与数据不变量新增最小测试行为，优先更新现有测试并说明所防故障。
- 禁止胶水或纯透传、私有实现、UI 样式与渲染细节、无意义参数组合及同一行为跨层重复测试；保留独立安全边界及跨语言协议的必要覆盖。Shell/CI/部署脚本不用单元测试，以静态检查或必要构建烟测验证。
- 测试体量及测试/生产源码比例仅供观察，不作门禁；禁止为统计拆文件、压缩测试数据或删除必要覆盖。
- 单元测试禁用固定 `sleep`，改用 `testing/synctest`、`tokio::time::pause()` 或事件通知；测试循环禁反复生成 RSA 密钥或建删库。Go PostgreSQL 集成测试须标注 `//go:build integration`。

## 局部验证

- **L1（默认）**：仅检查受影响包、Crate、组件及必要核心行为，选择静态检查、编译、类型检查或 1–2 个已有局部测试；本次新增或修改的必要行为测试须实际运行。不测试未改动语言（跨语言协议覆盖按 L2 执行），不将全量验证作为实施前置门禁。
- **L2（按影响触发）**：共享协议、安全边界或跨模块行为变化时执行必要专项检查，其余由 Basic CI 按路径检查。
- **L3（人工或 Release Check）**：全量回归、容器及跨架构构建、安全扫描、发布资格检查不属于默认编码验证。
- 完整命令表见[验证指引](docs/development/release-checks.md#choose-the-validation-scope)。直接运行 `go`、`cargo`、`npm` 前在根目录 Bash 执行 `source scripts/env.sh`；Go 检查使用私有 `0700` `TMPDIR`。测试须单次非交互并设超时。
- 缺少已声明依赖或工具链时，可按锁文件或 `scripts/bootstrap.sh <profile>` 尝试一次安装；硬断网或权限不足则记录阻塞及待执行命令。禁止擅自升级依赖、重复安装或无限重试；验证失败先定位当前改动引入的问题，不擅修无关历史问题、不绕过门禁。

## 交付

- 常规改动完成最小本地检查后可直接 Commit `main`，经明确授权 Push `main`；PR、CI 失败恢复及禁止 force push 规则见[交付流程](docs/development/release-checks.md#development-and-delivery)。
- `Basic CI Result` 与 `Release Check` 均以候选 SHA 为准；正式发布须同一 SHA 的 Release Check 通过并经人工确认打标，见[发布策略](docs/development/release-checks.md#release-policy)。
- 节制共享宿主机构建与测试负载；收尾仅停止本次启动的进程、删除本次临时文件，测试临时目录不得放源码树。交付列出关键改动、实际检查结果及未验证项。

## Code Review Rules

- 依据正文硬契约及测试边界，仅报告具有明确触发路径和实际影响的缺陷、业务回归、安全问题、过度工程或必要验证缺口，重点检查跨事务及崩溃恢复窗口；格式、lint、生成一致性等机械检查交由现有 CI。
