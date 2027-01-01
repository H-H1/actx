package appserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/H-H1/actx/internal/agent"
	"github.com/H-H1/actx/internal/config"
	"github.com/H-H1/actx/internal/login"
	"github.com/H-H1/actx/internal/protocol"
	"github.com/H-H1/actx/internal/rollout"
	"github.com/H-H1/actx/internal/tools"
)

// LineScanner is the minimal interface for reading newline-delimited input.
// LineScanner 是用于读取换行分隔输入的最小接口。
// *bufio.Scanner satisfies this interface.
// *bufio.Scanner 满足此接口。
type LineScanner interface {
	Scan() bool
	Bytes() []byte
	Err() error
}

// Server is the App Server that reads JSON-RPC from stdin and writes to stdout.
// Server 是从标准输入读取 JSON-RPC 并写入标准输出的应用服务器。
type Server struct {
	// scanner reads newline-delimited JSON-RPC lines from stdin.
	// scanner 从标准输入读取换行分隔的 JSON-RPC 行。
	scanner LineScanner
	// writer writes JSON-RPC messages to stdout.
	// writer 将 JSON-RPC 消息写入标准输出。
	writer io.Writer
	// writerMu protects concurrent writes to writer.
	// writerMu 保护对 writer 的并发写入。
	writerMu sync.Mutex
	// logger logs server diagnostics.
	// logger 记录服务器诊断日志。
	logger *slog.Logger
	// cfg is the loaded application configuration.
	// cfg 是已加载的应用程序配置。
	cfg *config.Config
	// apiKey is the API key used for model requests.
	// apiKey 是用于模型请求的 API 密钥。
	apiKey string
	// baseURL is the base URL of the model API.
	// baseURL 是模型 API 的基础 URL。
	baseURL string

	// mu guards the mutable state below.
	// mu 保护以下可变状态。
	mu sync.Mutex
	// threads maps thread IDs to their state.
	// threads 将线程 ID 映射到其状态。
	threads map[string]*threadState
	// initialized indicates whether initialize has been handled.
	// initialized 指示是否已处理 initialize。
	initialized bool
	// clientName is the client application name from initialize.
	// clientName 是 initialize 提供的客户端应用名称。
	clientName string
	// clientVersion is the client application version from initialize.
	// clientVersion 是 initialize 提供的客户端应用版本。
	clientVersion string
	// nextRequestID is the auto-incrementing id for server-initiated requests.
	// nextRequestID 是服务器发起请求的自增 id。
	nextRequestID int64
	// pendingApprovals maps server request ids to pending approval requests.
	// pendingApprovals 将服务器请求 id 映射到待决审批请求。
	pendingApprovals map[int64]*pendingApproval
	// launchID is a per-process random id reported via initialize; the
	// frontend compares it to detect an app-server restart.
	// launchID 是每进程随机 id，经 initialize 上报；前端比对以检测
	// app-server 重启。
	launchID string
}

// pendingApproval tracks a server-initiated approval request awaiting the
// pendingApproval 跟踪等待客户端裁决的服务器发起审批请求，
// client's verdict, so the verdict can be routed back to the agent.
// 以便将裁决路由回代理。
type pendingApproval struct {
	// threadID is the id of the thread the approval belongs to.
	// threadID 是审批所属线程的 id。
	threadID string
	// callID is the tool call id the approval is for.
	// callID 是审批针对的工具调用 id。
	callID string
	// kind is "exec" or "patch".
	// kind 为 "exec" 或 "patch"。
	kind string
}

// threadState tracks a single ACTX thread and its agent instance.
// threadState 跟踪单个 ACTX 线程及其代理实例。
type threadState struct {
	// id is the unique thread identifier.
	// id 是唯一的线程标识符。
	id string
	// ACTX is the agent instance backing the thread.
	// ACTX 是支撑线程的代理实例。
	ACTX *agent.ACTX
	// cwd is the working directory of the thread.
	// cwd 是线程的工作目录。
	cwd string
	// model is the model used by the thread.
	// model 是线程使用的模型。
	model string
	// provider is the model provider for the thread.
	// provider 是线程的模型提供者。
	provider string
	// approval is the approval policy for the thread.
	// approval 是线程的审批策略。
	approval string
	// sandbox is the sandbox policy for the thread.
	// sandbox 是线程的沙箱策略。
	sandbox string
	// createdAt is the Unix timestamp of thread creation.
	// createdAt 是线程创建的 Unix 时间戳。
	createdAt int64
	// updatedAt is the Unix timestamp of the last update.
	// updatedAt 是最后更新的 Unix 时间戳。
	updatedAt int64
	// turns is the list of turns in the thread (items live inside turns).
	// turns 是线程中的轮次列表（项目保存在轮次内部）。
	turns []Turn
	// activeTurn is the id of the currently active turn, if any.
	// activeTurn 是当前活动轮次的 id（如果有）。
	activeTurn string
	// archived indicates whether the thread is archived.
	// archived 指示线程是否已归档。
	archived bool
	// legacy marks Electron-era conversations created via newConversation;
	// legacy 标记通过 newConversation 创建的旧代（Electron 桌面端）会话，
	// these threads receive the v1 notification set instead of v2.
	// 这些线程收到 v1 通知集而不是 v2。
	legacy bool
	// preview is the first user message truncated to 80 characters.
	// preview 是首条用户消息截断到 80 字符的预览。
	preview string
}

// New creates a new App Server reading from stdin and writing to stdout.
// New 创建一个从标准输入读取并写入标准输出的新应用服务器。
func New(cfg *config.Config, apiKey, baseURL string) *Server {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024*16)
	s := &Server{
		scanner:          scanner,
		writer:           os.Stdout,
		logger:           slog.Default(),
		cfg:              cfg,
		apiKey:           apiKey,
		baseURL:          baseURL,
		threads:          make(map[string]*threadState),
		pendingApprovals: make(map[int64]*pendingApproval),
		launchID:         fmt.Sprintf("%x", time.Now().UnixNano()) + fmt.Sprintf("%x", os.Getpid()),
	}
	// The legacy <cwd>/.actx/config.json is deprecated for the desktop
	// app: restore the last activated provider from providers.json so the
	// model wiring survives restarts without it.
	// 桌面端已废弃旧的 <cwd>/.actx/config.json：启动时从 providers.json
	// 恢复上次启用的供应商，使模型接线无需该文件即可跨重启保持。
	s.hydrateActiveProvider()
	return s
}

// hydrateActiveProvider overrides the config-file model wiring (model,
// provider, base URL, api style, fallback models and API key) with the
// last provider activated via modelProvider/save, if any. It is the
// startup-time counterpart of the hot swap in handleModelProviderSave.
// hydrateActiveProvider 用 modelProvider/save 上次启用的供应商（如已
// 配置）覆盖来自配置文件的模型接线（模型、供应商、baseURL、协议、
// 降级模型列表与 API Key）。它是 handleModelProviderSave 中热更新
// 的启动时对应操作。
func (s *Server) hydrateActiveProvider() {
	store := loadProviderStore(s.providersPath())
	entry := store.Providers[store.Active]
	if entry == nil || entry.APIKey == "" || entry.BaseURL == "" {
		return
	}
	cfg := *s.cfg
	cfg.ModelProvider = store.Active
	cfg.BaseURL = entry.BaseURL
	if len(entry.Models) > 0 {
		cfg.Models = append([]string(nil), entry.Models...)
		known := false
		for _, m := range entry.Models {
			if m == cfg.Model {
				known = true
				break
			}
		}
		if !known {
			cfg.Model = entry.Models[0]
		}
	}
	// Restore the provider's approval / sandbox policy too.
	// 同时恢复该供应商的审批 / 沙箱策略。
	if entry.ApprovalPolicy != "" {
		if ap, err := config.ParseApprovalPolicy(entry.ApprovalPolicy); err == nil {
			cfg.ApprovalPolicy = ap
		}
	}
	if entry.SandboxPolicy != "" {
		if sp, err := config.ParseSandboxPolicy(entry.SandboxPolicy); err == nil {
			cfg.SandboxPolicy = sp
		}
	}
	cfg.ModelExtraParams = entry.ExtraParams
	cfg.ModelReasoningEffort = entry.ReasoningEffort
	cfg.ModelReasoningSummary = entry.ReasoningSummary
	applyAgentParams(&cfg, entry)
	s.cfg = &cfg
	s.apiKey = entry.APIKey
	s.baseURL = entry.BaseURL
}

// applyAgentParams copies the provider's optional agent parameters
// (system prompt, web search, context window) onto the config;
// unset values keep the current defaults.
// applyAgentParams 把供应商的可选 agent 参数（系统提示词、
// 网络搜索、上下文窗口）应用到配置；未设置的字段保持当前默认。
func applyAgentParams(cfg *config.Config, entry *ModelProviderEntry) {
	if entry.BaseInstructions != "" {
		cfg.BaseInstructions = entry.BaseInstructions
	}
	if entry.ToolsWebSearch != nil {
		cfg.ToolsWebSearch = *entry.ToolsWebSearch
	}
	if entry.ModelContextWindow > 0 {
		cfg.ModelContextWindow = entry.ModelContextWindow
	}
}

// Run starts the read-dispatch loop. It blocks until stdin is closed or
// Run 启动读取分派循环。它会阻塞直到标准输入关闭或请求关闭。
// a shutdown is requested.
func (s *Server) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if !s.scanner.Scan() {
			if err := s.scanner.Err(); err != nil {
				return fmt.Errorf("read stdin: %w", err)
			}
			return nil // stdin closed
			// stdin 已关闭
		}

		line := s.scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		s.handleLine(ctx, line)
	}
}

// handleLine parses a single JSON-RPC line and dispatches it.
// handleLine 解析单行 JSON-RPC 并将其分发。
func (s *Server) handleLine(ctx context.Context, line []byte) {
	// Ensure logger is initialized (for tests that construct Server directly).
	// 确保日志记录器已初始化（用于直接构造 Server 的测试）。
	if s.logger == nil {
		s.logger = slog.Default()
	}

	// Try to parse as a request or notification. Input stays tolerant: the
	// 尝试解析为请求或通知。输入保持宽容：即使客户端
	// client may or may not include a "jsonrpc" header on its lines.
	// 行内带或不带 "jsonrpc" 头均可。
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		s.logger.Warn("failed to parse JSON-RPC line", "error", err, "line", string(line))
		return
	}

	if msg.Method == "" {
		// This is a response to a server-initiated request (e.g., approval).
		// 这是对服务器发起请求的响应（例如审批）。
		s.handleClientResponse(line)
		return
	}

	if len(msg.ID) == 0 || string(msg.ID) == "null" {
		// Notification (no id).
		// 通知（无 id）。
		s.handleNotification(ctx, msg.Method, msg.Params)
		return
	}

	// Request (has id).
	// 请求（有 id）。
	s.handleRequest(ctx, msg.ID, msg.Method, msg.Params)
}

// send writes a JSON-RPC message to stdout as a single line.
// send 将 JSON-RPC 消息作为单行写入标准输出。
func (s *Server) send(msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		s.logger.Error("failed to marshal JSON-RPC message", "error", err)
		return
	}
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	s.writer.Write(data)
	s.writer.Write([]byte("\n"))
}

// sendResponse sends a successful response.
// sendResponse 发送成功响应。
func (s *Server) sendResponse(id json.RawMessage, result any) {
	s.send(newResponse(id, result))
}

// sendError sends an error response.
// sendError 发送错误响应。
func (s *Server) sendError(id json.RawMessage, code int, message string) {
	s.send(newErrorResponse(id, code, message))
}

// sendNotification sends a notification.
// sendNotification 发送通知。
func (s *Server) sendNotification(method string, params any) {
	s.send(newNotification(method, params))
}

// handleNotification processes a JSON-RPC notification.
// handleNotification 处理 JSON-RPC 通知。
func (s *Server) handleNotification(_ context.Context, method string, params json.RawMessage) {
	switch method {
	case "initialized":
		s.logger.Info("client initialized")
	case "exit":
		s.logger.Info("client requested exit")
	default:
		s.logger.Debug("unhandled notification", "method", method)
	}
}

// handleClientResponse processes a response from the client to a
// handleClientResponse 处理客户端对服务器发起请求的响应
// server-initiated request (e.g., an approval verdict).
// （例如审批裁决）。
func (s *Server) handleClientResponse(line []byte) {
	var resp struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *JSONRPCError   `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		s.logger.Warn("failed to parse client response", "error", err)
		return
	}

	// The response id echoes the numeric id of the server request. Look up
	// 响应 id 回显服务器请求的数字 id。查找待决审批
	// the pending approval it belongs to.
	// 所属的记录。
	reqID, err := strconv.ParseInt(strings.TrimSpace(string(resp.ID)), 10, 64)
	if err != nil {
		s.logger.Debug("client response with non-numeric id", "id", string(resp.ID))
		return
	}

	s.mu.Lock()
	pending := s.pendingApprovals[reqID]
	delete(s.pendingApprovals, reqID)
	s.mu.Unlock()
	if pending == nil {
		s.logger.Debug("client response for unknown server request", "id", reqID)
		return
	}

	// Parse the decision. A "decline"/"cancel" result object also means
	// 解析决定。"decline"/"cancel" 结果对象以及显式错误响应
	// rejected, as does an explicit error response.
	// 都同样表示拒绝。
	var result struct {
		Decision string `json:"decision"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			s.logger.Warn("failed to parse approval decision", "error", err)
		}
	}
	approved := strings.HasPrefix(result.Decision, "accept")

	s.mu.Lock()
	ts := s.threads[pending.threadID]
	s.mu.Unlock()
	if ts == nil || ts.ACTX == nil {
		s.logger.Warn("approval verdict for unknown thread", "threadId", pending.threadID)
		return
	}

	// Route the verdict back to the agent as an approval op; the blocked
	// 将裁决作为审批 Op 路由回代理；阻塞中的工具执行器
	// tool executor is waiting on it.
	// 正在等待它。
	if pending.kind == "patch" {
		ts.ACTX.Submit(protocol.NewPatchApprovalOp(pending.callID, approved))
	} else {
		ts.ACTX.Submit(protocol.NewExecApprovalOp(pending.callID, approved, ""))
	}
	s.logger.Info("approval verdict routed to agent",
		"threadId", pending.threadID, "callId", pending.callID,
		"kind", pending.kind, "approved", approved)
}

// handleRequest dispatches a JSON-RPC request to the appropriate handler.
// handleRequest 将 JSON-RPC 请求分派到适当的处理程序。
func (s *Server) handleRequest(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) {
	s.logger.Info("handling request", "method", method, "id", string(id))

	if method == "initialize" {
		s.handleInitialize(id, params)
		return
	}

	// Gate: any request before initialize is rejected, and the duplicate
	// 门控：initialize 之前的任何请求被拒绝。
	// initialize case is handled inside handleInitialize.
	// 重复 initialize 在 handleInitialize 内部处理。
	s.mu.Lock()
	initialized := s.initialized
	s.mu.Unlock()
	if !initialized {
		s.sendError(id, ErrCodeGate, "Not initialized")
		return
	}

	switch method {
	// Lifecycle
	// 生命周期
	case "shutdown":
		s.sendResponse(id, map[string]any{})

	// Thread methods
	// 线程方法
	case "thread/list":
		s.handleThreadList(id, params)
	case "thread/read":
		s.handleThreadRead(id, params)
	case "thread/start":
		s.handleThreadStart(ctx, id, params)
	case "thread/resume":
		s.handleThreadResume(ctx, id, params)
	case "thread/delete":
		s.handleThreadDelete(id, params)
	case "thread/archive":
		s.handleThreadArchive(id, params)
	case "thread/unarchive":
		s.handleThreadUnarchive(id, params)
	case "thread/rollback":
		s.handleThreadRollback(id, params)

	// Turn methods
	// 轮次方法
	case "turn/start":
		s.handleTurnStart(id, params)
	case "turn/steer":
		s.handleTurnSteer(id, params)
	case "turn/interrupt":
		s.handleTurnInterrupt(id, params)

	// Model methods
	// 模型方法
	case "model/list":
		s.handleModelList(id, params)
	case "modelProvider/list":
		s.handleModelProviderList(id, params)
	case "modelProvider/save":
		s.handleModelProviderSave(id, params)

	// Account methods
	// 账户方法
	case "account/read":
		s.handleAccountRead(id, params)
	case "account/rateLimits/read":
		s.handleAccountRateLimits(id, params)
	case "account/login/start":
		s.handleAccountLoginStart(id, params)
	case "account/login/cancel":
		s.sendResponse(id, map[string]any{})

	// Config methods
	// 配置方法
	case "config/read":
		s.handleConfigRead(id, params)
	case "config/list":
		s.handleConfigList(id, params)

	// App methods
	// 应用方法
	case "app/list":
		s.sendResponse(id, map[string]any{"data": []any{}})

	// Legacy Electron-era aliases.
	// 旧代 Electron 桌面端别名。
	case "newConversation":
		s.handleNewConversation(ctx, id, params)
	case "sendUserTurn":
		s.handleSendUserTurn(id, params)
	case "sendUserMessage":
		s.handleSendUserMessage(id, params)
	case "interruptConversation":
		s.handleInterruptConversation(id, params)
	case "context/compact", "compactConversation":
		s.handleContextCompact(ctx, id, params)
	case "addConversationListener", "removeConversationListener":
		s.handleConversationListener(id, params)

	default:
		s.sendError(id, ErrCodeMethodNotFound, fmt.Sprintf("method not found: %s", method))
	}
}

// --- Lifecycle handlers ---
// --- 生命周期处理程序 ---

func (s *Server) handleInitialize(id json.RawMessage, params json.RawMessage) {
	var p InitializeParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			s.sendError(id, ErrCodeInvalidParams, "invalid initialize params")
			return
		}
	}

	s.mu.Lock()
	if s.initialized {
		s.mu.Unlock()
		s.sendError(id, ErrCodeGate, "Already initialized")
		return
	}
	s.initialized = true
	s.clientName = p.ClientInfo.Name
	s.clientVersion = p.ClientInfo.Version
	s.mu.Unlock()

	platformOS := runtime.GOOS
	platformFamily := "unix"
	if platformOS == "windows" {
		platformFamily = "windows"
	}

	// User agent follows the official style, appending the client identity:
	// 用户代理遵循官方样式，拼接客户端身份信息：
	// "actx/0.1.0 (windows; <goos>) <clientInfo.name>; <clientInfo.version>".
	userAgent := fmt.Sprintf("actx/0.1.0 (%s; %s)", platformFamily, platformOS)
	if p.ClientInfo.Name != "" {
		userAgent += " " + p.ClientInfo.Name
		if p.ClientInfo.Version != "" {
			userAgent += "; " + p.ClientInfo.Version
		}
	}

	resp := InitializeResponse{
		UserAgent:      userAgent,
		ACTXHome:       s.cfg.ACTXHome,
		PlatformFamily: platformFamily,
		PlatformOS:     platformOS,
		// Per-process launch id: the frontend compares it with the stored
		// one to detect an app-server restart (all in-memory threads are
		// gone) and silently rebuild conversations on the next send.
		// 每进程启动 id：前端与保存值比对以检测 app-server 重启（内存
		// 线程全部失效），下次发送时静默重建会话。
		LaunchID: s.launchID,
		// 生效上下文窗口：前端圆环/浮窗按真实上限显示。
		ContextWindow: s.cfg.ModelContextWindow,
	}
	s.sendResponse(id, resp)
}

// --- Thread handlers ---
// --- 线程处理程序 ---

func (s *Server) handleThreadList(id json.RawMessage, params json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()

	threads := make([]Thread, 0, len(s.threads))
	for _, ts := range s.threads {
		if ts.archived {
			continue
		}
		threads = append(threads, s.threadStateToThread(ts))
	}

	resp := ThreadListResponse{
		Data: threads,
	}
	s.sendResponse(id, resp)
}

func (s *Server) handleThreadRead(id json.RawMessage, params json.RawMessage) {
	var p ThreadReadParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/read params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	thread := s.threadStateToThread(ts)
	if !p.IncludeTurns {
		thread.Turns = []Turn{}
	}

	resp := ThreadReadResponse{
		Thread: thread,
	}
	s.sendResponse(id, resp)
}

// spawnThread spawns an ACTX agent for a new thread and records its state.
// history, when non-nil, seeds the conversation with previously persisted
// items (rollout resume) so the model sees the earlier turns.
// spawnThread 为新线程启动 ACTX 代理并记录其状态。history 非空时用先前
// 持久化的条目预置对话（rollout 恢复），使模型看到此前的轮次。
func (s *Server) spawnThread(ctx context.Context, threadCfg *config.Config, threadID, cwd string, legacy bool, history []protocol.ResponseItem) (*threadState, error) {
	// Build the tool registry with all built-in tools.
	// 构建含全部内置工具的工具注册表。
	registry := tools.NewToolRegistry()
	agent.RegisterBuiltinTools(registry, s.apiKey, s.baseURL)

	// Spawn the ACTX agent.
	// 启动 ACTX 代理。
	ACTX, err := agent.Spawn(agent.ACTXArgs{
		Config:   threadCfg,
		APIKey:   s.apiKey,
		BaseURL:  s.baseURL,
		Registry: registry,
		// Reuse the conversation id as the thread id so the per-thread
		// log (~/.ACTX/logs/<id>.log) and rollout are findable by the
		// saved id — and the log continues appending across restarts.
		// 会话 id 复用为线程 id，使日志（~/.ACTX/logs/<id>.log）与
		// rollout 可由保存的 id 找到——重启后续写同一个日志文件。
		ThreadID: threadID,
		// Restored history (nil for fresh threads).
		// 恢复的历史（新线程为 nil）。
		History: history,
	})
	if err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	ts := &threadState{
		id:        threadID,
		ACTX:      ACTX,
		cwd:       cwd,
		model:     threadCfg.Model,
		provider:  threadCfg.ModelProvider,
		approval:  threadCfg.ApprovalPolicy.String(),
		sandbox:   threadCfg.SandboxPolicy.String(),
		createdAt: now,
		updatedAt: now,
		legacy:    legacy,
	}

	s.mu.Lock()
	s.threads[threadID] = ts
	s.mu.Unlock()

	// Start consuming events from this agent.
	// 开始消费此代理的事件。
	go s.consumeEvents(ctx, threadID)

	return ts, nil
}

func (s *Server) handleThreadStart(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var p ThreadStartParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/start params")
		return
	}

	// Build config overrides for this thread.
	// 为此线程构建配置覆盖。
	threadCfg := s.cfg
	if p.Cwd != "" {
		copyCfg := *threadCfg
		copyCfg.Cwd = p.Cwd
		threadCfg = &copyCfg
	}
	if p.Model != "" {
		copyCfg := *threadCfg
		copyCfg.Model = p.Model
		threadCfg = &copyCfg
	}
	// baseInstructions overrides the base system prompt; developerInstructions
	// baseInstructions 覆盖基础系统提示词；developerInstructions
	// is appended after it, separated by a blank line.
	// 拼接到其后，以空行分隔。
	if p.BaseInstructions != "" {
		copyCfg := *threadCfg
		copyCfg.BaseInstructions = p.BaseInstructions
		threadCfg = &copyCfg
	}
	if p.DeveloperInstructions != "" {
		copyCfg := *threadCfg
		if copyCfg.BaseInstructions != "" {
			copyCfg.BaseInstructions += "\n\n" + p.DeveloperInstructions
		} else {
			copyCfg.BaseInstructions = p.DeveloperInstructions
		}
		threadCfg = &copyCfg
	}

	threadID := uuid.NewString()
	cwd := p.Cwd
	if cwd == "" {
		cwd = s.cfg.Cwd
	}

	ts, err := s.spawnThread(ctx, threadCfg, threadID, cwd, false, nil)
	if err != nil {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("failed to spawn agent: %v", err))
		return
	}

	resp := ThreadStartResponse{
		Thread: s.threadStateToThread(ts),
	}
	s.sendResponse(id, resp)

	// Notify thread/started with only the thread field.
	// 发送仅含 thread 字段的 thread/started 通知。
	s.sendNotification("thread/started", ThreadStartedParams{
		Thread: s.threadStateToThread(ts),
	})
}

// handleThreadResume resumes a thread. A thread still in memory resumes
// as-is; otherwise the rollout on disk (<ACTXHome>/rollouts/<id>.json) is used
// to rebuild it: the agent respawns with the SAME thread id — so the
// per-thread log (~/.ACTX/logs/<id>.log) keeps appending — and the model
// context is re-seeded with the persisted items, using the CURRENTLY
// active provider configuration.
// handleThreadResume 恢复线程。仍在内存中的线程原样恢复；否则用磁盘上
// 的 rollout（<ACTXHome>/rollouts/<id>.json）重建：代理以相同的线程 id 重启
// ——因此按线程的日志（~/.ACTX/logs/<id>.log）继续追加——模型上下文用
// 持久化的条目重新灌入，并采用【当前激活】的供应商配置。
func (s *Server) handleThreadResume(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var p ThreadResumeParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/resume params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	s.mu.Unlock()

	if !ok {
		// Not in memory (fresh app-server process): rebuild from disk.
		// 内存中没有（新起的 app-server 进程）：从磁盘重建。
		ro, err := rollout.Load(filepath.Join(s.cfg.ACTXHome, "rollouts"), p.ThreadID)
		if err != nil || len(ro.Entries) == 0 {
			s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
			return
		}
		items := make([]protocol.ResponseItem, 0, len(ro.Entries))
		for _, e := range ro.Entries {
			items = append(items, e.Item)
		}
		// Current active provider config wins; only the saved cwd (and an
		// explicit model override) is honoured from the rollout/request.
		// 以当前激活供应商配置为准；仅采纳 rollout 中保存的 cwd（以及
		// 请求里显式指定的模型覆盖）。
		threadCfg := *s.cfg
		if ro.Meta.Cwd != "" {
			threadCfg.Cwd = ro.Meta.Cwd
		}
		if p.Cwd != "" {
			threadCfg.Cwd = p.Cwd
		}
		if p.Model != "" {
			threadCfg.Model = p.Model
		}
		cwd := threadCfg.Cwd
		ts, err = s.spawnThread(ctx, &threadCfg, p.ThreadID, cwd, p.Legacy, items)
		if err != nil {
			s.sendError(id, ErrCodeInternal, fmt.Sprintf("failed to resume thread: %v", err))
			return
		}
	}

	resp := ThreadResumeResponse{
		Thread: s.threadStateToThread(ts),
	}
	s.sendResponse(id, resp)
}

// handleThreadDelete removes a thread's persisted rollout and per-thread
// log from disk. It is used when the client deletes the workspace the
// conversation belonged to. An in-memory thread is dropped from the map
// without a graceful shutdown (best effort).
// handleThreadDelete 从磁盘移除线程的持久化 rollout 与按线程日志。
// 客户端删除会话所属工作区时使用。内存中的线程会尽力从映射中移除
// （不做优雅关闭）。
func (s *Server) handleThreadDelete(id json.RawMessage, params json.RawMessage) {
	var p ThreadReadParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/delete params")
		return
	}

	rolloutDir := filepath.Join(s.cfg.ACTXHome, "rollouts")
	if err := rollout.DeleteSession(rolloutDir, p.ThreadID); err != nil {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("delete rollout: %v", err))
		return
	}
	_ = os.Remove(filepath.Join(s.cfg.ACTXHome, "logs", p.ThreadID+".log"))

	s.mu.Lock()
	delete(s.threads, p.ThreadID)
	s.mu.Unlock()

	s.sendResponse(id, map[string]any{})
}

func (s *Server) handleThreadArchive(id json.RawMessage, params json.RawMessage) {
	var p ThreadArchiveParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/archive params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	if ok {
		ts.archived = true
	}
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	s.sendResponse(id, map[string]any{})

	s.sendNotification("thread/archived", ThreadArchivedParams{
		ThreadID: p.ThreadID,
	})
}

func (s *Server) handleThreadUnarchive(id json.RawMessage, params json.RawMessage) {
	var p ThreadUnarchiveParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/unarchive params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	if ok {
		ts.archived = false
	}
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	s.sendResponse(id, ThreadResumeResponse{
		Thread: s.threadStateToThread(ts),
	})

	s.sendNotification("thread/unarchived", ThreadUnarchivedParams{
		ThreadID: p.ThreadID,
	})
}

func (s *Server) handleThreadRollback(id json.RawMessage, params json.RawMessage) {
	var p ThreadRollbackParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid thread/rollback params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	if p.Count < 1 {
		s.sendError(id, ErrCodeInvalidParams, "count must be at least 1")
		return
	}

	// Submit the rollback op to the agent (negative counts roll back from
	// 向代理提交回滚 Op（负数表示从末尾回退，TUI /undo 使用 -1）。
	// the end; the TUI /undo uses -1).
	ts.ACTX.Submit(protocol.Op{
		Type:       protocol.OpThreadRollback,
		RollbackTo: -p.Count,
	})

	s.sendResponse(id, ThreadResumeResponse{
		Thread: s.threadStateToThread(ts),
	})
}

// --- Turn handlers ---
// --- 轮次处理程序 ---

// textItems converts UserInput entries to protocol response items,
// textItems 将 UserInput 条目转换为协议响应项，
// keeping only text entries and ignoring other input variants.
// 只保留 text 条目并忽略其他输入变体。
func textItems(input []UserInput) []protocol.ResponseItem {
	items := make([]protocol.ResponseItem, 0, len(input))
	for _, in := range input {
		if in.Type == "text" && in.Text != "" {
			items = append(items, protocol.NewUserMessage(in.Text))
		}
	}
	return items
}

// beginTurn submits user input on the thread and records the turn state,
// beginTurn 在线程上提交用户输入并记录轮次状态，
// including the userMessage thread item. It returns the created turn.
// 包括 userMessage 线程项目。返回创建的轮次。
func (s *Server) beginTurn(ts *threadState, input []UserInput) Turn {
	items := textItems(input)
	turnID := uuid.NewString()
	startedAt := time.Now().Unix()

	// userMessage item: id "user-"+turnId, clientId null, content verbatim.
	// userMessage 项目：id 为 "user-"+turnId，clientId 为 null，content 原样。
	userItem := &UserMessageItem{
		Type:    "userMessage",
		ID:      "user-" + turnID,
		Content: append([]UserInput{}, input...),
	}
	turn := Turn{
		ID:        turnID,
		Items:     []any{userItem},
		ItemsView: "full",
		Status:    "inProgress",
		StartedAt: &startedAt,
	}

	s.mu.Lock()
	ts.turns = append(ts.turns, turn)
	ts.activeTurn = turnID
	ts.updatedAt = startedAt
	// Record the thread preview from the first user message (80 chars).
	// 用首条用户消息记录线程预览（80 字符）。
	if ts.preview == "" {
		for _, in := range input {
			if in.Type == "text" && in.Text != "" {
				ts.preview = truncateRunes(in.Text, 80)
				break
			}
		}
	}
	s.mu.Unlock()

	// Submit the user input to the agent.
	// 将用户输入提交给代理。
	if len(items) > 0 {
		ts.ACTX.Submit(protocol.NewUserInputOp(items))
	}
	return turn
}

// notifyTurnStarted emits the v2 notification sequence for a started turn:
// notifyTurnStarted 发射已启动轮次的 v2 通知序列：
// turn/started, item/started + item/completed (userMessage), and
// turn/started、item/started + item/completed（userMessage）以及
// thread/status/changed (active).
// thread/status/changed（active）。
func (s *Server) notifyTurnStarted(threadID string, turn Turn) {
	s.sendNotification("turn/started", TurnStartedParams{
		ThreadID: threadID,
		Turn:     turn,
	})
	if len(turn.Items) > 0 {
		s.sendNotification("item/started", ItemNotificationParams{
			Item:        turn.Items[0],
			ThreadID:    threadID,
			TurnID:      turn.ID,
			StartedAtMs: time.Now().UnixMilli(),
		})
		s.sendNotification("item/completed", ItemNotificationParams{
			Item:          turn.Items[0],
			ThreadID:      threadID,
			TurnID:        turn.ID,
			CompletedAtMs: time.Now().UnixMilli(),
		})
	}
	flags := []string{}
	s.sendNotification("thread/status/changed", ThreadStatusChangedParams{
		ThreadID: threadID,
		Status:   ThreadStatus{Type: "active", ActiveFlags: &flags},
	})
}

// truncateRunes truncates s to at most n runes.
// truncateRunes 将 s 截断到最多 n 个字符。
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func (s *Server) handleTurnStart(id json.RawMessage, params json.RawMessage) {
	var p TurnStartParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid turn/start params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	turn := s.beginTurn(ts, p.Input)

	// Respond with the turn, then emit the notification sequence.
	// 用轮次响应，然后发射通知序列。
	s.sendResponse(id, TurnStartResponse{Turn: turn})
	s.notifyTurnStarted(p.ThreadID, turn)
}

func (s *Server) handleTurnSteer(id json.RawMessage, params json.RawMessage) {
	var p TurnSteerParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid turn/steer params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	active := ""
	if ok {
		active = ts.activeTurn
	}
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	// Steering only applies to the currently active turn.
	// 引导仅适用于当前活动轮次。
	if active == "" || p.ExpectedTurnID == "" || p.ExpectedTurnID != active {
		s.sendError(id, ErrCodeGate, "turn is not active")
		return
	}

	// Submit steering input as additional user input.
	// 将引导输入作为附加上下文提交。
	ts.ACTX.Submit(protocol.NewUserInputOp(textItems(p.Input)))

	s.sendResponse(id, TurnSteerResponse{TurnID: active})
}

func (s *Server) handleTurnInterrupt(id json.RawMessage, params json.RawMessage) {
	var p TurnInterruptParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid turn/interrupt params")
		return
	}

	if p.TurnID == "" {
		s.sendError(id, ErrCodeInvalidParams, "turnId is required")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ThreadID]
	if ok {
		ts.ACTX.Submit(protocol.NewInterruptOp())
	}
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ThreadID))
		return
	}

	s.sendResponse(id, map[string]any{})
}

// --- Model handlers ---
// --- 模型处理程序 ---

func (s *Server) handleModelList(id json.RawMessage, _ json.RawMessage) {
	models := s.getDefaultModels()
	resp := ModelListResponse{
		Data: models,
	}
	s.sendResponse(id, resp)
}

// --- Model provider management (Electron 模型管理) ---
// --- 模型供应商管理（Electron 模型管理） ---

// providerPreset is a curated OpenAI-compatible provider entry for the model
// management UI. All presets speak the chat wire format.
// providerPreset 是模型管理界面内置的 OpenAI 兼容供应商预设，均为 chat 协议。
type providerPreset struct {
	// Name is the provider key, e.g. "deepseek".
	// Name 是供应商标识，例如 "deepseek"。
	Name string `json:"name"`
	// Label is the display name shown in the UI.
	// Label 是界面显示名。
	Label string `json:"label"`
	// BaseURL is the default OpenAI-compatible endpoint.
	// BaseURL 是默认的 OpenAI 兼容端点。
	BaseURL string `json:"baseUrl"`
	// Models lists suggested model ids.
	// Models 列出建议的模型 id。
	Models []string `json:"models"`
	// Console is the console URL where the user obtains an API key.
	// Console 是用户获取 API Key 的控制台地址。
	Console string `json:"console"`
}

// providerPresets covers common domestic and international providers.
// providerPresets 覆盖常见的国内外供应商。
var providerPresets = []providerPreset{
	{Name: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com", Models: []string{"deepseek-chat", "deepseek-reasoner"}, Console: "https://platform.deepseek.com"},
	{Name: "qwen", Label: "通义千问 Qwen", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Models: []string{"qwen-max", "qwen-plus", "qwen-flash"}, Console: "https://bailian.console.aliyun.com"},
	{Name: "glm", Label: "智谱 GLM", BaseURL: "https://open.bigmodel.cn/api/paas/v4", Models: []string{"glm-4.6", "glm-4.5-air", "glm-4-flash"}, Console: "https://open.bigmodel.cn"},
	{Name: "kimi", Label: "Kimi (月之暗面)", BaseURL: "https://api.moonshot.cn/v1", Models: []string{"kimi-k2-0905-preview", "moonshot-v1-128k"}, Console: "https://platform.moonshot.cn"},
	{Name: "doubao", Label: "豆包 (火山方舟)", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", Models: []string{"doubao-seed-1-6", "doubao-1-5-pro-32k"}, Console: "https://console.volcengine.com/ark"},
	{Name: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-5.2", "gpt-5-mini", "gpt-4.1"}, Console: "https://platform.openai.com"},
	{Name: "claude", Label: "Claude (Anthropic)", BaseURL: "https://api.anthropic.com/v1", Models: []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"}, Console: "https://console.anthropic.com"},
	{Name: "gemini", Label: "Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Models: []string{"gemini-2.5-pro", "gemini-2.5-flash"}, Console: "https://aistudio.google.com"},
	{Name: "custom", Label: "自定义 (OpenAI 兼容)", BaseURL: "", Models: nil, Console: ""},
}

// ModelProviderEntry is one configured provider in providers.json.
// ModelProviderEntry 是 providers.json 中一个已配置的供应商。
type ModelProviderEntry struct {
	// APIKey is the provider's secret key (stored on disk in ACTX home).
	// APIKey 是供应商密钥（明文存储于 ACTX 主目录）。
	APIKey string `json:"apiKey"`
	// BaseURL is the OpenAI-compatible endpoint.
	// BaseURL 是 OpenAI 兼容端点。
	BaseURL string `json:"baseUrl"`
	// Models lists the model ids offered by this provider.
	// Models 列出该供应商提供的模型 id。
	Models []string `json:"models"`
	// ApprovalPolicy is the approval policy applied when this provider is
	// active ("never" or "on-request"); empty keeps the current default.
	// ApprovalPolicy 是启用该供应商时使用的审批策略（"never" 或
	// "on-request"）；留空沿用当前默认。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// SandboxPolicy is the sandbox policy applied when this provider is
	// active ("read-only", "workspace-write" or "danger-full-access");
	// empty keeps the current default.
	// SandboxPolicy 是启用该供应商时使用的沙箱策略（"read-only"、
	// "workspace-write" 或 "danger-full-access"）；留空沿用当前默认。
	SandboxPolicy string `json:"sandboxPolicy,omitempty"`
	// ExtraParams holds provider-specific top-level request fields (e.g.
	// reasoning knobs) merged into every model request body.
	// ExtraParams 保存供应商特有的顶层请求字段（如推理参数），会合并进
	// 每个模型请求体。
	ExtraParams json.RawMessage `json:"extraParams,omitempty"`
	// ReasoningEffort is the model-level reasoning effort (none/low/
	// medium/high) applied when this provider is active; empty keeps the
	// default.
	// ReasoningEffort 是启用该供应商时应用的模型级推理强度
	// （none/low/medium/high）；留空保持默认。
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// ReasoningSummary is the reasoning summary preference (auto/concise/
	// detailed) applied when this provider is active; empty keeps the
	// default.
	// ReasoningSummary 是启用该供应商时应用的推理摘要偏好
	// （auto/concise/detailed）；留空保持默认。
	ReasoningSummary string `json:"reasoningSummary,omitempty"`
	// BaseInstructions overrides the system prompt when set; empty keeps
	// the built-in default.
	// BaseInstructions 非空时覆盖系统提示词；留空使用内置默认。
	BaseInstructions string `json:"baseInstructions,omitempty"`
	// ToolsWebSearch enables/disables the web_search tool; nil keeps the
	// default (disabled).
	// ToolsWebSearch 启用/禁用 web_search 工具；nil 保持默认（禁用）。
	ToolsWebSearch *bool `json:"toolsWebSearch,omitempty"`
	// ModelContextWindow overrides the context window token limit when
	// non-zero; zero keeps the default.
	// ModelContextWindow 非零时覆盖上下文窗口 token 上限；零保持默认。
	ModelContextWindow int `json:"modelContextWindow,omitempty"`
}

// providerStore is the on-disk shape of <ACTXHome>/providers.json.
// providerStore 是 <ACTXHome>/providers.json 的磁盘结构。
type providerStore struct {
	// Providers maps provider name to its entry.
	// Providers 将供应商名映射到其配置。
	Providers map[string]*ModelProviderEntry `json:"providers"`
	// Active is the currently activated provider name.
	// Active 是当前启用的供应商名。
	Active string `json:"active"`
}

func (s *Server) providersPath() string {
	return filepath.Join(s.cfg.ACTXHome, "providers.json")
}

func loadProviderStore(path string) *providerStore {
	store := &providerStore{Providers: map[string]*ModelProviderEntry{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return store
	}
	_ = json.Unmarshal(data, store)
	if store.Providers == nil {
		store.Providers = map[string]*ModelProviderEntry{}
	}
	return store
}

func saveProviderStore(path string, store *providerStore) error {
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600) // key material: user-only perms / 密钥文件仅限当前用户
}

// handleModelProviderList replies with the curated presets merged with the
// user's saved providers (API keys masked as hasKey).
// handleModelProviderList 返回内置预设与已保存供应商的合并列表（密钥脱敏）。
func (s *Server) handleModelProviderList(id json.RawMessage, _ json.RawMessage) {
	store := loadProviderStore(s.providersPath())
	providers := make([]map[string]any, 0, len(providerPresets))
	for _, p := range providerPresets {
		entry := map[string]any{
			"name":    p.Name,
			"label":   p.Label,
			"baseUrl": p.BaseURL,
			"models":  p.Models,
			"console": p.Console,
			"hasKey":  false,
			"active":  store.Active == p.Name,
		}
		if saved, ok := store.Providers[p.Name]; ok && saved != nil {
			entry["hasKey"] = saved.APIKey != ""
			if saved.BaseURL != "" {
				entry["baseUrl"] = saved.BaseURL
			}
			if len(saved.Models) > 0 {
				entry["models"] = saved.Models
			}
			if saved.ApprovalPolicy != "" {
				entry["approvalPolicy"] = saved.ApprovalPolicy
			}
			if saved.SandboxPolicy != "" {
				entry["sandboxPolicy"] = saved.SandboxPolicy
			}
			if len(saved.ExtraParams) > 0 {
				entry["extraParams"] = saved.ExtraParams
			}
			if saved.ReasoningEffort != "" {
				entry["reasoningEffort"] = saved.ReasoningEffort
			}
			if saved.ReasoningSummary != "" {
				entry["reasoningSummary"] = saved.ReasoningSummary
			}
			if saved.BaseInstructions != "" {
				entry["baseInstructions"] = saved.BaseInstructions
			}
			if saved.ToolsWebSearch != nil {
				entry["toolsWebSearch"] = *saved.ToolsWebSearch
			}
			if saved.ModelContextWindow > 0 {
				entry["modelContextWindow"] = saved.ModelContextWindow
			}
		}
		providers = append(providers, entry)
	}
	s.sendResponse(id, map[string]any{
		"providers":   providers,
		"activeModel": s.cfg.Model,
	})
}

// ModelProviderSaveParams is the modelProvider/save request.
// ModelProviderSaveParams 是 modelProvider/save 请求。
type ModelProviderSaveParams struct {
	// Provider is the provider name (must match a preset or "custom").
	// Provider 是供应商名（须为预设之一或 "custom"）。
	Provider string `json:"provider"`
	// APIKey is the secret key; empty keeps the stored one.
	// APIKey 是密钥；留空表示沿用已保存的密钥。
	APIKey string `json:"apiKey,omitempty"`
	// BaseURL overrides the preset endpoint (required for "custom").
	// BaseURL 覆盖预设端点（"custom" 时必填）。
	BaseURL string `json:"baseUrl,omitempty"`
	// Model is the single model id to activate.
	// Model 是要启用的单个模型 id。
	Model string `json:"model,omitempty"`
	// ApprovalPolicy is the approval policy to store/apply ("never" or
	// "on-request"); empty keeps the stored one.
	// ApprovalPolicy 是要保存/应用的审批策略（"never" 或
	// "on-request"）；留空沿用已保存的值。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// SandboxPolicy is the sandbox policy to store/apply ("read-only",
	// "workspace-write" or "danger-full-access"); empty keeps the stored one.
	// SandboxPolicy 是要保存/应用的沙箱策略（"read-only"、
	// "workspace-write" 或 "danger-full-access"）；留空沿用已保存的值。
	SandboxPolicy string `json:"sandboxPolicy,omitempty"`
	// ExtraParams holds provider-specific top-level request fields (e.g.
	// reasoning knobs) merged into every model request body; empty keeps
	// the stored one.
	// ExtraParams 是要保存的顶层请求字段（如推理参数），合并进每个模型
	// 请求体；留空沿用已保存的值。
	ExtraParams json.RawMessage `json:"extraParams,omitempty"`
	// ReasoningEffort is the model-level reasoning effort to store/apply
	// ("none", "low", "medium" or "high"); empty keeps the stored one.
	// ReasoningEffort 是要保存/应用的模型级推理强度（"none"、"low"、
	// "medium" 或 "high"）；留空沿用已保存的值。
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// ReasoningSummary is the reasoning summary preference to store/apply
	// ("auto", "concise" or "detailed"); empty keeps the stored one.
	// ReasoningSummary 是要保存/应用的推理摘要偏好（"auto"、"concise" 或
	// "detailed"）；留空沿用已保存的值。
	ReasoningSummary string `json:"reasoningSummary,omitempty"`
	// BaseInstructions overrides the system prompt; empty keeps the
	// stored/default one.
	// BaseInstructions 覆盖系统提示词；留空沿用已保存/默认值。
	BaseInstructions string `json:"baseInstructions,omitempty"`
	// ToolsWebSearch enables/disables the web_search tool; nil keeps the
	// stored/default one.
	// ToolsWebSearch 启用/禁用 web_search 工具；nil 沿用已保存/默认值。
	ToolsWebSearch *bool `json:"toolsWebSearch,omitempty"`
	// ModelContextWindow overrides the context window; zero keeps the
	// stored/default one.
	// ModelContextWindow 覆盖上下文窗口；零沿用已保存/默认值。
	ModelContextWindow int `json:"modelContextWindow,omitempty"`
	// Activate switches the server's active provider/model when true.
	// Activate 为 true 时切换服务端当前启用的供应商与模型。
	Activate bool `json:"activate,omitempty"`
	// ConversationId optionally names a live thread to hot-swap to the saved
	// provider/model right away (applied between turns, next turn uses it).
	// ConversationId 可选指定一个活跃线程，保存后立即对其热替换为该
	// 供应商/模型（轮次间应用，下一轮生效）。
	ConversationId string `json:"conversationId,omitempty"`
}

// handleModelProviderSave stores a provider entry and optionally activates
// it: the server-level apiKey/baseURL/config are hot-updated so every NEW
// conversation (thread spawn) immediately uses the new provider. Existing
// threads keep their original client.
// handleModelProviderSave 保存供应商配置并可选择启用：热更新 server 级
// apiKey/baseURL/config，使所有新会话立即使用新供应商；既有线程不变。
func (s *Server) handleModelProviderSave(id json.RawMessage, params json.RawMessage) {
	var p ModelProviderSaveParams
	if err := json.Unmarshal(params, &p); err != nil || p.Provider == "" {
		s.sendError(id, ErrCodeInvalidParams, "invalid modelProvider/save params")
		return
	}
	var preset *providerPreset
	for i := range providerPresets {
		if providerPresets[i].Name == p.Provider {
			preset = &providerPresets[i]
			break
		}
	}
	if preset == nil {
		s.sendError(id, ErrCodeInvalidParams, "unknown provider: "+p.Provider)
		return
	}

	store := loadProviderStore(s.providersPath())
	entry := store.Providers[p.Provider]
	if entry == nil {
		entry = &ModelProviderEntry{BaseURL: preset.BaseURL, Models: preset.Models}
	}
	if p.APIKey != "" {
		entry.APIKey = p.APIKey
	}
	if p.BaseURL != "" {
		entry.BaseURL = p.BaseURL
	} else if entry.BaseURL == "" {
		entry.BaseURL = preset.BaseURL
	}
	if p.Model != "" {
		entry.Models = []string{p.Model}
	}
	// Approval / sandbox are validated eagerly: a typo fails the request.
	// 审批 / 沙箱先校验：拼写错误直接报请求错误。
	if p.ApprovalPolicy != "" {
		if _, err := config.ParseApprovalPolicy(p.ApprovalPolicy); err != nil {
			s.sendError(id, ErrCodeInvalidParams, fmt.Sprintf("invalid approvalPolicy %q: %v", p.ApprovalPolicy, err))
			return
		}
		entry.ApprovalPolicy = p.ApprovalPolicy
	}
	if p.SandboxPolicy != "" {
		if _, err := config.ParseSandboxPolicy(p.SandboxPolicy); err != nil {
			s.sendError(id, ErrCodeInvalidParams, fmt.Sprintf("invalid sandboxPolicy %q: %v", p.SandboxPolicy, err))
			return
		}
		entry.SandboxPolicy = p.SandboxPolicy
	}
	if len(p.ExtraParams) > 0 {
		var probe map[string]any
		if err := json.Unmarshal(p.ExtraParams, &probe); err != nil {
			s.sendError(id, ErrCodeInvalidParams, "extraParams must be a JSON object")
			return
		}
		entry.ExtraParams = p.ExtraParams
	}
	switch p.ReasoningEffort {
	case "", "none", "low", "medium", "high":
		entry.ReasoningEffort = p.ReasoningEffort
	default:
		s.sendError(id, ErrCodeInvalidParams, "reasoningEffort must be none, low, medium or high")
		return
	}
	switch p.ReasoningSummary {
	case "", "auto", "concise", "detailed":
		entry.ReasoningSummary = p.ReasoningSummary
	default:
		s.sendError(id, ErrCodeInvalidParams, "reasoningSummary must be auto, concise or detailed")
		return
	}
	if p.BaseInstructions != "" {
		entry.BaseInstructions = p.BaseInstructions
	}
	if p.ToolsWebSearch != nil {
		entry.ToolsWebSearch = p.ToolsWebSearch
	}
	if p.ModelContextWindow > 0 {
		entry.ModelContextWindow = p.ModelContextWindow
	}
	if entry.APIKey == "" {
		s.sendError(id, ErrCodeInvalidParams, "API key is required")
		return
	}
	if entry.BaseURL == "" {
		s.sendError(id, ErrCodeInvalidParams, "baseUrl is required for custom provider")
		return
	}
	store.Providers[p.Provider] = entry
	if p.Activate {
		store.Active = p.Provider
	}
	if err := saveProviderStore(s.providersPath(), store); err != nil {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("failed to save provider: %v", err))
		return
	}

	// Hot-swap the server defaults for new conversations.
	// 热更新 server 级默认值，作用于之后新建的会话。
	if p.Activate {
		s.mu.Lock()
		s.apiKey = entry.APIKey
		s.baseURL = entry.BaseURL
		cfg := *s.cfg
		cfg.ModelProvider = p.Provider
		cfg.BaseURL = entry.BaseURL
		// Sync the fallback model list with the active provider so the
		// whole config reflects one provider (no stale leftovers from an
		// older config.json).
		// 用启用供应商的模型列表同步降级列表，使整个 Config 反映单一
		// 供应商（不残留旧 config.json 的过时内容）。
		cfg.Models = append([]string(nil), entry.Models...)
		if p.Model != "" {
			cfg.Model = p.Model
		} else if len(entry.Models) > 0 {
			cfg.Model = entry.Models[0]
		}
		// Apply the provider's approval / sandbox policy to new threads.
		// 将该供应商的审批 / 沙箱策略应用到之后的线程。
		if entry.ApprovalPolicy != "" {
			if ap, err := config.ParseApprovalPolicy(entry.ApprovalPolicy); err == nil {
				cfg.ApprovalPolicy = ap
			}
		}
		if entry.SandboxPolicy != "" {
			if sp, err := config.ParseSandboxPolicy(entry.SandboxPolicy); err == nil {
				cfg.SandboxPolicy = sp
			}
		}
		cfg.ModelExtraParams = entry.ExtraParams
		cfg.ModelReasoningEffort = entry.ReasoningEffort
		cfg.ModelReasoningSummary = entry.ReasoningSummary
		applyAgentParams(&cfg, entry)
		s.cfg = &cfg
		activeModel := cfg.Model
		s.mu.Unlock()

		// Hot-swap the caller's live thread too, if requested: its next turn
		// immediately uses the newly activated provider/model and the saved
		// approval/sandbox policies. Instructions and cwd are kept.
		// 如调用方指定，则同时热替换其活跃线程：下一轮立即使用新启用的
		// 供应商/模型以及保存的审批/沙箱策略。系统提示词与工作目录不变。
		if p.ConversationId != "" {
			s.mu.Lock()
			ts := s.threads[p.ConversationId]
			s.mu.Unlock()
			if ts != nil {
				ts.ACTX.UpdateSettings(&protocol.SettingsUpdate{
					APIKey:           entry.APIKey,
					BaseURL:          entry.BaseURL,
					Model:            activeModel,
					ExtraParams:      entry.ExtraParams,
					ReasoningEffort:  entry.ReasoningEffort,
					ReasoningSummary: entry.ReasoningSummary,
					ApprovalPolicy:   entry.ApprovalPolicy,
					SandboxPolicy:    entry.SandboxPolicy,
				})
				ts.model = activeModel
				ts.provider = p.Provider
			}
		}
	}
	s.sendResponse(id, map[string]any{
		"provider":      p.Provider,
		"activated":     p.Activate,
		"model":         s.cfg.Model,
		"contextWindow": s.cfg.ModelContextWindow,
	})
}

// --- Account handlers ---
// --- 账户处理程序 ---

func (s *Server) handleAccountRead(id json.RawMessage, params json.RawMessage) {
	token, _ := login.LoadToken(s.cfg.ACTXHome)

	resp := AccountReadResponse{
		Account:            nil,
		RequiresOpenaiAuth: false,
	}

	if token != nil && token.IsValid() {
		accountType := "api_key"
		if token.APIKey == "" {
			accountType = "chatgpt"
		}
		resp.Account = &AccountInfo{
			Type:             accountType,
			Email:            token.Email,
			PlanType:         token.AccountID,
			CredentialSource: "stored",
		}
	} else {
		resp.RequiresOpenaiAuth = true
	}

	s.sendResponse(id, resp)
}

func (s *Server) handleAccountRateLimits(id json.RawMessage, _ json.RawMessage) {
	resp := AccountRateLimitsResponse{
		Used:  0,
		Limit: 0,
	}
	s.sendResponse(id, resp)
}

func (s *Server) handleAccountLoginStart(id json.RawMessage, _ json.RawMessage) {
	// Device-code login is not supported in the Go implementation.
	// 设备码登录在 Go 实现中不受支持。
	// Return an error indicating the user should use `ACTX login` on the CLI.
	// 返回错误，提示用户应在 CLI 上使用 `ACTX login`。
	s.sendError(id, ErrCodeInternal, "device-code login is not supported; run 'ACTX login' on the CLI instead")
}

// --- Config handlers ---
// --- 配置处理程序 ---

func (s *Server) handleConfigRead(id json.RawMessage, _ json.RawMessage) {
	s.sendResponse(id, map[string]any{
		"model":          s.cfg.Model,
		"modelProvider":  s.cfg.ModelProvider,
		"approvalPolicy": s.cfg.ApprovalPolicy.String(),
		"sandbox":        s.cfg.SandboxPolicy.String(),
	})
}

func (s *Server) handleConfigList(id json.RawMessage, _ json.RawMessage) {
	s.sendResponse(id, map[string]any{
		"data": []any{
			map[string]any{
				"model":          s.cfg.Model,
				"modelProvider":  s.cfg.ModelProvider,
				"approvalPolicy": s.cfg.ApprovalPolicy.String(),
				"sandbox":        s.cfg.SandboxPolicy.String(),
			},
		},
	})
}

// --- Helpers ---
// --- 辅助函数 ---

// threadStateToThread converts internal threadState to a Thread.
// threadStateToThread 将内部 threadState 转换为 Thread。
func (s *Server) threadStateToThread(ts *threadState) Thread {
	status := ThreadStatus{Type: "idle"}
	if ts.activeTurn != "" {
		flags := []string{}
		status = ThreadStatus{Type: "active", ActiveFlags: &flags}
	}

	turns := make([]Turn, len(ts.turns))
	copy(turns, ts.turns)

	recency := ts.updatedAt
	return Thread{
		ID:            ts.id,
		SessionID:     ts.id,
		Preview:       ts.preview,
		Ephemeral:     false,
		ModelProvider: ts.provider,
		CreatedAt:     ts.createdAt,
		UpdatedAt:     ts.updatedAt,
		RecencyAt:     &recency,
		Status:        status,
		Cwd:           ts.cwd,
		CliVersion:    "0.1.0",
		Source:        "codex_cli",
		Turns:         turns,
	}
}

// getDefaultModels returns the model list for the active provider (models
// saved in providers.json) plus the base config model as default.
// getDefaultModels 返回当前启用供应商的模型列表（providers.json），
// 并以基础配置中的模型作为默认项。
func (s *Server) getDefaultModels() []ModelInfo {
	models := []ModelInfo{{
		ID:          s.cfg.Model,
		Model:       s.cfg.Model,
		DisplayName: s.cfg.Model,
		Hidden:      false,
		SupportedReasoningEfforts: []ReasoningEffortOption{
			{ReasoningEffort: "low"},
			{ReasoningEffort: "medium"},
			{ReasoningEffort: "high"},
		},
		DefaultReasoningEffort: "medium",
		IsDefault:              true,
	}}
	store := loadProviderStore(s.providersPath())
	if entry := store.Providers[store.Active]; entry != nil {
		seen := map[string]bool{s.cfg.Model: true}
		for _, m := range entry.Models {
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			models = append(models, ModelInfo{
				ID:          m,
				Model:       m,
				DisplayName: m,
				Hidden:      false,
				SupportedReasoningEfforts: []ReasoningEffortOption{
					{ReasoningEffort: "low"},
					{ReasoningEffort: "medium"},
					{ReasoningEffort: "high"},
				},
				DefaultReasoningEffort: "medium",
				IsDefault:              false,
			})
		}
	}
	return models
}

// consumeEvents reads events from a thread's ACTX agent and converts them
// consumeEvents 从线程的 ACTX 代理读取事件，并将其转换为
// to JSON-RPC notifications.
// JSON-RPC 通知。
func (s *Server) consumeEvents(ctx context.Context, threadID string) {
	s.mu.Lock()
	ts, ok := s.threads[threadID]
	s.mu.Unlock()
	if !ok {
		return
	}

	for {
		ev, ok := ts.ACTX.NextEvent()
		if !ok {
			break
		}
		// Context compaction forks the conversation onto a new thread id:
		// migrate the server-side thread entry before bridging any further
		// events, so notifications from now on carry the new id.
		// 上下文压缩会把会话派生到新线程 id：先迁移服务端线程条目再桥接
		// 后续事件，使之后的通知都携带新 id。
		if ev.Msg.Type == protocol.EvContextCompacted {
			if newID := s.handleContextCompacted(threadID, ts, ev.Msg); newID != "" {
				threadID = newID
			}
			continue
		}
		s.bridgeEvent(threadID, ts, ev)
	}
}

// handleContextCompacted migrates the in-memory thread state from the old id
// to the new id reported by the agent and notifies the client. The old
// rollout and thread log on disk are intentionally left untouched so the
// previous conversation remains traceable. Returns the new thread id on
// success, or "" when compaction failed.
// handleContextCompacted 把内存中的线程状态从旧 id 迁移到代理上报的新 id，
// 并通知客户端。磁盘上的旧 rollout 与线程日志有意保持不变，使之前的对话
// 仍可追溯。成功时返回新线程 id，失败时返回 ""。
func (s *Server) handleContextCompacted(oldID string, ts *threadState, msg protocol.EventMsg) string {
	if msg.ErrorMsg != "" || msg.NewThreadID == "" || msg.NewThreadID == oldID {
		errMsg := msg.ErrorMsg
		if errMsg == "" {
			errMsg = "compaction did not produce a new conversation"
		}
		s.sendNotification("context/compacted", ContextCompactedParams{
			ConversationID: oldID,
			Error:          errMsg,
		})
		return ""
	}
	newID := msg.NewThreadID

	s.mu.Lock()
	if cur, ok := s.threads[oldID]; ok && cur == ts {
		delete(s.threads, oldID)
		ts.id = newID
		ts.updatedAt = time.Now().Unix()
		s.threads[newID] = ts
	}
	// Re-key any pending approval requests tied to the old thread id.
	// 将绑定旧线程 id 的待决审批请求改挂到新 id。
	for _, pa := range s.pendingApprovals {
		if pa != nil && pa.threadID == oldID {
			pa.threadID = newID
		}
	}
	s.mu.Unlock()

	s.sendNotification("context/compacted", ContextCompactedParams{
		ConversationID:    oldID,
		NewConversationID: newID,
	})
	return newID
}

// handleContextCompact queues a manual compaction op for the given thread.
// If the thread is not in memory (e.g. the app-server restarted since the
// conversation was opened), it is first rebuilt from its on-disk rollout
// under the same id so compaction works on restored conversations too. The
// result arrives asynchronously via a context/compacted notification.
// handleContextCompact 为指定线程排队一次手动压缩操作。若线程不在内存中
// （例如打开该会话后 app-server 重启过），先用磁盘上的 rollout 以同一 id
// 重建线程，使恢复的会话也能压缩。结果通过 context/compacted 通知异步返回。
func (s *Server) handleContextCompact(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var p struct {
		ThreadID       string `json:"threadId"`
		ConversationID string `json:"conversationId"`
		Legacy         bool   `json:"legacy,omitempty"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			s.sendError(id, ErrCodeInvalidParams, "invalid context/compact params")
			return
		}
	}
	threadID := p.ThreadID
	if threadID == "" {
		threadID = p.ConversationID
	}
	if threadID == "" {
		s.sendError(id, ErrCodeInvalidParams, "threadId or conversationId is required")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[threadID]
	s.mu.Unlock()

	if !ok {
		// Rebuild the thread from its saved rollout under the same id.
		// 从保存的 rollout 以同一 id 重建线程。
		ro, err := rollout.Load(filepath.Join(s.cfg.ACTXHome, "rollouts"), threadID)
		if err != nil || len(ro.Entries) == 0 {
			s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", threadID))
			return
		}
		items := make([]protocol.ResponseItem, 0, len(ro.Entries))
		for _, e := range ro.Entries {
			items = append(items, e.Item)
		}
		threadCfg := *s.cfg
		if ro.Meta.Cwd != "" {
			threadCfg.Cwd = ro.Meta.Cwd
		}
		ts, err = s.spawnThread(ctx, &threadCfg, threadID, threadCfg.Cwd, p.Legacy, items)
		if err != nil {
			s.sendError(id, ErrCodeInternal, fmt.Sprintf("failed to resume thread: %v", err))
			return
		}
	}

	ts.ACTX.Submit(protocol.NewCompactOp(false))
	s.sendResponse(id, map[string]any{"ok": true})
}
