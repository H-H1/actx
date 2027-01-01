# actx-front — ACTX Electron 桌面端

本目录是一个无框架（原生 HTML/CSS/JS）的 Electron 桌面应用，作为本仓库 Go 项目 actx 的
`actx app-server`（JSON-RPC over stdio）前端。现代深色主题、无边框窗口、左右分栏布局。

## 界面预览

| 对话、附件与上下文标签 | @ 上下文引用（工作区文件搜索） |
| --- | --- |
| ![桌面端对话](../../docs/screenshots/desktop-chat.png) | ![上下文引用](../../docs/screenshots/desktop-context.png) |

| 命令执行审批卡片 | 外观设置 |
| --- | --- |
| ![审批卡片](../../docs/screenshots/desktop-approval.png) | ![外观设置](../../docs/screenshots/desktop-settings.png) |

## 功能

- 对话渲染：Markdown、思考过程折叠、命令执行 / 文件变更 / 工具调用卡片
- 审批卡片：`execCommandApproval` / `applyPatchApproval` 允许 / 拒绝
- 附件（+）：原生多选或拖入文件，输入框上方显示可移除标签；发送时文本文件内容以
  `<context>` 代码块附在消息之后（单文件上限 128KB，图片/二进制仅附路径）
- 上下文引用（@）：点击 @ 按钮或在输入框键入 `@` 打开工作区文件搜索面板，支持关键词筛选与键盘选择
- 上下文用量：token 用量圆环展示占用，点击圆环触发手动上下文压缩
- 多工作区、最近会话、模型管理与外观设置（明暗模式、强调色、字体、字号）

## 运行步骤

```powershell
# 安装依赖并启动（首次会下载 Electron，可能较慢）
cd app/front
pnpm install
pnpm start
```

`pnpm start` 会通过 `prestart` 钩子自动执行 [build-backend.js](./build-backend.js)：
在仓库根运行 `go build -o actx.exe ./cmd/actx`，且带增量判断——`actx.exe` 比
所有 `.go/.mod/.sum` 源文件新时跳过构建，重复启动秒开。无需手动先构建。

> 手动等价命令：`go build -o actx.exe ./cmd/actx`（在仓库根目录执行）。

- 应用启动时会 spawn `<repo>/actx.exe app-server` 子进程（JSONL over stdio）。
- 可用环境变量 `ACTX_BIN` 指定其他 actx 可执行文件路径，例如：

```powershell
$env:ACTX_BIN = "D:\some\other\actx.exe"; npm run start
```

- API Key 未配置时，`newConversation` 会返回错误——应用会弹错误条提示先运行 `actx login`。
- app-server 的 stderr 已透传到启动终端（主进程 console），便于排错。

## 文件结构

| 文件 | 说明 |
| --- | --- |
| `main.js` | 主进程：无边框窗口、窗口控制 IPC、app-server 子进程桥、JSON-RPC id 分发 |
| `preload.js` | contextBridge 暴露 `actx.rpc.*` / `actx.window.*`（contextIsolation: true） |
| `renderer/index.html` | 标题栏 + Sidebar + 主工作区 + 输入框 + 状态栏 结构 |
| `renderer/styles.css` | 手写深色主题（无依赖） |
| `renderer/app.js` | 渲染端逻辑：初始化握手、会话管理、对话渲染、审批卡片、模型下拉 |

## IPC 通道

| 通道 | 方向 | 说明 |
| --- | --- | --- |
| `rpc:request` | renderer → main (invoke) | `{method, params}` → Promise（主进程分配自增 id，按响应 `{id}` resolve） |
| `rpc:notify` | renderer → main | 发通知（如 `initialized`） |
| `rpc:respond` | renderer → main | 回复服务器发起的审批请求 `{"id":N,"result":{"decision":"accept"\|"decline"}}` |
| `rpc:notification` | main → renderer | 服务器推送的所有通知 + 审批请求（带 id） |
| `rpc:exit` | main → renderer | 子进程退出/spawn 失败 → 渲染端断线横幅 |
| `window:minimize / maximize / close` | renderer → main | 自定义标题栏窗口控制 |
| `window:maximized` | main → renderer | 同步最大化状态（切换 □ / 还原图标） |
| `app:info` | renderer → main (invoke) | 返回 `{repoRoot, binPath, platform}`，repoRoot 作为会话 cwd |
| `dialog:pick-files` | renderer → main (invoke) | 附件多选文件对话框，返回路径数组 |
| `file:inspect` | renderer → main (invoke) | 附件元数据（大小、类型、图片 data-url 缩略图） |
| `file:read-context` | renderer → main (invoke) | 发送时读取文件文本（上限 128KB；图片/二进制仅返回元数据） |
| `workspace:list-files` | renderer → main (invoke) | 列出工作区文件供 @ 上下文引用搜索 |

## actx app-server 协议速查（旧代 Electron 别名）

进程：`actx.exe app-server`。stdin 写 JSONL、stdout 读 JSONL；请求带 `id`，响应 `{id, result|error}`；
通知 `{method, params}`（无 jsonrpc 头）。

| 方向 | 方法 | 说明 |
| --- | --- | --- |
| C→S 请求 | `initialize {clientInfo}` | 初始化握手；未初始化前请求会被拒（-32000 "Not initialized"） |
| C→S 通知 | `initialized {}` | 握手完成通知 |
| C→S 请求 | `newConversation {cwd}` | → `{conversationId, model, reasoningEffort}`；API Key 未配置时报错 |
| C→S 请求 | `sendUserTurn {conversationId, items:[{type:"text",text}]}` | → result null，随后推回通知序列 |
| C→S 请求 | `interruptConversation {conversationId}` | → `{}`，打断当前轮 |
| C→S 请求 | `model/list {}` | → `{data:[{id, model, displayName, supportedReasoningEfforts, defaultReasoningEffort, isDefault}]}` |
| S→C 通知 | `turn/start {conversationId, turnId}` | 轮次开始 |
| S→C 通知 | `item/started` / `item/completed {conversationId, turnId, item}` | item.type ∈ `agentMessage{id,text}` / `agentReasoning{id,text}` / `commandExecution{id,command:[],aggregatedOutput,exitCode,status:{type}}` / `fileChange{id,changes:[{path,kind}],aggregatedOutput,status:{type}}` |
| S→C 通知 | `turn/completed {conversationId, turnId}` | 轮次完成 |
| S→C 通知 | `turn/failed {conversationId, turnId, error:{message}}` | 轮次失败 |
| S→C 通知 | `turn/aborted {conversationId, turnId, reason}` | 用户中断 |
| S→C 通知 | `error {message}` | 全局错误 |
| S→C 请求 | `execCommandApproval {conversationId, callId, command:[], cwd}` | 审批请求，客户端回 `{"id":N,"result":{"decision":"accept"\|"decline"}}` |
| S→C 请求 | `applyPatchApproval {conversationId, callId, fileChanges:{path:{changeKind,diff}}}` | 同上 |

## 已知占位项

- 插件 Tab：仅高亮切换 + 空内容占位面板。
- 「需要我」「搜索」：toast 占位。
- 麦克风：toast 占位。
- 自动审批下拉：仅 UI 状态，不改变服务端审批策略。
- 模型下拉：数据来自 `model/list`，选中仅显示用。
- 工作区项目切换 / 最近文件 / 底部功能矩阵（Repo Wiki 等）：占位数据 + toast。
- 会话历史点击切换：仅高亮与状态点，历史消息暂不回显。
