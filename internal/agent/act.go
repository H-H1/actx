// Package agent implements the core ACTX agent loop. It provides the ACTX
// 包 agent 实现了核心 ACTX 代理循环。它提供 ACTX 结构体作为提交操作和接收事件的主要接口，
// struct as the main interface for submitting operations and receiving events,
// 由后台提交循环驱动代理的轮次周期。
// backed by a background submission loop that drives the agent turn cycle.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/H-H1/actx/internal/config"
	"github.com/H-H1/actx/internal/model"
	"github.com/H-H1/actx/internal/protocol"
	"github.com/H-H1/actx/internal/rollout"
	"github.com/H-H1/actx/internal/skills"
	"github.com/H-H1/actx/internal/tools"
)

// ACTX is the high-level interface to the agent. Callers submit operations
// ACTX 是代理的高级接口。调用者通过 Submit 提交操作并通过 NextEvent 消费结果。
// via Submit and consume results via NextEvent. A background goroutine
// 后台 goroutine（提交循环）处理操作并发出事件。
// (the submission loop) processes operations and emits events.
type ACTX struct {
	txSub    chan protocol.Submission
	rxEvent  chan protocol.Event
	session  *Session
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	planMode bool
}

// SetPlanMode enables or disables plan mode. In plan mode, the agent
// only proposes actions without executing them.
// SetPlanMode 启用或禁用计划模式。在计划模式下，代理只提出行动建议而不执行。
func (c *ACTX) SetPlanMode(enabled bool) {
	c.planMode = enabled
	if c.session != nil {
		c.session.SetPlanMode(enabled)
	}
}

// IsPlanMode returns whether plan mode is currently active.
// IsPlanMode 返回计划模式是否当前处于活动状态。
func (c *ACTX) IsPlanMode() bool {
	return c.planMode
}

// ACTXArgs holds the parameters needed to spawn a ACTX instance.
// ACTXArgs 保存启动一个 ACTX 实例所需的参数。
type ACTXArgs struct {
	Config      *config.Config
	APIKey      string
	BaseURL     string
	ModelClient *model.ModelClient
	Registry    *tools.ToolRegistry
	Logger      *slog.Logger
	// ThreadID, when set, is used as the session's thread id instead of a
	// freshly generated one — the appserver passes the client-saved
	// conversation id here so the per-thread log file
	// (~/.ACTX/logs/<id>.log) can be located by the id the frontend stores.
	// ThreadID 非空时作为会话线程 id（不再重新生成）——appserver 传入
	// 客户端保存的会话 id，使按线程的日志文件（~/.ACTX/logs/<id>.log）
	// 能用前端保存的 id 定位。
	ThreadID string
	// History, when set, seeds the conversation context with previously
	// persisted items before the onAppend rollout hook is installed, so
	// restored history is neither re-sent to the recorder nor lost from
	// the model input. Used by thread/resume to continue a conversation
	// across app-server restarts.
	// History 非空时在安装 onAppend rollout 钩子之前，用先前持久化的
	// 条目预置对话上下文，使恢复的历史既不会重复写入记录器，也不会从
	// 模型输入中丢失。thread/resume 用它跨 app-server 重启续接对话。
	History []protocol.ResponseItem
}

// RegisterBuiltinTools registers all built-in tools into the given registry:
// shell, apply_patch, and web_search/web_fetch (live web search and page
// fetching via the DeepSeek Search/Fetch APIs, using the same API key and
// base URL as the model client). Entry points that build their own registry
// must call this so the tool set stays consistent across TUI/exec/appserver.
// RegisterBuiltinTools 向给定注册表注册全部内置工具：shell、apply_patch，
// 以及 web_search/web_fetch（通过 DeepSeek Search/Fetch API 进行联网搜索
// 与网页抓取，复用模型客户端的 API 密钥与基础 URL）。自行构建注册表的
// 入口必须调用此函数，以保证 TUI/exec/appserver 的工具集一致。
func RegisterBuiltinTools(registry *tools.ToolRegistry, apiKey, baseURL string) {
	// shell: execute commands under sandbox/approval constraints.
	// shell：在沙箱/审批约束下执行命令。
	registry.Register(NewShellTool())
	// apply_patch: apply structured file edits.
	// apply_patch：应用结构化的文件补丁修改。
	registry.Register(NewApplyPatchTool())
	// get_time: current date and time.
	// get_time：当前日期和时间。
	registry.Register(NewGetTimeTool())
	// web_search: search the web for real-time information.
	// web_search：联网搜索实时信息。
	registry.Register(NewWebSearchTool(apiKey, baseURL))
	// web_fetch: fetch a single page as Markdown.
	// web_fetch：抓取单个网页并返回 Markdown。
	registry.Register(NewWebFetchTool(apiKey, baseURL))
}

// updateWebToolCredentials refreshes the provider credentials used by the
// web_search/web_fetch tools after a hot settings swap. Tools without
// credentials (or missing from the registry) are skipped silently.
// updateWebToolCredentials 在设置热替换后刷新 web_search/web_fetch 工具
// 使用的供应商凭证。无凭证或不在注册表中的工具静默跳过。
func updateWebToolCredentials(registry *tools.ToolRegistry, apiKey, baseURL string) {
	for _, name := range []protocol.ToolName{"web_search", "web_fetch"} {
		exec, ok := registry.Get(name)
		if !ok {
			continue
		}
		if c, ok := exec.(interface{ setCredentials(apiKey, baseURL string) }); ok {
			c.setCredentials(apiKey, baseURL)
		}
	}
}

// buildModelClient constructs a ModelClient bound to the given provider
// endpoint and config's model, with provider extra params and reasoning
// preferences applied.
// buildModelClient 构建绑定到指定供应商端点与 config 模型的 ModelClient，
// 并应用供应商额外参数与推理偏好。
func buildModelClient(apiKey, baseURL string, cfg *config.Config) *model.ModelClient {
	client := model.NewModelClient(apiKey, cfg.Model, baseURL)
	applyClientParams(client, cfg)
	return client
}

// applyClientParams copies provider extra params and reasoning preferences
// from the config onto an existing client (used on hot-swap too).
// applyClientParams 把 config 中的供应商额外参数与推理偏好复制到已有客户端
// （热更新同样使用）。
func applyClientParams(client *model.ModelClient, cfg *config.Config) {
	// Provider-specific top-level request fields (e.g. reasoning knobs)
	// from providers.json ride along on every request.
	// providers.json 中供应商特有的顶层请求字段（如推理参数）随每个请求发送。
	client.SetExtraParams(cfg.ModelExtraParams)
	// Model-level reasoning effort (low/medium/high) overrides per-turn
	// defaults on both wire formats.
	// 模型级推理强度（low/medium/high）在两种传输格式上覆盖按轮次默认值。
	client.SetReasoningEffort(cfg.ModelReasoningEffort)
	// Reasoning summary preference rides on the reasoning object too.
	// 推理摘要偏好同样随 reasoning 对象发送。
	client.SetReasoningSummary(cfg.ModelReasoningSummary)
}

// Spawn creates a new ACTX instance and starts the background submission loop.
// Spawn 创建一个新的 ACTX 实例并启动后台提交循环。
// The caller is responsible for providing a configured ModelClient and a
// 调用者负责提供已配置的 ModelClient 以及已注册所有所需工具的 ToolRegistry。
// ToolRegistry with all desired tools registered.
func Spawn(args ACTXArgs) (*ACTX, error) {
	// Config is mandatory: it carries model name, policies, instructions,
	// cwd, and writable roots.
	// Config 是必需的：它携带模型名、策略、系统提示词、工作目录、
	// 可写根目录。
	if args.Config == nil {
		return nil, fmt.Errorf("config is required")
	}
	// If no pre-built ModelClient was supplied, construct one from the
	// API key; an API key is then mandatory.
	// 如果没有提供预构建的 ModelClient，则用 API 密钥构建一个；
	// 此时 API 密钥是必需的。
	if args.ModelClient == nil {
		if args.APIKey == "" {
			return nil, fmt.Errorf("either ModelClient or APIKey must be provided")
		}
		// Build an OpenAI-compatible streaming client bound to the
		// configured model and endpoint, speaking the Responses API.
		// 构建绑定到所配置模型与端点的 OpenAI 兼容流式客户端，
		// 使用 Responses API 传输格式。
		args.ModelClient = buildModelClient(args.APIKey, args.BaseURL, args.Config)
	} else {
		applyClientParams(args.ModelClient, args.Config)
	}
	// Fall back to an empty registry if none was provided.
	// 如果未提供注册表，则回退到空注册表。
	if args.Registry == nil {
		args.Registry = tools.NewToolRegistry()
	}
	// Register built-in tools if registry is empty.
	// 如果注册表为空，注册内置工具。
	if len(args.Registry.List()) == 0 {
		RegisterBuiltinTools(args.Registry, args.APIKey, args.BaseURL)
	}
	// Default to the standard structured logger.
	// 默认使用标准结构化日志器。
	if args.Logger == nil {
		args.Logger = slog.Default()
	}

	// Root context: cancelling it stops the submission loop and releases
	// every blocked channel operation inside the agent (event sends,
	// approval waits).
	// 根 context：取消它会停止提交循环，并解除代理内部所有阻塞的
	// 通道操作（事件发送、审批等待）。
	ctx, cancel := context.WithCancel(context.Background())

	// Load skills from ACTXHome so their catalog can be rendered into the
	// system prompt. Failures are non-fatal: the session just runs without
	// the skill section.
	// 从 ACTXHome 加载技能，其清单会渲染进系统提示词。加载失败不视为
	// 致命错误：会话只是不带技能段运行。
	loadedSkills, err := skills.Load(args.Config.ACTXHome)
	if err != nil {
		args.Logger.Warn("load skills", "error", err)
	}

	// ACTX is the public facade: two channels plus a cancel handle.
	// txSub (cap 64) receives submissions; rxEvent (cap 256) emits events.
	// ACTX 是对外门面：两条通道加一个取消句柄。
	// txSub（容量 64）接收提交；rxEvent（容量 256）发出事件。
	ACTX := &ACTX{
		txSub:   make(chan protocol.Submission, 64),
		rxEvent: make(chan protocol.Event, 256),
		cancel:  cancel,
	}

	// Session holds the per-conversation runtime state. txSub and rxEvent
	// are SHARED with ACTX so both sides operate the same pipes.
	// Session 保存单条会话的运行时状态。txSub 与 rxEvent 与 ACTX
	// 共享，双方操作同一条管道。
	session := &Session{
		// Fresh session id; the thread id reuses the caller-supplied one
		// (the saved conversation id) when present so logs and archives
		// key off the same identifier.
		// 会话 id 重新生成；线程 id 在调用方提供时（已保存的会话 id）
		// 沿用之，使日志与存档使用同一标识。
		id: protocol.NewSessionId(),
		// Runtime configuration snapshot (policies, model, instructions).
		// 运行时配置快照（策略、模型、系统提示词）。
		config: args.Config,
		// Model API client used by runTurn for SSE streaming.
		// runTurn 用于 SSE 流式请求的模型 API 客户端。
		client: args.ModelClient,
		// Tool registry whose Specs() are exposed to the model.
		// 工具注册表，其 Specs() 会暴露给模型。
		registry: args.Registry,
		// Router that dispatches tool calls to executors.
		// 把工具调用分发给执行器的路由器。
		router: tools.NewToolRouter(args.Registry),
		// Structured logger for session-level diagnostics.
		// 会话级诊断用的结构化日志器。
		logger: args.Logger,
		// Session lifetime context (same root the facade cancels).
		// 会话生命周期 context（与门面取消的是同一个根）。
		ctx: ctx,
		// Shared channels wired into the ACTX facade.
		// 与 ACTX 门面接通的共享通道。
		txSub:   ACTX.txSub,
		rxEvent: ACTX.rxEvent,
		// Buffered approval response pipe (cap 1): requestApproval blocks
		// reading it until handleApproval writes a verdict.
		// 带缓冲的审批应答管道（容量 1）：requestApproval 阻塞读它，
		// 直到 handleApproval 写入裁决结果。
		approvalCh: make(chan approvalResponse, 1),
		// Skills loaded above for prompt catalog rendering.
		// 上面加载的技能，用于渲染提示词技能清单。
		skills: loadedSkills,
	}
	// Thread id: reuse the caller-supplied id (the saved conversation id)
	// when present so the per-thread log file is locatable by it; only
	// generate a fresh one otherwise.
	// 线程 id：调用方提供时（已保存的会话 id）沿用之，使日志文件可由
	// 该 id 定位；否则才新生成。
	if args.ThreadID != "" {
		session.threadID = protocol.ThreadId(args.ThreadID)
	} else {
		session.threadID = protocol.NewThreadId()
	}
	// ContextManager stores the conversation history; its first item is
	// the system message built from BaseInstructions.
	// ContextManager 存储对话历史；其首项是由 BaseInstructions
	// 构建的 system 消息。
	session.context = NewContextManager(args.Config.BaseInstructions)
	// Seed restored history (thread/resume) BEFORE installing the rollout
	// hook, so the persisted items land in the context without being
	// re-recorded into a fresh rollout file.
	// 在安装 rollout 钩子之前灌入恢复的历史（thread/resume），使持久化
	// 条目进入上下文但不会被重复写入新的 rollout 文件。
	for _, item := range args.History {
		// The base system prompt is already installed by NewContextManager
		// (and sent via Instructions at request time). Compacted rollouts
		// written by older builds may carry a copy of it; drop that copy.
		// Legacy summaries were stored as system messages: convert them to
		// developer role so the model input serialization includes them.
		// 基础系统提示词已由 NewContextManager 安装（并在请求时经
		// Instructions 发送），旧版本压缩 rollout 携带的副本直接丢弃。
		// 旧版摘要保存为 system 消息，这里转成 developer 角色，确保模型
		// 输入序列化时会包含它。
		if item.IsMessage() && item.Role == "system" {
			if strings.HasPrefix(item.GetText(), "Previous conversation summary:") {
				item.Role = "developer"
			} else {
				continue
			}
		}
		session.context.Append(item)
	}
	// Rollout recorder: persists every subsequently appended item to
	// <ACTXHome>/rollouts/<threadID>.json. The hook is installed
	// after history seeding (above) and fires outside the context lock.
	// Save failures are non-fatal: the log keeps running, persistence
	// just lags.
	// rollout 记录器：把此后每个追加的条目持久化到
	// <ACTXHome>/rollouts/<threadID>.json。钩子在灌入历史（上
	// 述）之后安装，并在上下文锁外触发。保存失败不视为致命错误：
	// 日志照常运行，只是持久化滞后。
	if args.Config.ACTXHome != "" {
		now := time.Now()
		session.rollout = rollout.NewRecorder(
			filepath.Join(args.Config.ACTXHome, "rollouts"),
			rollout.SessionMeta{
				SessionID: protocol.SessionId(session.threadID),
				ThreadID:  session.threadID,
				Model:     args.Config.Model,
				Provider:  args.Config.ModelProvider,
				Cwd:       args.Config.Cwd,
				CreatedAt: now,
				UpdatedAt: now,
				Platform:  runtime.GOOS + "/" + runtime.GOARCH,
				Config:    args.Config,
			})
		session.context.SetOnAppend(func(item protocol.ResponseItem) {
			session.rollout.Record(item)
			_ = session.rollout.Save()
		})
	}
	// Per-thread model I/O log under ~/.ACTX/logs/<threadID>.log: one file
	// per conversation (window/task), keyed by the thread id alone so a
	// restart that re-opens the same conversation appends to the same file.
	// Nil (and silently skipped) if the file cannot be created.
	// 按线程划分的模型输入输出日志，位于 ~/.ACTX/logs/<threadID>.log：
	// 每段对话（窗口/任务）一个文件，仅以线程 id 为键，因此重启后重新
	// 打开同一段对话会续写同一个文件。文件无法创建时为 nil（写入被
	// 静默跳过）。
	session.turnLog = NewTurnLogger(session.threadID, args.Config.ACTXHome)
	// Snapshot the active config (model/provider/baseURL/api style/
	// policies) into the turn logger so every "[request body]" section is
	// preceded by a "[config]" section — wiring mistakes become obvious
	// when reading the log.
	// 把当前生效配置（模型/供应商/baseURL/协议/策略）的快照注入轮次
	// 日志器，使每段 "[request body]" 上方都有 "[config]" 段——读日志
	// 时接线错误一目了然。
	setTurnLogConfig(session.turnLog, args.Config, args.BaseURL)
	// Log the exact wire request body of every model call into the thread
	// log (see TurnLogger.LogRequestBody).
	// 把每次模型调用的确切线上请求体记入线程日志（见 TurnLogger.LogRequestBody）。
	args.ModelClient.SetRequestTrace(session.turnLog.LogRequestBody) // Link the session into the facade.
	// 把 session 挂到门面上。
	ACTX.session = session

	// Emit session configured event so consumers learn the active model
	// and provider before the first turn starts.
	// 发出会话配置完成事件，让消费方在首轮开始前得知当前生效的
	// 模型与服务商。
	session.sendEvent(protocol.SessionConfiguredEvent(args.Config.Model, args.Config.ModelProvider))

	// Start the submission loop.
	// 启动提交循环。
	ACTX.wg.Add(1)
	go ACTX.submissionLoop(ctx)

	return ACTX, nil
}

// Submit sends an operation to the agent. It returns the submission ID that
// Submit 向代理发送一个操作。它返回将附加到结果事件中的提交 ID。
// will be attached to resulting events. This method blocks if the submission
// 如果提交队列已满，此方法会阻塞。
// queue is full.
func (c *ACTX) Submit(op protocol.Op) protocol.SubmissionId {
	// Wrap the op in a Submission carrying a fresh unique ID.
	// 把 Op 包装成带全新唯一 ID 的 Submission。
	sub := protocol.Submission{
		ID: protocol.NewSubmissionId(),
		Op: op,
	}
	// Enqueue; blocks if the 64-slot queue is full (backpressure).
	// 入队；若 64 格队列已满则阻塞（背压）。
	c.txSub <- sub
	// Return the ID so callers can correlate events with this submission.
	// 返回 ID，调用方可据此把事件与本次提交关联。
	return sub.ID
}

// UpdateSettings submits a hot settings swap (provider access + model
// parameters). The submission loop defers it while a turn runs, so the new
// values take effect on the next turn without racing the running one.
// UpdateSettings 提交一次设置热替换（供应商接入 + 模型参数）。提交循环会
// 在轮次运行期间推迟该操作，因此新值在下一轮生效，不会与运行中的轮次竞争。
func (c *ACTX) UpdateSettings(u *protocol.SettingsUpdate) protocol.SubmissionId {
	return c.Submit(protocol.Op{Type: protocol.OpUpdateSettings, UpdateSettings: u})
}

// NextEvent returns the next event from the agent. The ok value is false
// NextEvent 返回代理的下一个事件。当代理已关闭且不再产生更多事件时，
// when the agent has shut down and no more events will be produced.
func (c *ACTX) NextEvent() (protocol.Event, bool) {
	// Read one event; ok becomes false once the channel is closed and
	// drained, signalling agent shutdown.
	// 读取一条事件；通道关闭且读空后 ok 变为 false，
	// 表示代理已关闭。
	ev, ok := <-c.rxEvent
	return ev, ok
}

// Events returns the receive-only event channel for direct consumption.
// Events 返回只接收的事件通道，供直接消费使用。
func (c *ACTX) Events() <-chan protocol.Event {
	// Expose the receive side only; senders stay internal to the agent.
	// 仅暴露接收端；发送端保持代理内部私有。
	return c.rxEvent
}

// Shutdown gracefully stops the agent. It sends a shutdown operation and
// Shutdown 优雅地停止代理。它发送一个关闭操作并等待提交循环结束。
// waits for the submission loop to finish.
func (c *ACTX) Shutdown() {
	// Enqueue a shutdown op: the loop finishes any in-flight submission
	// before honouring it.
	// 入队一个关闭操作：循环会先完成正在处理的提交，再响应关闭。
	c.Submit(protocol.NewShutdownOp())
	// Block until submissionLoop returns and rxEvent has been closed.
	// 阻塞直到 submissionLoop 返回且 rxEvent 已被关闭。
	c.wg.Wait()
}

// SessionID returns the unique session identifier.
// SessionID 返回唯一的会话标识符。
func (c *ACTX) SessionID() protocol.SessionId {
	return c.session.id
}

// ThreadID returns the unique thread identifier.
// ThreadID 返回唯一的线程标识符。
func (c *ACTX) ThreadID() protocol.ThreadId {
	return c.session.threadID
}

// Session returns the underlying session for direct manipulation.
// Session 返回底层会话以供直接操作。
func (c *ACTX) Session() *Session {
	return c.session
}

// submissionLoop is the background goroutine that processes submissions.
// submissionLoop 是处理提交的后台 goroutine。
// It reads from the submission channel and dispatches each Op to the
// appropriate handler.
//
// Turns run in a background goroutine so the loop keeps consuming the
// submission queue while a turn is in flight. This is essential for
// approvals: a running turn blocks inside requestApproval waiting for the
// user's verdict, and the verdict arrives as a queued op — if the loop were
// blocked inside the turn, handleApproval would never run (deadlock).
// User-input and compact ops are queued while a turn is running so turns
// stay strictly serial and Session access stays single-threaded; interrupt /
// approval / shutdown ops are processed immediately (they are safe:
// turnCancel is mutex-guarded, approvalCh is a channel).
// 轮次在后台 goroutine 中运行，因此循环在轮次进行期间仍持续消费提交队列。
// 这对审批至关重要：运行中的轮次在 requestApproval 内阻塞等待用户裁决，
// 而裁决以排队 Op 的形式到达——如果循环阻塞在轮次内部，
// handleApproval 将永远不会执行（死锁）。用户输入与压缩 Op 在轮次运行
// 期间排队，保持轮次严格串行、Session 访问单线程；
// 中断/审批/关闭 Op 立即处理（它们是安全的：turnCancel 有互斥锁保护，
// approvalCh 是通道）。
func (c *ACTX) submissionLoop(ctx context.Context) {
	// Signal WaitGroup completion on exit so Shutdown's Wait unblocks.
	// 退出时通知 WaitGroup 完成，使 Shutdown 的 Wait 解除阻塞。
	defer c.wg.Done()
	// Close the event channel so NextEvent consumers can detect shutdown
	// (ok=false) and stop polling.
	// 关闭事件通道，让 NextEvent 消费方能感知关闭（ok=false）
	defer close(c.rxEvent)
	// Flush and close the per-session model I/O log on loop exit.
	// 循环退出时刷新并关闭按会话划分的模型输入输出日志。
	defer c.session.turnLog.Close()

	// turnDone (cap 1) receives a signal when the running turn finishes.
	// turnDone（容量 1）在运行中的轮次结束时收到信号。
	turnDone := make(chan struct{}, 1)
	// turnIdle reports whether no turn is currently running.
	// turnIdle 报告当前是否没有轮次在运行。
	turnIdle := true
	// queued holds user-input/compact ops deferred while a turn runs.
	// queued 保存轮次运行期间被推迟的用户输入/压缩 Op。
	var queued []protocol.Submission

	// startTurn launches one queued submission as a turn goroutine.
	// startTurn 把一个排队的提交作为轮次 goroutine 启动。
	startTurn := func(sub protocol.Submission) {
		turnIdle = false
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			// A panic inside a turn (tool bug, malformed provider payload
			// slipping past the stream guards, etc.) must degrade to a
			// stream error — an unrecovered panic in ANY goroutine kills
			// the whole process. The turnDone signal below still fires so
			// the loop can start the next turn.
			// 轮次内部的 panic（工具缺陷、绕过流守卫的供应商畸形载荷等）
			// 必须降级为流错误——任何 goroutine 中未恢复的 panic 都会
			// 杀死整个进程。下方的 turnDone 信号仍会发出，使循环可以
			// 启动下一个轮次。
			func() {
				defer func() {
					if r := recover(); r != nil {
						c.session.logger.Error("turn panicked",
							"panic", r, "stack", string(debug.Stack()))
						c.session.sendEvent(protocol.StreamErrorEvent(
							"", fmt.Sprintf("internal error: %v", r)))
						// The normal completion path in handleSubmission never
						// runs after a panic; headless consumers (exec) block
						// forever waiting for a terminal event unless one is
						// emitted here.
						// panic 之后 handleSubmission 的正常完成路径不会执行；
						// 无头消费方（exec）会永远阻塞等待终止事件，必须在此补发。
						c.session.sendEvent(protocol.TurnAbortedEvent(""))
					}
				}()
				c.handleSubmission(ctx, sub)
			}()
			// Signal the loop; the buffered channel guarantees this never
			// blocks even if the loop is momentarily busy.
			// 通知循环；缓冲通道保证即使循环暂时忙碌也不会阻塞。
			turnDone <- struct{}{}
		}()
	}

	for {
		// Launch the next queued turn when idle.
		// 空闲时启动下一个排队的轮次。
		if turnIdle && len(queued) > 0 {
			sub := queued[0]
			queued = queued[1:]
			startTurn(sub)
		}

		select {
		// Context cancelled (Shutdown handled or parent cancelled):
		// stop draining and exit immediately.
		// context 被取消（已处理 Shutdown 或父级取消）：
		// 停止取数并立即退出。
		case <-ctx.Done():
			return
		// The running turn finished; the loop head starts the next one.
		// 运行中的轮次结束；循环头部会启动下一个。
		case <-turnDone:
			turnIdle = true
		// Take the next submission from the queue.
		// 从队列取出下一个提交。
		case sub, ok := <-c.txSub:
			// Channel closed by producer: exit.
			// 通道被生产方关闭：退出。
			if !ok {
				return
			}
			switch sub.Op.Type {
			case protocol.OpUserInput, protocol.OpCompact, protocol.OpUpdateSettings:
				// Defer while a turn runs; dispatched immediately otherwise.
				// Deferring OpUpdateSettings guarantees the swap never races a
				// running turn reading session.client/config or the web tools'
				// credentials.
				// 轮次运行期间推迟；否则立即分发。推迟 OpUpdateSettings
				// 保证热替换不会与正在读取 client/config 或 web 工具凭证的
				// 运行中轮次产生数据竞争。
				if turnIdle {
					startTurn(sub)
				} else {
					queued = append(queued, sub)
				}
			case protocol.OpExecApproval, protocol.OpPatchApproval:
				// Safe during a turn: handleApproval writes to the buffered
				// approvalCh, unblocking requestApproval.
				// 轮次期间安全：handleApproval 写入带缓冲的 approvalCh，
				// 解除 requestApproval 的阻塞。
				c.handleSubmission(ctx, sub)
			case protocol.OpInterrupt:
				// Safe during a turn: cancelTurn is mutex-guarded.
				// 轮次期间安全：cancelTurn 有互斥锁保护。
				c.handleSubmission(ctx, sub)
			default:
				c.handleSubmission(ctx, sub)
			}
		}
	}
}

// handleSubmission dispatches a single submission to the appropriate handler
// handleSubmission 根据 Op 类型将单个提交分发给相应的处理器。
// based on the Op type.
func (c *ACTX) handleSubmission(ctx context.Context, sub protocol.Submission) {
	// Route each op to its dedicated handler.
	// 把每个 Op 路由到专用处理器。
	switch sub.Op.Type {
	case protocol.OpUserInput:
		// Start a new agent turn for the submitted messages.
		// 为提交的消息启动新的代理轮次。
		c.handleUserInput(ctx, sub)
	case protocol.OpInterrupt:
		// Abort the currently running turn.
		// 中止当前正在运行的轮次。
		c.handleInterrupt(ctx, sub)
	case protocol.OpShutdown:
		// Stop the agent and release all waiters.
		// 停止代理并解除所有等待者。
		c.handleShutdown(ctx, sub)
	case protocol.OpExecApproval:
		// Deliver an exec approval verdict to the blocked tool executor.
		// 把执行审批的裁决投递给阻塞中的工具执行器。
		c.session.handleApproval(sub.Op)
	case protocol.OpPatchApproval:
		// Deliver a patch approval verdict the same way.
		// 以同样方式投递补丁审批的裁决。
		c.session.handleApproval(sub.Op)
	case protocol.OpCompact:
		// Compact (summarize) the conversation context.
		// 压缩（摘要化）对话上下文。
		c.handleCompact(ctx, sub)
	case protocol.OpUpdateSettings:
		// Hot-swap provider access + model parameters for subsequent turns.
		// 热替换供应商接入信息与模型参数，作用于后续轮次。
		c.handleUpdateSettings(sub.Op.UpdateSettings)
	default:
		// Unknown ops are logged and dropped, not fatal.
		// 未知 Op 记录日志后丢弃，不视为致命错误。
		c.session.logger.Warn("unknown op type", "type", sub.Op.Type)
	}
}

// handleUpdateSettings applies a settings hot-swap to the session. The
// submission loop defers this op while a turn runs, so replacing
// session.config/client and the web tools' credentials here is race-free.
// handleUpdateSettings 对会话应用设置热替换。提交循环在轮次运行期间推迟
// 本操作，因此此处替换 session.config/client 与 web 工具凭证不存在竞争。
func (c *ACTX) handleUpdateSettings(u *protocol.SettingsUpdate) {
	if u == nil {
		return
	}
	s := c.session
	// Both values are required: the model client and the web tools are both
	// rebuilt around the provider endpoint, and a partial swap would leave
	// them inconsistent.
	// 两个值都必须提供：模型客户端与 web 工具都围绕供应商端点重建，
	// 半截替换会留下不一致状态。
	if u.APIKey == "" || u.BaseURL == "" {
		s.logger.Warn("update_settings ignored: apiKey and baseUrl are required")
		return
	}
	// Copy the runtime config snapshot and override the model-level fields
	// plus the provider-scoped policies; instructions and cwd are
	// intentionally preserved. Invalid policy values abort the whole swap so
	// the thread never ends up half-updated.
	// 复制运行时配置快照，覆盖模型级字段与供应商级策略；系统提示词与
	// 工作目录保持不变。策略值非法时中止整个替换，避免线程处于半更新状态。
	cfg := *s.config
	if u.Model != "" {
		cfg.Model = u.Model
	}
	if len(u.ExtraParams) > 0 {
		cfg.ModelExtraParams = u.ExtraParams
	}
	if u.ReasoningEffort != "" {
		cfg.ModelReasoningEffort = u.ReasoningEffort
	}
	if u.ReasoningSummary != "" {
		cfg.ModelReasoningSummary = u.ReasoningSummary
	}
	if u.ApprovalPolicy != "" {
		ap, err := config.ParseApprovalPolicy(u.ApprovalPolicy)
		if err != nil {
			s.logger.Warn("update_settings ignored: invalid approvalPolicy",
				"approvalPolicy", u.ApprovalPolicy, "err", err)
			return
		}
		cfg.ApprovalPolicy = ap
	}
	if u.SandboxPolicy != "" {
		sp, err := config.ParseSandboxPolicy(u.SandboxPolicy)
		if err != nil {
			s.logger.Warn("update_settings ignored: invalid sandboxPolicy",
				"sandboxPolicy", u.SandboxPolicy, "err", err)
			return
		}
		cfg.SandboxPolicy = sp
	}
	// Rebuild the model client around the new provider/model and swap the
	// snapshot atomically.
	// 围绕新供应商/模型重建模型客户端，并原子替换快照。
	s.config = &cfg
	s.client = buildModelClient(u.APIKey, u.BaseURL, &cfg)
	// Keep the turn log's request banner in sync with the new endpoint.
	// 使轮次日志的请求横幅与新端点保持同步。
	setTurnLogConfig(s.turnLog, &cfg, u.BaseURL)
	// web_search/web_fetch talk to the provider too; refresh credentials.
	// web_search/web_fetch 同样访问供应商接口；刷新其凭证。
	updateWebToolCredentials(s.registry, u.APIKey, u.BaseURL)
	s.logger.Info("session settings updated", "model", cfg.Model, "baseURL", u.BaseURL)
}

// handleUserInput processes a user input operation by starting a new turn.
// handleUserInput 通过启动新轮次来处理用户输入操作。
func (c *ACTX) handleUserInput(ctx context.Context, sub protocol.Submission) {
	// Allocate a fresh turn ID for this round of the sampling loop.
	// 为本轮采样循环分配新的轮次 ID。
	turnID := protocol.NewTurnId()
	// Mark the turn start in the model I/O log BEFORE the user items so
	// the banner groups the messages that triggered the turn. The banner
	// carries the submission ID alongside the turn ID so individual
	// submissions stay traceable inside the shared thread log file.
	// 在用户消息之前于模型输入输出日志中标记轮次开始，
	// 使横幅把触发本轮的消息归入同一组。横幅在轮次 ID 之外携带
	// 提交 ID，使共享的线程日志文件内每次提交仍可单独追溯。
	c.session.turnLog.LogTurnStart(turnID, sub.ID, c.session.config.Model)

	// Add user messages to context.
	// 将用户消息添加上下文。
	// They land in PendingUserMessages and are also echoed as
	// EvUserMessage events at the start of runTurn.
	// 它们进入 PendingUserMessages，并会在 runTurn 开始时
	// 以 EvUserMessage 事件回显。
	for _, item := range sub.Op.Items {
		c.session.context.Append(item)
		// Log user input here (not in LogRequest) so every context item
		// is written exactly once at append time; request headers then
		// never duplicate history.
		// 在此记录用户输入（而非 LogRequest），使每个上下文条目
		// 在追加时只记录一次；请求头不再重复历史。
		c.session.turnLog.LogItem(item)
	}

	// Announce turn start so the UI can flip its "running" state.
	// 宣告轮次开始，让 UI 切换到"运行中"状态。
	c.session.sendEvent(protocol.TurnStartedEvent(turnID))

	// Run the turn (sampling loop): stream from the model, execute tool
	// calls, repeat until a final assistant message. This call blocks
	// until the turn completes.
	// 运行轮次（采样循环）：从模型流式获取响应，执行工具调用，
	// 重复直到产出最终助手消息。此调用阻塞直到轮次完成。
	completed := c.session.runTurn(ctx, turnID, sub.ID)

	// Automatic compaction: once a turn finishes normally and the latest
	// prompt size has crossed the threshold of the model context window,
	// summarize the conversation and fork onto a fresh thread id. This
	// runs before turn_complete so the UI stays busy while it happens and
	// the turn completion is reported against the new thread id.
	// 自动压缩：轮次正常结束且最近一次提示规模越过模型上下文窗口阈值后，
	// 摘要化对话并切换到新线程 id。该动作在 turn_complete 之前执行，
	// 使 UI 在压缩期间保持忙碌，且轮次完成事件按新线程 id 上报。
	if completed && c.shouldAutoCompact() {
		c.handleCompact(ctx, sub)
	}

	// Announce turn completion so the UI resets its "running" state.
	// 宣告轮次完成，让 UI 复位"运行中"状态。
	c.session.sendEvent(protocol.TurnCompleteEvent(turnID))
}

// shouldAutoCompact reports whether the session's last model request used at
// least 80% of the configured context window and there is context to compact.
// shouldAutoCompact 报告最近一次模型请求是否已使用配置上下文窗口的 80%
// 以上，且存在可压缩的上下文。
func (c *ACTX) shouldAutoCompact() bool {
	s := c.session
	if s.lastInputTokens <= 0 || s.context.Len() <= 1 {
		return false
	}
	limit := s.config.ModelContextWindow
	if limit <= 0 {
		limit = config.DefaultContextWindow
	}
	return float64(s.lastInputTokens) >= float64(limit)*0.8
}

// handleInterrupt aborts the current turn.
// handleInterrupt 中止当前轮次。
func (c *ACTX) handleInterrupt(ctx context.Context, sub protocol.Submission) {
	// Log the interrupt for observability.
	// 记录中断以便观测。
	c.session.logger.Info("interrupt received")
	// Cancel the current turn context if any. runTurn watches turnCtx
	// and aborts the in-flight model request / tool execution.
	// 如果有当前轮次上下文，则取消它。runTurn 监视 turnCtx，
	// 会中止进行中的模型请求/工具执行。
	c.session.cancelTurn()
}

// handleShutdown stops the agent.
// handleShutdown 停止代理。
func (c *ACTX) handleShutdown(ctx context.Context, sub protocol.Submission) {
	// Tell consumers shutdown finished; the TUI uses this to quit.
	// 通知消费方关闭完成；TUI 借此退出。
	c.session.sendEvent(protocol.ShutdownCompleteEvent())
	// Cancel the root context: submissionLoop exits its select loop and
	// closes rxEvent, releasing all blocked senders/readers.
	// 取消根 context：submissionLoop 退出其 select 循环并关闭
	// rxEvent，解除所有阻塞的发送方/读取方。
	c.cancel()
}

// handleCompact triggers context compaction.
// handleCompact 触发上下文压缩。
func (c *ACTX) handleCompact(ctx context.Context, sub protocol.Submission) {
	// Log the compaction request and its "full" flag for observability.
	// 记录压缩请求及其 full 标志以便观测。
	s := c.session
	s.logger.Info("compact requested", "full", sub.Op.Full)

	oldID := s.threadID
	items := s.context.Items()
	// The first item is the static system prompt; everything after it
	// (including a prior compaction summary) is the transcript to summarize.
	// 首项是固定系统提示词；其后的全部内容（含上一次压缩摘要）才是待摘要
	// 的对话记录。
	transcript := items
	if len(transcript) > 0 && transcript[0].Role == "system" {
		transcript = transcript[1:]
	}
	if len(transcript) == 0 {
		s.logger.Warn("compact skipped: no conversation context")
		s.sendEvent(protocol.ContextCompactedEvent(oldID, "", "没有可压缩的对话上下文"))
		return
	}
	// A context that holds only the previous compaction summary (no new
	// turn since it was produced) has nothing left to compact; treat it as
	// a successful no-op so a queued manual compact cannot re-summarize the
	// summary right after an automatic compaction.
	// 上下文只剩上一次压缩摘要（其后没有新对话）时已无可压缩内容；按成功
	// 空操作处理，避免排队的手动压缩在自动压缩后立刻再摘要一次摘要。
	if len(transcript) == 1 &&
		strings.HasPrefix(transcript[0].GetText(), "Previous conversation summary:") {
		s.logger.Info("compact skipped: context already compacted")
		s.sendEvent(protocol.ContextCompactedEvent(oldID, oldID, ""))
		return
	}

	summary, err := s.summarize(ctx, transcript)
	if err != nil {
		s.logger.Error("compact failed", "error", err)
		s.sendEvent(protocol.ContextCompactedEvent(oldID, "", err.Error()))
		return
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		s.logger.Error("compact failed: empty summary")
		s.sendEvent(protocol.ContextCompactedEvent(oldID, "", "模型返回了空摘要"))
		return
	}

	// Fork onto a fresh thread id carrying only system + summary. The old
	// rollout and log stay untouched; the new rollout is seeded with the
	// compacted context so a restart can resume it by the new id.
	// 切换到仅含 system + summary 的新线程 id。旧 rollout 与日志保持不动；
	// 新 rollout 以压缩后的上下文为初始条目，重启后可按新 id 恢复。
	newID := protocol.NewThreadId()
	s.context.Compact(summary, 0)
	if s.config.ACTXHome != "" {
		now := time.Now()
		rec := rollout.NewRecorder(
			filepath.Join(s.config.ACTXHome, "rollouts"),
			rollout.SessionMeta{
				SessionID: protocol.SessionId(newID),
				ThreadID:  newID,
				Model:     s.config.Model,
				Provider:  s.config.ModelProvider,
				Cwd:       s.config.Cwd,
				CreatedAt: now,
				UpdatedAt: now,
				Platform:  runtime.GOOS + "/" + runtime.GOARCH,
				Config:    s.config,
			})
		for _, item := range s.context.Items() {
			// Do not persist the base system prompt: Spawn reinstalls it from
			// config on resume, and keeping a copy here would duplicate it in
			// the model input. Record the summary and everything after it.
			// 不持久化基础系统提示词：恢复时 Spawn 会按配置重新安装，存一份
			// 会导致模型输入重复。只记录摘要及其后的条目。
			if item.IsMessage() && item.Role == "system" &&
				!strings.HasPrefix(item.GetText(), "Previous conversation summary:") {
				continue
			}
			rec.Record(item)
		}
		if err := rec.Save(); err != nil {
			s.logger.Warn("save compacted rollout failed", "error", err)
		}
		s.rollout = rec
		s.context.SetOnAppend(func(item protocol.ResponseItem) {
			rec.Record(item)
			_ = rec.Save()
		})
	}
	oldLog := s.turnLog
	newLog := NewTurnLogger(newID, s.config.ACTXHome)
	setTurnLogConfig(newLog, s.config, s.config.BaseURL)
	s.threadID = newID
	s.turnLog = newLog
	if s.client != nil {
		s.client.SetRequestTrace(newLog.LogRequestBody)
	}
	oldLog.Close()
	s.lastInputTokens = 0

	s.logger.Info("context compacted", "oldThreadID", oldID, "newThreadID", newID)
	s.sendEvent(protocol.ContextCompactedEvent(oldID, newID, ""))
}
