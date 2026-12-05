# ACTX 项目宪法（Constitution）

> 本文档定义 ACTX 项目**长期有效的全局约束**。所有 spec / plan / tasks 以及代码变更都必须遵守本文档；与本文档冲突的方案需要先修订本文档并说明理由。

- 版本：v1.0（2026-12-05）
- 修订规则： constitution 的修改属于重大决策，需在提交信息中显式说明修订理由。

---

## 1. 产品定位约束

1. **单用户本地优先**：ACTX 是个人开发者本地工具，不是多租户 SaaS。任何设计不得为多租户/云服务引入复杂度（如租户隔离、计费系统），除非宪法修订。
2. **单二进制 / 低依赖**：核心产物是单一可执行文件（`actx`），除 Go 标准库与既有依赖（cobra、bubbletea 等）外，不得引入重量级运行时依赖（数据库、消息队列、JVM 等）。
3. **模型无关**：只依赖 Chat Completions 兼容 HTTP API，不得绑定任何单一厂商的私有协议；不得在核心代码中出现针对特定 Provider 的硬编码业务逻辑（协议差异在 model 接入层适配）。

## 2. 技术栈基线

| 领域 | 基线 | 变更条件 |
|------|------|---------|
| 语言 | Go 1.26+ | 需同步更新 go.mod、Makefile、CI |
| CLI 框架 | spf13/cobra | 不引入第二套 CLI 框架 |
| TUI | charmbracelet/bubbletea + bubbles + lipgloss | — |
| 桌面客户端 | Electron（app/front） | 前端包管理使用 pnpm |
| 协议 | stdio JSON-RPC 2.0（App Server）、REST + SSE（Web） | 新增接入形态需新增 plan |
| 配置格式 | JSON（`.actx/config.json`） | 新配置字段必须带默认值，向后兼容 |

## 3. 架构原则

1. **接入层与核心分离**：TUI / exec / App Server / Web SSE 只能通过 `internal/protocol` 定义的事件与操作和 Agent 核心通信，不得绕过 `internal/agent` 直接操作模型客户端或工具执行器。
2. **协议集中定义**：所有 Event / Op 类型集中定义在 `internal/protocol`，新增事件必须同时提供结构化字段（携带 TurnId / CallId 等链路 ID），禁止在接入层私自拼装非协议事件。
3. **配置分层合并**：内置默认值 → 用户配置 → 项目配置 → 凭据缓存 → CLI 标志，后层覆盖前层；新增配置项必须声明所在层级与默认值。
4. **扩展点优先**：新增能力（如模型降级链、结果缓存、危险命令拦截）优先以独立组件包裹既有接口（ModelClient / ToolRouter / ContextManager），不得侵入式修改核心循环。

## 4. 安全红线（不可妥协）

1. **审批门禁不可绕过**：任何代码路径都不得跳过 `ApprovalPolicy` 的审批等待；未获批准的命令/补丁**不得执行**。沙箱失败自动升级审批是唯一合法的"绕行"路径。
2. **沙箱默认收紧**：新增功能不得把默认沙箱策略放宽；`danger-full-access` 只能由用户显式指定。
3. **不伪造内容**：System Prompt 与代码注释中禁止出现"编造文件内容/命令输出"类行为；错误必须分类回喂模型或中止，不得吞掉伪造成功。
4. **凭据安全**：API Key / OAuth token 只能存于 `~/.actx/auth.json` 或环境变量，禁止写入日志、事件流或会话持久化文件。

## 5. 编码与工程规范

1. **Go 代码**：提交前必须通过 `make fmt`、`make vet`、`make test`；导出符号需有注释；错误必须处理或显式注释忽略原因。
2. **最小变更**：修改遵循"外科手术式"原则，不顺手重构、不加未被要求的抽象与配置项。
3. **注释语言**：面向用户的提示信息、文档使用中文；标识符、日志键使用英文。
4. **文档同步**：影响架构、接口、配置的行为变更必须同步更新 README.md / SDD.md 对应章节。
5. **依赖新增**：每个新的第三方依赖需在 PR 描述中说明理由与替代方案。

## 6. 质量要求

1. `internal/tools`、`internal/config`、`internal/applypatch` 等纯逻辑模块的关键路径需有单元测试。
2. 每个内置工具（shell / apply_patch / web_search）必须有错误分类行为测试（RespondToModel vs Fatal）。
3. 降级逻辑（API→提示词模式）必须有回归测试，保证单会话只降级一次。
4. 发布前 `make build` 产物在 Windows / macOS / Linux 至少在一平台实测通过冒烟用例（TUI 启动、exec 单轮、审批流）。

## 7. 非目标（Non-Goals）

以下内容明确**不在**当前项目范围内，出现相关需求时应拒绝或引导至扩展点设计：

- 多租户、计费、配额管理
- 语义缓存 / 向量检索 / RAG（MemoryStore 保持简单 KV）
- 分布式部署、任务队列（Celery/RabbitMQ）、Webhook 回调
- GUI 富客户端内嵌终端模拟器以外的重型 IDE 功能
