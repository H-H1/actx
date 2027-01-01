// Package appserver implements the ACTX App Server protocol over stdio.
// 包 appserver 通过标准输入输出实现 ACTX App Server 协议。
// It speaks newline-delimited JSON-RPC 2.0 following the official codex
// 它使用换行分隔的 JSON-RPC 2.0，遵循官方 codex app-server v2 规格的线格式
// app-server v2 wire shape (outbound messages carry no "jsonrpc" header),
// （出站消息不带 "jsonrpc" 头），并同时支持旧一代 Electron 桌面端的方法别名。
// and additionally supports the legacy Electron desktop method aliases.
//
// The server reads JSON-RPC requests from stdin and writes responses and
// 服务器从标准输入读取 JSON-RPC 请求，并将响应和通知写入标准输出。
// notifications to stdout. It bridges the internal agent SQ/EQ protocol to
// 它将内部代理的 SQ/EQ 协议桥接到应用服务器 JSON-RPC 协议。
// the app-server JSON-RPC protocol.
package appserver

import "encoding/json"

// --- Wire types ---
// --- 线格式类型 ---

// JSONRPCRequest is a JSON-RPC 2.0 request with an id.
// JSONRPCRequest 是带有 id 的 JSON-RPC 2.0 请求。
// The JSONRPC field exists only to keep struct parity with the input side;
// JSONRPC 字段仅用于保持与输入侧结构的一致性；
// it is tagged json:"-" so outbound requests omit the "jsonrpc" header,
// 它标记为 json:"-"，因此出站请求不写 "jsonrpc" 头，
// matching the official app-server v2 wire format.
// 与官方 app-server v2 线格式一致。
type JSONRPCRequest struct {
	// JSONRPC is the protocol version string; never serialized.
	// JSONRPC 是协议版本字符串；永不序列化。
	JSONRPC string `json:"-"`
	// ID is the request identifier used to match the response.
	// ID 是用于匹配响应的请求标识符。
	ID json.RawMessage `json:"id"`
	// Method is the name of the method to invoke.
	// Method 是要调用的方法名称。
	Method string `json:"method"`
	// Params holds the raw parameters for the method.
	// Params 保存方法的原始参数。
	Params json.RawMessage `json:"params,omitempty"`
}

// JSONRPCNotification is a JSON-RPC 2.0 notification (no id).
// JSONRPCNotification 是 JSON-RPC 2.0 通知（无 id）。
// The JSONRPC field is tagged json:"-" so outbound notifications omit the
// JSONRPC 字段标记为 json:"-"，因此出站通知不写 "jsonrpc" 头，
// "jsonrpc" header, matching the official app-server v2 wire format.
// 与官方 app-server v2 线格式一致。
type JSONRPCNotification struct {
	// JSONRPC is the protocol version string; never serialized.
	// JSONRPC 是协议版本字符串；永不序列化。
	JSONRPC string `json:"-"`
	// Method is the notification method name.
	// Method 是通知方法的名称。
	Method string `json:"method"`
	// Params holds the raw parameters for the notification.
	// Params 保存通知的原始参数。
	Params json.RawMessage `json:"params,omitempty"`
}

// JSONRPCResponse is a JSON-RPC 2.0 response to a request.
// JSONRPCResponse 是针对请求的 JSON-RPC 2.0 响应。
// The JSONRPC field is tagged json:"-" so outbound responses omit the
// JSONRPC 字段标记为 json:"-"，因此出站响应不写 "jsonrpc" 头，
// "jsonrpc" header, matching the official app-server v2 wire format.
// 与官方 app-server v2 线格式一致。
type JSONRPCResponse struct {
	// JSONRPC is the protocol version string; never serialized.
	// JSONRPC 是协议版本字符串；永不序列化。
	JSONRPC string `json:"-"`
	// ID is the identifier of the request this response matches.
	// ID 是此响应所匹配请求的标识符。
	ID json.RawMessage `json:"id"`
	// Result holds the raw result payload on success.
	// Result 保存成功时的原始结果负载。
	Result json.RawMessage `json:"result,omitempty"`
	// Error holds the error object on failure.
	// Error 保存失败时的错误对象。
	Error *JSONRPCError `json:"error,omitempty"`
}

// JSONRPCError is a JSON-RPC 2.0 error object.
// JSONRPCError 是 JSON-RPC 2.0 错误对象。
type JSONRPCError struct {
	// Code is the numeric error code.
	// Code 是数字错误码。
	Code int `json:"code"`
	// Message is a short description of the error.
	// Message 是错误的简短描述。
	Message string `json:"message"`
	// Data is optional additional error data.
	// Data 是可选的附加错误数据。
	Data json.RawMessage `json:"data,omitempty"`
}

// Standard JSON-RPC error codes plus the app-server gate code.
// 标准 JSON-RPC 错误码以及应用服务器门控错误码。
const (
	ErrCodeParseError     = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603
	// ErrCodeGate is used for lifecycle gate errors: requests before
	// ErrCodeGate 用于生命周期门控错误：initialize 之前的请求、
	// initialize, duplicate initialize, and steering an inactive turn.
	// 重复 initialize、以及对不活动轮次的引导。
	ErrCodeGate = -32000
)

// newResponse creates a successful JSON-RPC response.
// newResponse 创建一个成功的 JSON-RPC 响应。
func newResponse(id json.RawMessage, result any) JSONRPCResponse {
	data, _ := json.Marshal(result)
	return JSONRPCResponse{
		ID:     id,
		Result: data,
	}
}

// newErrorResponse creates an error JSON-RPC response.
// newErrorResponse 创建一个错误 JSON-RPC 响应。
func newErrorResponse(id json.RawMessage, code int, message string) JSONRPCResponse {
	return JSONRPCResponse{
		ID: id,
		Error: &JSONRPCError{
			Code:    code,
			Message: message,
		},
	}
}

// newNotification creates a JSON-RPC notification.
// newNotification 创建一个 JSON-RPC 通知。
func newNotification(method string, params any) JSONRPCNotification {
	data, _ := json.Marshal(params)
	return JSONRPCNotification{
		Method: method,
		Params: data,
	}
}

// mustMarshal marshals v into a RawMessage, falling back to JSON null.
// mustMarshal 将 v 序列化为 RawMessage，失败时回退为 JSON null。
func mustMarshal(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return json.RawMessage(data)
}

// --- Initialize types ---
// --- 初始化类型 ---

// InitializeParams is the client->server initialize request.
// InitializeParams 是客户端到服务器的初始化请求。
type InitializeParams struct {
	// ClientInfo identifies the connecting client.
	// ClientInfo 标识连接的客户端。
	ClientInfo ClientInfo `json:"clientInfo"`
	// Capabilities declares optional client capabilities.
	// Capabilities 声明可选的客户端能力。
	Capabilities *InitializeCapabilities `json:"capabilities,omitempty"`
}

// ClientInfo identifies the connecting client.
// ClientInfo 标识连接的客户端。
type ClientInfo struct {
	// Name is the client application name.
	// Name 是客户端应用程序名称。
	Name string `json:"name"`
	// Title is an optional human-readable client title.
	// Title 是可选的人类可读的客户端标题。
	Title string `json:"title,omitempty"`
	// Version is the client application version.
	// Version 是客户端应用程序版本。
	Version string `json:"version"`
}

// InitializeCapabilities declares client capabilities.
// InitializeCapabilities 声明客户端能力。
type InitializeCapabilities struct {
	// ExperimentalAPI indicates whether the client accepts experimental APIs.
	// ExperimentalAPI 指示客户端是否接受实验性 API。
	ExperimentalAPI bool `json:"experimentalApi,omitempty"`
	// RequestAttestation indicates whether the client requests attestation.
	// RequestAttestation 指示客户端是否请求证明。
	RequestAttestation bool `json:"requestAttestation,omitempty"`
	// OptOutNotificationMethods lists notification methods the client opts out of.
	// OptOutNotificationMethods 列出客户端选择退出的通知方法。
	OptOutNotificationMethods []string `json:"optOutNotificationMethods,omitempty"`
	// McpServerOpenaiFormElicitation indicates support for OpenAI-form elicitation in MCP servers.
	// McpServerOpenaiFormElicitation 指示对 MCP 服务器中 OpenAI 表单引导的支持。
	McpServerOpenaiFormElicitation bool `json:"mcpServerOpenaiFormElicitation,omitempty"`
}

// InitializeResponse is the server's response to initialize.
// InitializeResponse 是服务器对初始化的响应。
type InitializeResponse struct {
	// UserAgent is the server's user agent string, e.g.
	// UserAgent 是服务器的用户代理字符串，例如
	// "actx/0.1.0 (windows; windows) harbor; 1.2.3".
	// "actx/0.1.0 (windows; windows) harbor; 1.2.3"。
	UserAgent string `json:"userAgent"`
	// ACTXHome is the ACTX home directory path (JSON key "codexHome").
	// ACTXHome 是 ACTX 主目录路径（JSON 键为 "codexHome"）。
	ACTXHome string `json:"codexHome"`
	// PlatformFamily is the platform family, e.g. "unix" or "windows".
	// PlatformFamily 是平台族，例如 "unix" 或 "windows"。
	PlatformFamily string `json:"platformFamily"`
	// PlatformOS is the operating system name.
	// PlatformOS 是操作系统名称。
	PlatformOS string `json:"platformOs"`
	// LaunchID is a per-process random id; clients compare it with the
	// persisted value to detect an app-server restart.
	// LaunchID 是每进程随机 id；客户端与持久化的值比对以检测
	// app-server 重启。
	LaunchID string `json:"launchId,omitempty"`
	// ContextWindow is the effective model context-window token limit (from
	// the active provider's saved override or the default), used by the
	// client to render token-usage ring/tooltip against the real limit.
	// ContextWindow 是生效的模型上下文窗口上限（来自当前供应商保存的
	// 覆盖值或默认值），供客户端按真实上限渲染 token 用量圆环/浮窗。
	ContextWindow int `json:"contextWindow,omitempty"`
}

// --- Thread / Turn / item types (v2) ---
// --- 线程 / 轮次 / 项目类型（v2）---

// Thread represents a ACTX conversation thread in the v2 wire shape.
// Thread 表示 v2 线格式下的一个 ACTX 对话线程。
type Thread struct {
	// ID is the unique thread identifier.
	// ID 是唯一的线程标识符。
	ID string `json:"id"`
	// SessionID is the associated agent session identifier.
	// SessionID 是关联的代理会话标识符。
	SessionID string `json:"sessionId"`
	// ForkedFromId is the thread this one was forked from; null when unset.
	// ForkedFromId 是本线程分叉自的线程；未设置时为 null。
	ForkedFromID *string `json:"forkedFromId"`
	// ParentThreadId is the parent thread for spawned threads; null when unset.
	// ParentThreadId 是派生线程的父线程；未设置时为 null。
	ParentThreadID *string `json:"parentThreadId"`
	// Preview is the first user message truncated to 80 characters.
	// Preview 是首条用户消息截断到 80 字符的预览。
	Preview string `json:"preview"`
	// Ephemeral indicates whether the thread is ephemeral.
	// Ephemeral 指示线程是否为临时线程。
	Ephemeral bool `json:"ephemeral"`
	// ModelProvider is the provider of the model used by the thread.
	// ModelProvider 是线程所用模型的提供者。
	ModelProvider string `json:"modelProvider"`
	// CreatedAt is the Unix timestamp of thread creation.
	// CreatedAt 是线程创建的 Unix 时间戳。
	CreatedAt int64 `json:"createdAt"`
	// UpdatedAt is the Unix timestamp of the last update.
	// UpdatedAt 是最后更新的 Unix 时间戳。
	UpdatedAt int64 `json:"updatedAt"`
	// RecencyAt is the Unix timestamp used for recency sorting; null when unset.
	// RecencyAt 是用于近期排序的 Unix 时间戳；未设置时为 null。
	RecencyAt *int64 `json:"recencyAt"`
	// Status is the current status of the thread.
	// Status 是线程的当前状态。
	Status ThreadStatus `json:"status"`
	// Path is the resumable conversation file path; null in this implementation.
	// Path 是可恢复的会话文件路径；本实现中为 null。
	Path *string `json:"path"`
	// Cwd is the working directory of the thread.
	// Cwd 是线程的工作目录。
	Cwd string `json:"cwd"`
	// CliVersion is the CLI version that created the thread.
	// CliVersion 是创建线程的 CLI 版本。
	CliVersion string `json:"cliVersion"`
	// Source is the session source kind, always "codex_cli" here.
	// Source 是会话来源类型，此处恒为 "codex_cli"。
	Source string `json:"source"`
	// ThreadSource is the thread source; null in this implementation.
	// ThreadSource 是线程来源；本实现中为 null。
	ThreadSource *string `json:"threadSource"`
	// AgentNickname is the agent nickname; null when unset.
	// AgentNickname 是代理昵称；未设置时为 null。
	AgentNickname *string `json:"agentNickname"`
	// AgentRole is the agent role; null when unset.
	// AgentRole 是代理角色；未设置时为 null。
	AgentRole *string `json:"agentRole"`
	// GitInfo carries repository metadata; null in this implementation.
	// GitInfo 携带仓库元数据；本实现中为 null。
	GitInfo json.RawMessage `json:"gitInfo"`
	// Name is the optional thread name; null means unset.
	// Name 是可选的线程名称；null 表示未设置。
	Name *string `json:"name"`
	// Turns is the list of turns in the thread.
	// Turns 是线程中的轮次列表。
	Turns []Turn `json:"turns"`
}

// ThreadStatus describes the current state of a thread.
// ThreadStatus 描述线程的当前状态。
type ThreadStatus struct {
	// Type is the status type: "idle", "active", "notLoaded" or "systemError".
	// Type 是状态类型："idle"、"active"、"notLoaded" 或 "systemError"。
	Type string `json:"type"`
	// ActiveFlags lists active-state flags; present only when active.
	// ActiveFlags 列出活动状态标志；仅活动状态时存在。
	ActiveFlags *[]string `json:"activeFlags,omitempty"`
}

// Turn represents a single turn within a thread.
// Turn 表示线程中的一个单轮对话。
type Turn struct {
	// ID is the unique turn identifier.
	// ID 是唯一的轮次标识符。
	ID string `json:"id"`
	// Items holds the typed thread items produced in the turn.
	// Items 保存轮次中产出的强类型线程项目。
	Items []any `json:"items"`
	// ItemsView is the item view mode, always "full".
	// ItemsView 是项目视图模式，恒为 "full"。
	ItemsView string `json:"itemsView"`
	// Status is "inProgress", "completed", "interrupted" or "failed".
	// Status 是 "inProgress"、"completed"、"interrupted" 或 "failed"。
	Status string `json:"status"`
	// Error describes a failed turn; null when the turn did not fail.
	// Error 描述失败的轮次；轮次未失败时为 null。
	Error *TurnError `json:"error"`
	// StartedAt is the Unix-second timestamp the turn started; null if unknown.
	// StartedAt 是轮次开始的 Unix 秒时间戳；未知时为 null。
	StartedAt *int64 `json:"startedAt"`
	// CompletedAt is the Unix-second timestamp the turn completed; null while running.
	// CompletedAt 是轮次完成的 Unix 秒时间戳；运行中为 null。
	CompletedAt *int64 `json:"completedAt"`
	// DurationMs is the turn duration in milliseconds; null while running.
	// DurationMs 是轮次时长（毫秒）；运行中为 null。
	DurationMs *int64 `json:"durationMs"`
}

// TurnError describes why a turn failed.
// TurnError 描述轮次失败的原因。
type TurnError struct {
	// Message is the human-readable failure message.
	// Message 是人类可读的失败消息。
	Message string `json:"message"`
}

// UserMessageItem is a userMessage thread item.
// UserMessageItem 是 userMessage 线程项目。
type UserMessageItem struct {
	// Type is the item type discriminator, always "userMessage".
	// Type 是项目类型判别值，恒为 "userMessage"。
	Type string `json:"type"`
	// ID is the unique item identifier ("user-"+turnID).
	// ID 是唯一的项目标识符（"user-"+turnID）。
	ID string `json:"id"`
	// ClientID is the client-side message id; always null here.
	// ClientID 是客户端消息 id；此处恒为 null。
	ClientID *string `json:"clientId"`
	// Content is the raw user input array, preserved verbatim.
	// Content 是原始用户输入数组，原样保留。
	Content []UserInput `json:"content"`
}

// AgentMessageItem is an agentMessage thread item.
// AgentMessageItem 是 agentMessage 线程项目。
type AgentMessageItem struct {
	// Type is the item type discriminator, always "agentMessage".
	// Type 是项目类型判别值，恒为 "agentMessage"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Text is the completed assistant message text.
	// Text 是已完成的助手消息文本。
	Text string `json:"text"`
	// Phase is the message phase; always null here.
	// Phase 是消息阶段；此处恒为 null。
	Phase json.RawMessage `json:"phase"`
	// MemoryCitation is the citation metadata; always null here.
	// MemoryCitation 是引用元数据；此处恒为 null。
	MemoryCitation json.RawMessage `json:"memoryCitation"`
}

// ReasoningItem is a reasoning thread item.
// ReasoningItem 是 reasoning 线程项目。
type ReasoningItem struct {
	// Type is the item type discriminator, always "reasoning".
	// Type 是项目类型判别值，恒为 "reasoning"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Summary holds the reasoning summary segments.
	// Summary 保存推理摘要分段。
	Summary []string `json:"summary"`
	// Content holds the raw reasoning text segments.
	// Content 保存原始推理文本分段。
	Content []string `json:"content"`
}

// CommandExecutionItem is a commandExecution thread item.
// CommandExecutionItem 是 commandExecution 线程项目。
type CommandExecutionItem struct {
	// Type is the item type discriminator, always "commandExecution".
	// Type 是项目类型判别值，恒为 "commandExecution"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Command is the command line as a single string (not an argv array).
	// Command 是单字符串形式的命令行（不是 argv 数组）。
	Command string `json:"command"`
	// Cwd is the working directory the command ran in.
	// Cwd 是命令运行的工作目录。
	Cwd string `json:"cwd"`
	// ProcessID is the OS process id; always null here.
	// ProcessID 是操作系统进程 id；此处恒为 null。
	ProcessID json.RawMessage `json:"processId"`
	// Source is the command execution source, always "codex_cli".
	// Source 是命令执行来源，恒为 "codex_cli"。
	Source string `json:"source"`
	// Status is "inProgress", "completed", "failed" or "declined".
	// Status 是 "inProgress"、"completed"、"failed" 或 "declined"。
	Status string `json:"status"`
	// CommandActions lists post-run actions; empty here.
	// CommandActions 列出运行后动作；此处为空数组。
	CommandActions []json.RawMessage `json:"commandActions"`
	// AggregatedOutput is the full command output; null until completion.
	// AggregatedOutput 是完整命令输出；完成前为 null。
	AggregatedOutput *string `json:"aggregatedOutput"`
	// ExitCode is the command exit code; null until completion.
	// ExitCode 是命令退出码；完成前为 null。
	ExitCode *int `json:"exitCode"`
	// DurationMs is the command duration in milliseconds; null until completion.
	// DurationMs 是命令时长（毫秒）；完成前为 null。
	DurationMs *int64 `json:"durationMs"`
}

// FileChangeEntry describes a single file change inside a fileChange item.
// FileChangeEntry 描述 fileChange 项目中的单个文件变更。
type FileChangeEntry struct {
	// Path is the changed file path.
	// Path 是被变更文件的路径。
	Path string `json:"path"`
	// Kind is the change kind: "add" or "remove".
	// Kind 是变更类型："add" 或 "remove"。
	Kind string `json:"kind"`
	// Diff is the unified diff text of the change.
	// Diff 是变更的统一 diff 文本。
	Diff string `json:"diff"`
}

// FileChangeItem is a fileChange thread item.
// FileChangeItem 是 fileChange 线程项目。
type FileChangeItem struct {
	// Type is the item type discriminator, always "fileChange".
	// Type 是项目类型判别值，恒为 "fileChange"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Changes lists the individual file changes.
	// Changes 列出各个文件变更。
	Changes []FileChangeEntry `json:"changes"`
	// Status is "inProgress", "completed", "failed" or "declined".
	// Status 是 "inProgress"、"completed"、"failed" 或 "declined"。
	Status string `json:"status"`
}

// ToolCallItem is a generic (non-exec) tool invocation item, e.g. web_search.
// ToolCallItem 是通用（非 shell 执行类）工具调用项目，例如 web_search。
type ToolCallItem struct {
	// Type is the item type discriminator, always "toolCall".
	// Type 是项目类型判别值，恒为 "toolCall"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Tool is the tool name, e.g. "web_search".
	// Tool 是工具名，例如 "web_search"。
	Tool string `json:"tool"`
	// Arguments is the raw JSON argument string of the call.
	// Arguments 是调用的原始 JSON 参数字符串。
	Arguments string `json:"arguments"`
	// Output is the tool result text; null until completion.
	// Output 是工具结果文本；完成前为 null。
	Output *string `json:"output"`
	// Status is "inProgress", "completed" or "failed".
	// Status 是 "inProgress"、"completed" 或 "failed"。
	Status string `json:"status"`
}

// --- Method params / responses ---
// --- 方法参数 / 响应 ---

// ThreadListParams filters thread listing.
// ThreadListParams 过滤线程列表。
type ThreadListParams struct {
	// Limit is the maximum number of threads to return.
	// Limit 是返回线程的最大数量。
	Limit int `json:"limit,omitempty"`
	// SortKey is the key to sort threads by.
	// SortKey 是线程排序所依据的键。
	SortKey string `json:"sortKey,omitempty"`
	// SortDirection is the sort direction, "asc" or "desc".
	// SortDirection 是排序方向，"asc" 或 "desc"。
	SortDirection string `json:"sortDirection,omitempty"`
	// ModelProviders filters threads by model providers.
	// ModelProviders 按模型提供者过滤线程。
	ModelProviders []string `json:"modelProviders,omitempty"`
	// SourceKinds filters threads by source kinds.
	// SourceKinds 按来源类型过滤线程。
	SourceKinds []string `json:"sourceKinds,omitempty"`
	// Archived filters for archived threads.
	// Archived 过滤已归档的线程。
	Archived bool `json:"archived,omitempty"`
	// UseStateDbOnly restricts listing to the state database only.
	// UseStateDbOnly 限制仅从状态数据库列出。
	UseStateDbOnly bool `json:"useStateDbOnly,omitempty"`
	// Cursor is the pagination cursor.
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty"`
}

// ThreadListResponse is the response to thread/list.
// ThreadListResponse 是 thread/list 的响应。
type ThreadListResponse struct {
	// Data is the list of threads.
	// Data 是线程列表。
	Data []Thread `json:"data"`
	// NextCursor is the cursor for the next page, if any.
	// NextCursor 是下一页的游标（如果有）。
	NextCursor *string `json:"nextCursor,omitempty"`
}

// ThreadReadParams requests a thread by id.
// ThreadReadParams 通过 id 请求一个线程。
type ThreadReadParams struct {
	// ThreadID is the id of the thread to read.
	// ThreadID 是要读取的线程 id。
	ThreadID string `json:"threadId"`
	// IncludeTurns indicates whether to include turns in the response.
	// IncludeTurns 指示响应中是否包含轮次。
	IncludeTurns bool `json:"includeTurns,omitempty"`
}

// ThreadReadResponse is the response to thread/read.
// ThreadReadResponse 是 thread/read 的响应。
type ThreadReadResponse struct {
	// Thread is the requested thread.
	// Thread 是所请求的线程。
	Thread Thread `json:"thread"`
}

// ThreadStartParams creates a new thread.
// ThreadStartParams 创建一个新线程。
type ThreadStartParams struct {
	// Model is the model to use for the new thread.
	// Model 是新线程使用的模型。
	Model string `json:"model,omitempty"`
	// ModelProvider is the provider of the model.
	// ModelProvider 是模型的提供者。
	ModelProvider string `json:"modelProvider,omitempty"`
	// ServiceTier is the service tier for model requests.
	// ServiceTier 是模型请求的服务层级。
	ServiceTier string `json:"serviceTier,omitempty"`
	// Cwd is the working directory for the new thread.
	// Cwd 是新线程的工作目录。
	Cwd string `json:"cwd,omitempty"`
	// ApprovalPolicy is the approval policy for the new thread.
	// ApprovalPolicy 是新线程的审批策略。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// ApprovalsReviewer is the approvals reviewer configuration.
	// ApprovalsReviewer 是审批审阅者配置。
	ApprovalsReviewer json.RawMessage `json:"approvalsReviewer,omitempty"`
	// Sandbox is the sandbox policy for the new thread.
	// Sandbox 是新线程的沙箱策略。
	Sandbox string `json:"sandbox,omitempty"`
	// Config carries raw config overrides; ignored here.
	// Config 携带原始配置覆盖；此处忽略。
	Config json.RawMessage `json:"config,omitempty"`
	// ServiceName is the service name to bind the thread to.
	// ServiceName 是线程绑定的服务名称。
	ServiceName string `json:"serviceName,omitempty"`
	// BaseInstructions overrides the base system prompt when non-empty.
	// BaseInstructions 非空时覆盖基础系统提示词。
	BaseInstructions string `json:"baseInstructions,omitempty"`
	// DeveloperInstructions is appended to the base prompt when non-empty.
	// DeveloperInstructions 非空时拼接到基础系统提示词之后。
	DeveloperInstructions string `json:"developerInstructions,omitempty"`
	// Personality is the agent personality; ignored here.
	// Personality 是代理人格；此处忽略。
	Personality json.RawMessage `json:"personality,omitempty"`
	// Ephemeral marks the thread as ephemeral; ignored here.
	// Ephemeral 标记线程为临时线程；此处忽略。
	Ephemeral bool `json:"ephemeral,omitempty"`
	// SessionStartSource describes what started the session; ignored here.
	// SessionStartSource 描述会话的启动来源；此处忽略。
	SessionStartSource string `json:"sessionStartSource,omitempty"`
	// ThreadSource describes what created the thread; ignored here.
	// ThreadSource 描述线程的创建来源；此处忽略。
	ThreadSource string `json:"threadSource,omitempty"`
}

// ThreadStartResponse is the response to thread/start: only the thread.
// ThreadStartResponse 是 thread/start 的响应：仅包含线程。
type ThreadStartResponse struct {
	// Thread is the newly created thread.
	// Thread 是新创建的线程。
	Thread Thread `json:"thread"`
}

// ThreadResumeParams resumes an existing thread.
// ThreadResumeParams 恢复一个现有线程。
type ThreadResumeParams struct {
	// ThreadID is the id of the thread to resume.
	// ThreadID 是要恢复的线程 id。
	ThreadID string `json:"threadId"`
	// Model is an optional model override.
	// Model 是可选的模型覆盖。
	Model string `json:"model,omitempty"`
	// Cwd is an optional working directory override.
	// Cwd 是可选的工作目录覆盖。
	Cwd string `json:"cwd,omitempty"`
	// ApprovalPolicy is an optional approval policy override.
	// ApprovalPolicy 是可选的审批策略覆盖。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// Sandbox is an optional sandbox policy override.
	// Sandbox 是可选的沙箱策略覆盖。
	Sandbox string `json:"sandbox,omitempty"`
	// Legacy requests the v1 (Electron-era) notification set for the
	// resumed thread: legacy clients created the thread via newConversation
	// and expect conversationId-keyed v1 events after a restart+resume.
	// Legacy 为恢复的线程启用 v1（Electron 时代）通知集：旧代客户端经
	// newConversation 创建线程，重启+恢复后期望以 conversationId 为键的
	// v1 事件。
	Legacy bool `json:"legacy,omitempty"`
}

// ThreadResumeResponse is the response to thread/resume.
// ThreadResumeResponse 是 thread/resume 的响应。
type ThreadResumeResponse struct {
	// Thread is the resumed thread.
	// Thread 是恢复的线程。
	Thread Thread `json:"thread"`
}

// ThreadArchiveParams archives a thread.
// ThreadArchiveParams 归档一个线程。
type ThreadArchiveParams struct {
	// ThreadID is the id of the thread to archive.
	// ThreadID 是要归档的线程 id。
	ThreadID string `json:"threadId"`
}

// ThreadUnarchiveParams unarchives a thread.
// ThreadUnarchiveParams 取消归档一个线程。
type ThreadUnarchiveParams struct {
	// ThreadID is the id of the thread to unarchive.
	// ThreadID 是要取消归档的线程 id。
	ThreadID string `json:"threadId"`
}

// ThreadRollbackParams rolls a thread back by a number of turns.
// ThreadRollbackParams 将线程回退若干轮次。
type ThreadRollbackParams struct {
	// ThreadID is the id of the thread to roll back.
	// ThreadID 是要回退的线程 id。
	ThreadID string `json:"threadId"`
	// Count is the number of turns to roll back.
	// Count 是要回退的轮次数。
	Count int `json:"count"`
}

// --- Turn types ---
// --- 轮次类型 ---

// TurnStartParams starts a new turn in a thread.
// TurnStartParams 在线程中启动一个新轮次。
type TurnStartParams struct {
	// ThreadID is the id of the thread that owns the turn.
	// ThreadID 是轮次所属线程的 id。
	ThreadID string `json:"threadId"`
	// ClientUserMessageId is the client-side message id; informational only.
	// ClientUserMessageId 是客户端消息 id；仅作信息用途。
	ClientUserMessageID string `json:"clientUserMessageId,omitempty"`
	// Input is the list of user input items for the turn.
	// Input 是轮次的用户输入项列表。
	Input []UserInput `json:"input"`
	// Cwd is an optional working directory override.
	// Cwd 是可选的工作目录覆盖。
	Cwd string `json:"cwd,omitempty"`
	// ApprovalPolicy is an optional approval policy override.
	// ApprovalPolicy 是可选的审批策略覆盖。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// SandboxPolicy is an optional raw sandbox policy override.
	// SandboxPolicy 是可选的原始沙箱策略覆盖。
	SandboxPolicy json.RawMessage `json:"sandboxPolicy,omitempty"`
	// Model is an optional model override.
	// Model 是可选的模型覆盖。
	Model string `json:"model,omitempty"`
	// ServiceTier is an optional service tier override.
	// ServiceTier 是可选的服务层级覆盖。
	ServiceTier string `json:"serviceTier,omitempty"`
	// Effort is an optional reasoning effort override.
	// Effort 是可选的推理努力覆盖。
	Effort string `json:"effort,omitempty"`
	// Summary is an optional summary hint.
	// Summary 是可选的摘要提示。
	Summary json.RawMessage `json:"summary,omitempty"`
	// Personality is an optional personality override.
	// Personality 是可选的人格覆盖。
	Personality json.RawMessage `json:"personality,omitempty"`
	// OutputSchema is an optional structured output schema.
	// OutputSchema 是可选的结构化输出 schema。
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
}

// UserInput is a single input item for a turn.
// UserInput 是轮次的单个输入项。
type UserInput struct {
	// Type is the input item type, e.g. "text".
	// Type 是输入项类型，例如 "text"。
	Type string `json:"type"`
	// Text is the text content of the input item.
	// Text 是输入项的文本内容。
	Text string `json:"text,omitempty"`
}

// TurnStartResponse is the response to turn/start.
// TurnStartResponse 是 turn/start 的响应。
type TurnStartResponse struct {
	// Turn is the started turn.
	// Turn 是已启动的轮次。
	Turn Turn `json:"turn"`
}

// TurnSteerParams sends steering input to an active turn.
// TurnSteerParams 向活动轮次发送引导输入。
type TurnSteerParams struct {
	// ThreadID is the id of the thread that owns the turn.
	// ThreadID 是轮次所属线程的 id。
	ThreadID string `json:"threadId"`
	// ClientUserMessageId is the client-side message id; informational only.
	// ClientUserMessageId 是客户端消息 id；仅作信息用途。
	ClientUserMessageID string `json:"clientUserMessageId,omitempty"`
	// Input is the steering input items to send.
	// Input 是要发送的引导输入项。
	Input []UserInput `json:"input"`
	// ExpectedTurnID is the turn expected to be active.
	// ExpectedTurnID 是预期处于活动状态的轮次。
	ExpectedTurnID string `json:"expectedTurnId"`
}

// TurnSteerResponse is the response to turn/steer.
// TurnSteerResponse 是 turn/steer 的响应。
type TurnSteerResponse struct {
	// TurnID is the id of the steered turn.
	// TurnID 是被引导轮次的 id。
	TurnID string `json:"turnId"`
}

// TurnInterruptParams interrupts an active turn.
// TurnInterruptParams 中断一个活动轮次。
type TurnInterruptParams struct {
	// ThreadID is the id of the thread that owns the turn.
	// ThreadID 是轮次所属线程的 id。
	ThreadID string `json:"threadId"`
	// TurnID is the id of the turn to interrupt.
	// TurnID 是要中断的轮次 id。
	TurnID string `json:"turnId"`
}

// --- Model types ---
// --- 模型类型 ---

// ModelListParams filters model listing.
// ModelListParams 过滤模型列表。
type ModelListParams struct {
	// Cursor is the pagination cursor.
	// Cursor 是分页游标。
	Cursor *string `json:"cursor,omitempty"`
	// Limit is the maximum number of models to return.
	// Limit 是返回模型的最大数量。
	Limit *uint32 `json:"limit,omitempty"`
	// IncludeHidden indicates whether hidden models are included.
	// IncludeHidden 指示是否包含隐藏模型。
	IncludeHidden *bool `json:"includeHidden,omitempty"`
}

// ModelInfo describes a single model.
// ModelInfo 描述单个模型。
type ModelInfo struct {
	// ID is the unique model identifier.
	// ID 是唯一的模型标识符。
	ID string `json:"id"`
	// Model is the model name used in requests.
	// Model 是请求中使用的模型名称。
	Model string `json:"model"`
	// DisplayName is the human-readable model name.
	// DisplayName 是人类可读的模型名称。
	DisplayName string `json:"displayName"`
	// Description is an optional model description.
	// Description 是可选的模型描述。
	Description string `json:"description,omitempty"`
	// Hidden indicates whether the model is hidden from listings.
	// Hidden 指示模型是否在列表中隐藏。
	Hidden bool `json:"hidden"`
	// SupportedReasoningEfforts lists the supported reasoning effort levels.
	// SupportedReasoningEfforts 列出支持的推理努力级别。
	SupportedReasoningEfforts []ReasoningEffortOption `json:"supportedReasoningEfforts"`
	// DefaultReasoningEffort is the default reasoning effort level.
	// DefaultReasoningEffort 是默认的推理努力级别。
	DefaultReasoningEffort string `json:"defaultReasoningEffort"`
	// IsDefault indicates whether this is the default model.
	// IsDefault 指示这是否为默认模型。
	IsDefault bool `json:"isDefault"`
}

// ReasoningEffortOption describes a reasoning effort level.
// ReasoningEffortOption 描述推理努力级别。
type ReasoningEffortOption struct {
	// ReasoningEffort is the reasoning effort level name.
	// ReasoningEffort 是推理努力级别名称。
	ReasoningEffort string `json:"reasoningEffort"`
	// Description is an optional description of the level.
	// Description 是该级别的可选描述。
	Description string `json:"description,omitempty"`
}

// ModelListResponse is the response to model/list.
// ModelListResponse 是 model/list 的响应。
type ModelListResponse struct {
	// Data is the list of models.
	// Data 是模型列表。
	Data []ModelInfo `json:"data"`
	// NextCursor is the cursor for the next page, if any.
	// NextCursor 是下一页的游标（如果有）。
	NextCursor *string `json:"nextCursor,omitempty"`
}

// --- Account types ---
// --- 账户类型 ---

// AccountReadParams reads account information.
// AccountReadParams 读取账户信息。
type AccountReadParams struct {
	// RefreshToken indicates whether to refresh the auth token.
	// RefreshToken 指示是否刷新认证令牌。
	RefreshToken bool `json:"refreshToken,omitempty"`
}

// AccountReadResponse is the response to account/read.
// AccountReadResponse 是 account/read 的响应。
type AccountReadResponse struct {
	// Account is the authenticated account, if any.
	// Account 是已认证的账户（如果有）。
	Account *AccountInfo `json:"account"`
	// RequiresOpenaiAuth indicates whether OpenAI authentication is required.
	// RequiresOpenaiAuth 指示是否需要 OpenAI 认证。
	RequiresOpenaiAuth bool `json:"requiresOpenaiAuth"`
}

// AccountInfo describes the authenticated account.
// AccountInfo 描述已认证的账户。
type AccountInfo struct {
	// Type is the account type, e.g. "api_key" or "chatgpt".
	// Type 是账户类型，例如 "api_key" 或 "chatgpt"。
	Type string `json:"type,omitempty"`
	// Email is the account email address.
	// Email 是账户的电子邮件地址。
	Email string `json:"email,omitempty"`
	// PlanType is the account plan type.
	// PlanType 是账户的计划类型。
	PlanType string `json:"planType,omitempty"`
	// CredentialSource is the source of the credential.
	// CredentialSource 是凭据来源。
	CredentialSource string `json:"credentialSource,omitempty"`
}

// AccountLoginStartParams starts a device-code login flow.
// AccountLoginStartParams 启动设备码登录流程。
type AccountLoginStartParams struct {
	// Type is the login flow type.
	// Type 是登录流程类型。
	Type string `json:"type"`
}

// AccountLoginStartResponse is the response to account/login/start.
// AccountLoginStartResponse 是 account/login/start 的响应。
type AccountLoginStartResponse struct {
	// VerificationURL is the URL the user visits to verify.
	// VerificationURL 是用户访问以进行验证的 URL。
	VerificationURL string `json:"verificationUrl"`
	// UserCode is the device-code login user code.
	// UserCode 是设备码登录的用户代码。
	UserCode string `json:"userCode"`
}

// AccountRateLimitsResponse is the response to account/rateLimits/read.
// AccountRateLimitsResponse 是 account/rateLimits/read 的响应。
type AccountRateLimitsResponse struct {
	// Used is the amount of the limit already used.
	// Used 是已使用的配额量。
	Used int `json:"used,omitempty"`
	// Limit is the total rate limit.
	// Limit 是总速率限制。
	Limit int `json:"limit,omitempty"`
	// ResetAt is the Unix timestamp when the limit resets.
	// ResetAt 是限制重置的 Unix 时间戳。
	ResetAt int64 `json:"resetAt,omitempty"`
}

// --- Notification param types (server -> client) ---
// --- 通知参数类型（服务器到客户端） ---

// ItemNotificationParams is used for item/started and item/completed.
// ItemNotificationParams 用于 item/started 和 item/completed 通知。
type ItemNotificationParams struct {
	// Item is the typed thread item the notification is about.
	// Item 是通知所涉及的强类型线程项目。
	Item any `json:"item"`
	// ThreadID is the id of the thread that owns the item.
	// ThreadID 是项目所属线程的 id。
	ThreadID string `json:"threadId"`
	// TurnID is the id of the turn that owns the item.
	// TurnID 是项目所属轮次的 id。
	TurnID string `json:"turnId"`
	// StartedAtMs is the item start time in Unix milliseconds (item/started).
	// StartedAtMs 是项目开始时间的 Unix 毫秒数（item/started）。
	StartedAtMs int64 `json:"startedAtMs,omitempty"`
	// CompletedAtMs is the item completion time in Unix milliseconds (item/completed).
	// CompletedAtMs 是项目完成时间的 Unix 毫秒数（item/completed）。
	CompletedAtMs int64 `json:"completedAtMs,omitempty"`
}

// ItemDeltaParams is used for streaming delta notifications.
// ItemDeltaParams 用于流式增量通知。
type ItemDeltaParams struct {
	// ThreadID is the id of the thread that owns the item.
	// ThreadID 是项目所属线程的 id。
	ThreadID string `json:"threadId"`
	// TurnID is the id of the turn that owns the item.
	// TurnID 是项目所属轮次的 id。
	TurnID string `json:"turnId"`
	// ItemID is the id of the item being streamed.
	// ItemID 是正在流式传输的项目 id。
	ItemID string `json:"itemId"`
	// Delta is the streamed text chunk.
	// Delta 是流式传输的文本块。
	Delta string `json:"delta"`
}

// ReasoningTextDeltaParams is used for item/reasoning/textDelta notifications.
// ReasoningTextDeltaParams 用于 item/reasoning/textDelta 通知。
type ReasoningTextDeltaParams struct {
	// ThreadID is the id of the thread that owns the item.
	// ThreadID 是项目所属线程的 id。
	ThreadID string `json:"threadId"`
	// TurnID is the id of the turn that owns the item.
	// TurnID 是项目所属轮次的 id。
	TurnID string `json:"turnId"`
	// ItemID is the id of the reasoning item being streamed.
	// ItemID 是正在流式传输的推理项目 id。
	ItemID string `json:"itemId"`
	// Delta is the streamed reasoning text chunk.
	// Delta 是流式传输的推理文本块。
	Delta string `json:"delta"`
	// ContentIndex is the index of the content segment; always 0 here.
	// ContentIndex 是内容分段的索引；此处恒为 0。
	ContentIndex int `json:"contentIndex"`
}

// TurnStartedParams is used for turn/started notifications.
// TurnStartedParams 用于 turn/started 通知。
type TurnStartedParams struct {
	// ThreadID is the id of the thread that owns the turn.
	// ThreadID 是轮次所属线程的 id。
	ThreadID string `json:"threadId"`
	// Turn is the turn that started.
	// Turn 是已启动的轮次。
	Turn Turn `json:"turn"`
}

// TurnCompletedParams is used for turn/completed notifications.
// TurnCompletedParams 用于 turn/completed 通知。
type TurnCompletedParams struct {
	// ThreadID is the id of the thread that owns the turn.
	// ThreadID 是轮次所属线程的 id。
	ThreadID string `json:"threadId"`
	// Turn is the completed turn with items and timing filled in.
	// Turn 是已完成的轮次，包含项目与时间信息。
	Turn Turn `json:"turn"`
}

// ThreadStartedParams is used for thread/started notifications.
// ThreadStartedParams 用于 thread/started 通知。
type ThreadStartedParams struct {
	// Thread is the started thread.
	// Thread 是已启动的线程。
	Thread Thread `json:"thread"`
}

// ThreadArchivedParams is used for thread/archived notifications.
// ThreadArchivedParams 用于 thread/archived 通知。
type ThreadArchivedParams struct {
	// ThreadID is the id of the archived thread.
	// ThreadID 是已归档线程的 id。
	ThreadID string `json:"threadId"`
}

// ThreadUnarchivedParams is used for thread/unarchived notifications.
// ThreadUnarchivedParams 用于 thread/unarchived 通知。
type ThreadUnarchivedParams struct {
	// ThreadID is the id of the unarchived thread.
	// ThreadID 是已取消归档线程的 id。
	ThreadID string `json:"threadId"`
}

// ContextCompactedParams is used for context/compacted notifications. On
// success NewConversationID carries the fresh thread id the frontend should
// switch to; on failure Error describes why compaction did not happen.
// ContextCompactedParams 用于 context/compacted 通知。成功时
// NewConversationID 携带前端应切换到的新线程 id；失败时 Error 说明原因。
type ContextCompactedParams struct {
	// ConversationID is the conversation that was compacted.
	// ConversationID 是被压缩的会话 id。
	ConversationID string `json:"conversationId"`
	// NewConversationID is the id of the new compacted conversation.
	// NewConversationID 是新压缩会话的 id。
	NewConversationID string `json:"newConversationId,omitempty"`
	// Error is non-empty when compaction failed.
	// Error 在压缩失败时非空。
	Error string `json:"error,omitempty"`
}

// ThreadStatusChangedParams is used for thread/status/changed notifications.
// ThreadStatusChangedParams 用于 thread/status/changed 通知。
type ThreadStatusChangedParams struct {
	// ThreadID is the id of the thread whose status changed.
	// ThreadID 是状态已更改线程的 id。
	ThreadID string `json:"threadId"`
	// Status is the new thread status.
	// Status 是新的线程状态。
	Status ThreadStatus `json:"status"`
}

// ErrorNotificationParams is used for error notifications.
// ErrorNotificationParams 用于错误通知。
type ErrorNotificationParams struct {
	// Error holds the error details.
	// Error 保存错误详情。
	Error ErrorNotificationError `json:"error"`
	// WillRetry indicates whether the server will retry; always false here.
	// WillRetry 指示服务器是否将重试；此处恒为 false。
	WillRetry bool `json:"willRetry"`
	// ThreadID is the id of the related thread.
	// ThreadID 是相关线程的 id。
	ThreadID string `json:"threadId"`
	// TurnID is the id of the related turn.
	// TurnID 是相关轮次的 id。
	TurnID string `json:"turnId"`
}

// ErrorNotificationError is the error payload inside error notifications.
// ErrorNotificationError 是错误通知内的错误负载。
type ErrorNotificationError struct {
	// Message is the error message.
	// Message 是错误消息。
	Message string `json:"message"`
	// CodexErrorInfo is structured error info; always null here.
	// CodexErrorInfo 是结构化错误信息；此处恒为 null。
	CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
	// AdditionalDetails is extra error context; always null here.
	// AdditionalDetails 是附加错误上下文；此处恒为 null。
	AdditionalDetails json.RawMessage `json:"additionalDetails"`
}

// --- Server request types (approval flows, v1-compatible names) ---
// --- 服务器请求类型（审批流程，v1 兼容名） ---

// ExecApprovalParams is sent by the server to request command approval
// ExecApprovalParams 由服务器发送（方法名 execCommandApproval）以请求
// (method name "execCommandApproval").
// 命令执行审批。
type ExecApprovalParams struct {
	// ConversationID is the thread id requesting approval.
	// ConversationID 是请求审批的线程 id。
	ConversationID string `json:"conversationId"`
	// CallID is the id of the tool call awaiting approval.
	// CallID 是等待审批的工具调用 id。
	CallID string `json:"callId"`
	// ApprovalID is the approval request id; always null here.
	// ApprovalID 是审批请求 id；此处恒为 null。
	ApprovalID json.RawMessage `json:"approvalId"`
	// Command is the command argv to be approved (an array in v1 approvals).
	// Command 是待审批的命令参数列表（v1 审批中为数组）。
	Command []string `json:"command"`
	// Cwd is the working directory of the command.
	// Cwd 是命令的工作目录。
	Cwd string `json:"cwd"`
	// Reason is the approval reason; always null here.
	// Reason 是审批原因；此处恒为 null。
	Reason json.RawMessage `json:"reason"`
	// ParsedCmd is the parsed command structure; always empty here.
	// ParsedCmd 是解析后的命令结构；此处为空数组。
	ParsedCmd []json.RawMessage `json:"parsedCmd"`
}

// ExecApprovalResult is the client's response to an exec approval.
// ExecApprovalResult 是客户端对执行审批的响应。
type ExecApprovalResult struct {
	// Decision is the approval decision, e.g. "accept", "acceptForSession",
	// Decision 是审批决定，例如 "accept"、"acceptForSession"、
	// "decline" or "cancel".
	// "decline" 或 "cancel"。
	Decision string `json:"decision"`
}

// PatchFileChange describes a single file change inside a patch approval.
// PatchFileChange 描述补丁审批中的单个文件变更。
type PatchFileChange struct {
	// ChangeKind is the change kind: "add" or "remove".
	// ChangeKind 是变更类型："add" 或 "remove"。
	ChangeKind string `json:"changeKind"`
	// Diff is the unified diff text of the change.
	// Diff 是变更的统一 diff 文本。
	Diff string `json:"diff"`
}

// PatchApprovalParams is sent by the server to request patch approval
// PatchApprovalParams 由服务器发送（方法名 applyPatchApproval）
// (method name "applyPatchApproval").
// 以请求补丁应用审批。
type PatchApprovalParams struct {
	// ConversationID is the thread id requesting approval.
	// ConversationID 是请求审批的线程 id。
	ConversationID string `json:"conversationId"`
	// CallID is the id of the tool call awaiting approval.
	// CallID 是等待审批的工具调用 id。
	CallID string `json:"callId"`
	// FileChanges maps file paths to their change descriptions.
	// FileChanges 将文件路径映射到其变更描述。
	FileChanges map[string]PatchFileChange `json:"fileChanges"`
	// GrantRoot is the sandbox grant root; always null here.
	// GrantRoot 是沙箱授权根目录；此处恒为 null。
	GrantRoot json.RawMessage `json:"grantRoot"`
	// Reason is the approval reason; always null here.
	// Reason 是审批原因；此处恒为 null。
	Reason json.RawMessage `json:"reason"`
}

// PatchApprovalResult is the client's response to a patch approval.
// PatchApprovalResult 是客户端对补丁审批的响应。
type PatchApprovalResult struct {
	// Decision is the approval decision, e.g. "accept" or "decline".
	// Decision 是审批决定，例如 "accept" 或 "decline"。
	Decision string `json:"decision"`
}
