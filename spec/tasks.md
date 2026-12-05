# ACTX 任务拆解清单（Tasks）

> 将 [plan.md](plan.md) 的方案拆解为可执行、可验证的任务项。
> 约定：`[x]` 已完成（当前代码库已实现的基线）；`[ ]` 待办。每项任务附验证方式。
> 优先级：P0 = 阻塞发布；P1 = 重要；P2 = 增强。

---

## 阶段 0：工程基线

- [x] **T-0.1** 初始化 Go module（github.com/H-H1/actx）与目录骨架 `cmd/` + `internal/`（P0）
  验证：`go build ./...` 通过。
- [x] **T-0.2** Makefile：`build` / `fmt` / `vet` / `test` 目标（P0）
  验证：四个 make 目标均可用。
- [x] **T-0.3** Dockerfile 与 .dockerignore（P2）
  验证：镜像可构建，Web 形态容器内可访问。
- [x] **T-0.4** README.md 使用文档（P0）
  验证：新用户按文档 3 步内跑通首个任务（spec 成功指标 1）。

## 阶段 1：配置与协议层

- [x] **T-1.1** `internal/protocol`：24 种 Event、15 种 Op、四级链路 ID（Session/Thread/Turn/Call）结构定义（P0）
  验证：JSON 序列化往返测试；所有事件携带 SubmissionId/TurnId。
- [x] **T-1.2** `internal/config`：五层配置合并（默认值→用户→项目→凭据→CLI 标志），含 ApprovalPolicy 四档、SandboxPolicy 三档（P0）
  验证：单元测试覆盖优先级冲突用例（US-3 验收 2）。
- [x] **T-1.3** `internal/config`：System Prompt 常量（中英双语）与 UserInstructions 追加机制（P0）
  验证：会话构造后首条消息为 system 且含 Base+User 拼接结果。
- [x] **T-1.4** `internal/login`：API Key / OAuth 登录、登出、凭据缓存 auth.json、doctor 诊断（P0）
  验证：`login` → `doctor` 报告健康；`logout` 后凭据文件删除。
- [x] **T-1.5** `internal/skills`：SKILL.md 加载（YAML frontmatter）与 `$技能名` 注入（P2）
  验证：提及技能名后，下一轮 system prompt 含技能全文（US-8 验收 3）。

## 阶段 2：模型接入层

- [x] **T-2.1** `internal/model`：Chat Completions 客户端，SSE 流解析（text delta / reasoning delta / item done / completed+usage）（P0）
  验证：假 SSE 服务端单测，事件顺序与字段断言（US-2 验收 2 依赖）。
- [x] **T-2.2** 多 Provider 配置：`model_providers` 的 base_url + models 列表，`-m` / `-p` / `--base-url` 覆盖（P0）
  验证：切换 provider 后请求地址与模型名正确（US-3 验收 1）。
- [x] **T-2.3** 工具双模式：API `tools` 参数与 `BuildToolPrompt` 提示词注入（P1）
  验证：两种模式下模型均能表达工具调用意图。

## 阶段 3：Agent 核心

- [x] **T-3.1** `ACTX` 调度器：SQ(64)/EQ(256) 双通道、submissionLoop 串行消费、优雅关闭（P0）
  验证：并发提交多 Op 不交错；关闭时不死锁（E-5/E-6）。
- [x] **T-3.2** `Session.runTurn` 采样循环：流式请求→事件转换→工具调用→回填→循环（P0）
  验证：集成测试用假模型走完"多轮工具调用"任务。
- [x] **T-3.3** `ContextManager`：Append / Compact（system 首项+摘要+尾部 N 条）/ Rollback / version（P0）
  验证：压缩后首项仍为 system 且含摘要；最近一轮工具结果保留（E-9）。
- [x] **T-3.4** `MemoryStore`：memory.json 读写 Set/Get/Delete/All，文件缺失静默初始化（P1）
  验证：跨"会话"实例读写一致（US-6）。
- [x] **T-3.5** SubAgent：独立 ContextManager/SessionID，Run 阻塞至完成，Cancel 取消（P2）
  验证：并发两个 SubAgent 上下文互不污染。
- [ ] **T-3.6** rollout 会话持久化完整接线：turn 事件落盘 JSONL、`list`/`delete`/`resume` 可用（P1，plan §6 已识别风险）
  验证：`resume` 后上下文还原，可继续对话（US-5 验收 2）。
- [ ] **T-3.7** 上下文自动压缩触发：token 估算累计，超阈值自动 Compact 并发 `EvContextCompacted`（P2）
  验证：注入超长对话后自动出现压缩事件且系统指令保留。

## 阶段 4：工具与安全

- [x] **T-4.1** `ToolRegistry`/`ToolRouter`：确定性顺序注册、Dispatch、未知工具 Fatal（P0）
  验证：未知工具返回 Fatal 且轮次中止（E-3 部分覆盖）。
- [x] **T-4.2** `shell` 工具：命令执行、`timeout_ms` 超时、输出增量事件（P0）
  验证：超时命令被终止且超时结果回喂（E-4）。
- [x] **T-4.3** `apply_patch`：补丁解析与应用，上下文不匹配报冲突不部分写入（P0）
  验证：构造冲突补丁断言失败路径（E-7）。
- [x] **T-4.4** `web_search` 工具与特性开关（P1）
  验证：开关关闭时工具不出现在 Spec 列表。
- [x] **T-4.5** 审批门禁：`requestApproval` 阻塞等待 approvalCh，拒绝结果回喂模型（P0）
  验证：拒绝路径下命令未执行且模型收到拒绝原因（US-4 验收 1；宪法红线）。
- [x] **T-4.6** `sandbox`：none / macos-seatbelt / linux-seccomp / windows-restricted-token 四平台实现（P0）
  验证：read-only 策略下写操作被拦截（US-4 验收 2）。
- [x] **T-4.7** 错误分类 `ErrorKind`：RespondToModel vs Fatal（P0）
  验证：两类错误的轮次行为差异测试（D2）。
- [x] **T-4.8** API→提示词模式自动降级：关键词匹配 + toolsModeSwitched 单次限制（P1）
  验证：回归测试断言仅降级一次且用户收到通知（US-3 验收 3）。
- [ ] **T-4.9** SecurityChecker 扩展点：ToolInvocation 参数危险模式规则匹配，命中强制升级审批（P2）
  验证：危险命令样例触发升级审批而非直接执行。

## 阶段 5：接入层

- [x] **T-5.1** `internal/cli`：cobra 命令树（默认 TUI / exec / app-server / login / logout / list / delete / resume / doctor / version）与全局标志（P0）
  验证：`--help` 输出与 README 命令表一致。
- [x] **T-5.2** `exec` 非交互模式：单轮执行 + `--json` JSONL 事件输出（P0）
  验证：JSONL 可被 jq 逐行解析，失败非零退出码（US-2）。
- [x] **T-5.3** `internal/tui`：Bubble Tea 界面，流式渲染 message/reasoning/exec 增量，状态行 Token 展示（P0）
  验证：冒烟——启动、对话一轮、中断（US-1）。
- [x] **T-5.4** TUI 斜杠命令 16 个（help/clear/compact/model/init/diff/review/status/approvals/new/undo/logout/mcp/mention/skills/quit）（P1）
  验证：逐个执行无 panic；`/status` 展示策略与占用（US-8 验收 1）。
- [x] **T-5.5** `internal/appserver`：stdio JSON-RPC 2.0，Op 提交 + `item/*` 通知桥接 + thread/state 查询（P1）
  验证：管道回环测试完成 提交→事件→审批 往返（US-7 验收 1）。
- [x] **T-5.6** `internal/sseweb` + `cmd/actx-web`：7 个 REST 路由 + SSE 事件流 + 内嵌测试页（P1）
  验证：httptest 覆盖各路由语义；浏览器创建会话并收到 SSE（US-7 验收 2）。
- [x] **T-5.7** Electron 桌面客户端（app/front：main/preload，pnpm）（P2）
  验证：桌面端通过协议完成一轮对话与审批（US-7 验收 4）。
- [x] **T-5.8** 计划模式（planMode：仅规划不执行）（P2）
  验证：计划模式下无任何工具执行事件。

## 阶段 6：质量与发布

- [x] **T-6.1** 单元测试基线：config / applypatch / tools 错误分类（P0）
  验证：`make test` 全绿。
- [ ] **T-6.2** 集成测试：内存假模型驱动 runTurn，覆盖审批/沙箱/压缩/降级路径（P1）
  验证：CI 中作为必需检查。
- [ ] **T-6.3** 协议测试：sseweb 路由与 SSE 帧格式、appserver JSON-RPC 回环（P1）
  验证：契约变更时测试失败提醒同步文档。
- [ ] **T-6.4** 三平台冒烟清单与记录（Windows/macOS/Linux：TUI 启动、exec 单轮、审批流）（P1，宪法 §6.4）
  验证：发布说明附冒烟结果。
- [ ] **T-6.5** 观测增强：事件流落盘 `~/.actx/trace/<session>.jsonl` 钩子（P2）
  验证：一轮任务后 trace 文件可完整还原过程（spec §6 可观测需求）。
- [ ] **T-6.6** 文档同步：SDD.md / plan.md 与实现对齐检查（每次发布前）（P1）
  验证：文档中的接口/事件清单与 protocol 包定义 diff 为空。

---

## 依赖关系

```
T-0.x → T-1.x → T-2.x → T-3.x → T-4.x → T-5.x → T-6.x
T-3.6（rollout 接线）阻塞 T-5.1 中 list/delete/resume 的真实验证
T-4.9 依赖 T-4.5 的审批通道（复用 requestApproval 升级路径）
```

## 近期优先级建议

1. **T-3.6 rollout 持久化接线**（唯一 P0 级功能缺口，影响 US-5）；
2. **T-6.2 集成测试**（保护核心循环不被回归）；
3. **T-6.4 三平台冒烟**（发布前置条件）；
4. **T-4.9 SecurityChecker**（安全增强，宪法 §4 的自然延伸）。
