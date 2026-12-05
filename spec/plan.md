# ACTX 技术实现计划（Plan）

> 本文档回答"**怎么做**"：将 [spec.md](spec.md) 的功能需求映射为架构、技术栈、数据模型与接口契约。
> 遵守 [constitution.md](constitution.md) 的技术栈基线与架构原则。细节展开见 [SDD.md](SDD.md)。

- 版本：v1.0（2026-12-05）

---

## 1. 架构方案

### 1.1 分层架构

```
接入层（可替换）                  核心层（稳定）                基础层
─────────────────            ─────────────────────       ─────────────
TUI        (internal/tui)     ACTX 调度 (agent/act.go)     model  (SSE 客户端)
exec       (internal/cli)     Session 采样循环             tools  (注册/路由)
App Server (internal/appserver) ContextManager / 记忆      sandbox(平台隔离)
Web SSE    (internal/sseweb)  SubAgent / 审批门禁           config (分层合并)
Electron   (app/front)  ───► protocol(事件/操作) ◄───       protocol / rollout / login
```

**依赖方向**：接入层 → protocol → agent → model/tools/sandbox → config。接入层之间互不依赖；核心层不反向依赖任何接入层。

### 1.2 核心并发设计

- `ACTX` 持有提交队列 `txSub`（cap 64）与事件队列 `rxEvent`（cap 256），后台 `submissionLoop` **串行**消费提交（spec E-5），`sendEvent` 以 `select` 监听发送与取消避免死锁（E-6）。
- 每 turn 使用 `context.WithCancel` 支持中断；审批等待挂起在 `approvalCh`（cap 1），随 turn 取消而退出。
- SubAgent 拥有独立 ContextManager 与 SessionID，可并发运行。

### 1.3 采样循环（ReAct）

`Session.runTurn`：拼装指令（System Prompt + 用户附加 + 工具描述）→ `ModelClient.Stream` 流式请求 → 增量转协议事件 → 有工具调用则经审批门禁执行后回填上下文并循环，否则结束 turn。API 400 关键词命中时降级为提示词工具模式，`toolsModeSwitched` 保证单会话仅一次。

## 2. 技术栈

| 项 | 选择 | 理由 |
|----|------|------|
| 语言 | Go 1.26 | 单二进制、跨平台（宪法 §2） |
| CLI | spf13/cobra | 子命令/标志成熟 |
| TUI | bubbletea + bubbles + lipgloss | MVU 模型适合事件驱动流式渲染 |
| Web | 标准库 net/http + SSE | 无框架依赖，符合低依赖原则 |
| 桌面 | Electron + pnpm（app/front） | 复用 Web 协议，跨平台 |
| ID | google/uuid + H-H1/snowflakeid | 会话/轮次链路标识 |

## 3. 数据模型

### 3.1 核心内存结构

| 结构 | 模块 | 说明 |
|------|------|------|
| `ContextManager{items []ResponseItem, version int}` | agent | 会话上下文；`Compact(summary, keepRecent)` 按项数压缩（保留 system 首项+摘要+尾部 N 条）；`Rollback(toIndex)` |
| `MemoryEntry{Key, Value, Session}` | agent | 长期记忆 KV，落盘 `~/.actx/memory.json` |
| `ToolRegistry{executors, order}` / `ToolRouter` | tools | 工具注册与分发；`ToolExecutor{Name, Spec, Handle}` |
| `ToolInvocation{... ApprovalCb}` / `ToolOutput` | tools | 调用入参（含审批回调）与出参 |
| `ErrorKind{RespondToModel, Fatal}` | tools | 错误分类：软重试 vs 中止 |

### 3.2 持久化数据

| 数据 | 位置 | 格式 |
|------|------|------|
| 用户/项目配置 | `~/.actx/config.json`、`.actx/config.json` | JSON（providers: base_url + models） |
| 凭据 | `~/.actx/auth.json` | JSON（API Key / OAuth） |
| 长期记忆 | `~/.actx/memory.json` | JSON 数组 |
| 会话持久化 | rollout 模块 | JSONL（接口已有，接线待完成） |
| 项目指令 | `AGENTS.md` | Markdown |
| 技能 | `~/.actx/skills/<name>/SKILL.md` | MD + YAML frontmatter(name/description) |

## 4. 接口契约

### 4.1 进程内（protocol 包）

- **Op（15 种）**：`user_input / interrupt / shutdown / exec_approval / patch_approval / compact / refresh_mcp_servers / reload_user_config / thread_rollback / clean_background_terminals / run_user_shell_command / resolve_elicitation / user_input_answer / request_permissions_response / dynamic_tool_response`。
- **Event（24 种）**：生命周期（session/turn）、输出增量（message/reasoning/exec output）、补丁、审批请求、token 计数、压缩、流错误、关闭、MCP。
- **链路 ID**：`SubmissionId → SessionId → ThreadId → TurnId → CallId`；所有事件必带 `SubmissionId`+`TurnID`。

### 4.2 App Server（stdio JSON-RPC 2.0）

- 客户端 → 服务端：提交 Op（对应上表），支持 `thread/state` 查询（返回 `activeTurn` 与历史 items）。
- 服务端 → 客户端：`item/*` 通知推送事件增量（`bridgeEvent` 桥接）。

### 4.3 Web SSE（cmd/actx-web / internal/sseweb）

| 路由 | 方法 | 语义 |
|------|------|------|
| `/api/sessions` | POST | 创建会话（从基础配置派生） |
| `/api/sessions/{id}/events` | GET | SSE 事件流（text/event-stream） |
| `/api/sessions/{id}/message` | POST | 提交用户消息 |
| `/api/sessions/{id}/interrupt` | POST | 中止当前轮次 |
| `/api/sessions/{id}/approval` | POST | 响应审批（批准/拒绝） |
| `/api/sessions/{id}/compact` | POST | 压缩上下文 |
| `/api/sessions/{id}` | DELETE | 关闭并释放会话 |

错误约定：会话不存在 404；参数非法 400；内部错误 500，事件流内以 `EvStreamError` 透出。

### 4.4 模型接入（model 包）

- 唯一依赖：Chat Completions HTTP API（`base_url` + `api_key` + `model`）。
- 流事件：`EventOutputTextDelta` / `EventReasoningDelta` / `EventOutputItemDone` / `EventCompleted(Usage)`。
- 工具传递双模式：API `tools` 参数；或 `BuildToolPrompt` 注入 system prompt + ` ```tool ` 代码块解析。

## 5. 关键设计决策（ADR 摘要）

| # | 决策 | 备选 | 理由 |
|---|------|------|------|
| D1 | 串行提交循环（单 session 单 Op） | 并发多 Op | 规避上下文竞争；单用户场景够用（E-5） |
| D2 | 错误回喂模型而非代码层重试 | 指数退避重试 | 让模型自主修正，保留用户可见性 |
| D3 | 按项数压缩上下文 | token 计数压缩 | 实现简单；token 版列入后续增强 |
| D4 | 审批阻塞等待而非跳过 | 异步回调式审批 | 保证"未批准不执行"红线（宪法 §4） |
| D5 | 双模式工具调用（API/提示词） | 仅 API 模式 | 覆盖不支持 function calling 的提供商（US-3） |
| D6 | 配置 JSON 而非 TOML/YAML | TOML | 减少依赖，与 `.actx/config.json` 现状一致 |

## 6. 风险与缓解

| 风险 | 影响 | 缓解 |
|------|------|------|
| 长会话撞上下文上限 | API 报错中断 | 提供 `/compact`；后续按 token 估算自动压缩 |
| 沙箱平台差异（Windows 受限令牌弱于 seccomp） | 隔离强度不一 | 文档明示各平台强度；审批门禁兜底 |
| 提示词模式解析模型输出不稳 | 工具调用失败 | 错误回喂模型修正；代码块格式严格校验 |
| rollout 持久化未完整接线 | 会话恢复不可用 | 列入 tasks.md 近期任务（T-3.2） |
| SSE 客户端断连 | 事件丢失感知 | 会话保持直到 DELETE；重连重新订阅事件流 |

## 7. 测试与验收策略

- **单元**：config 分层合并、applypatch 解析、tools 错误分类、降级关键词匹配。
- **集成**：内存假模型（脚本化 SSE 响应）驱动 runTurn 全流程，覆盖审批/沙箱/压缩路径。
- **冒烟**：三平台构建产物跑通"TUI 启动 → exec 单轮 → 审批流"（宪法 §6.4）。
- **协议**：sseweb 用 httptest 验证 7 个路由语义与 SSE 帧格式；appserver 用管道回环测试 JSON-RPC 往返。
