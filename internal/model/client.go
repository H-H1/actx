// Package model implements an OpenAI Responses API client with Server-Sent
// Events (SSE) streaming support. It is used by the ACTX CLI agent to send
// prompts to the model and consume streamed responses, tool calls, and token
// usage as a stream of ResponseEvent values.
// Package model 实现了具有 Server-Sent Events (SSE) 流支持功能的 OpenAI Responses API
// 客户端。ACTX CLI 代理使用它向模型发送提示，并以 ResponseEvent 值流的形式消费流式
// 响应、工具调用和令牌用量。
package model

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/H-H1/actx/internal/protocol"
)

// DefaultBaseURL is the default OpenAI API base URL used when no baseURL is
// provided to NewModelClient.
// DefaultBaseURL 是未向 NewModelClient 提供 baseURL 时使用的默认 OpenAI API 基础 URL。
const DefaultBaseURL = "https://api.deepseek.com"

// SSE event types emitted by the Responses API. These are exposed as the Type
// field of ResponseEvent so callers can switch on them without hardcoding
// strings.
// Responses API 发出的 SSE 事件类型。这些作为 ResponseEvent 的 Type 字段暴露，
// 以便调用者可以在不硬编码字符串的情况下对它们进行 switch 判断。
const (
	// EventResponseCreated 响应已创建：流式响应的首个事件，状态为 in_progress。
	// EventResponseCreated Response created: the first event of a streaming response, with status "in_progress".
	EventResponseCreated = "response.created"

	// EventResponseInProgress 响应进行中：响应正在生成。
	// EventResponseInProgress Response in progress: the response is currently being generated.
	EventResponseInProgress = "response.in_progress"

	// EventOutputItemAdded 输出项已添加：一个输出 item（如 message、reasoning、function_call）开始。
	// EventOutputItemAdded Output item added: an output item (e.g. message, reasoning, function_call) has started.
	EventOutputItemAdded = "response.output_item.added"

	// EventOutputItemDone 输出项已完成：一个输出 item 完成。
	// EventOutputItemDone Output item done: an output item has completed.
	EventOutputItemDone = "response.output_item.done"

	// EventContentPartAdded 内容块已添加：输出 item 中的一个内容块开始。
	// EventContentPartAdded Content part added: a content part within an output item has started.
	EventContentPartAdded = "response.content_part.added"

	// EventContentPartDone 内容块已完成：输出 item 中的一个内容块完成。
	// EventContentPartDone Content part done: a content part within an output item has completed.
	EventContentPartDone = "response.content_part.done"

	// EventOutputTextDelta 输出文本增量：每生成一小段输出文本就推送一次，用于实现打字机效果。
	// EventOutputTextDelta Output text delta: emitted each time a small chunk of output text is generated, used for typewriter-style streaming.
	EventOutputTextDelta = "response.output_text.delta"

	// EventOutputTextDone 输出文本已完成：输出文本完成，携带完整文本内容。
	// EventOutputTextDone Output text done: the output text is complete, carrying the full text content.
	EventOutputTextDone = "response.output_text.done"

	// EventReasoningDelta 推理摘要增量：推理摘要的文本增量，用于流式展示模型的思考过程摘要。
	// EventReasoningDelta Reasoning summary delta: a text delta of the reasoning summary, used to stream the model's summarized thought process.
	EventReasoningDelta = "response.reasoning_summary_text.delta"

	// EventFunctionCallArgsDelta 函数调用参数增量：函数调用参数的增量，逐步推送参数内容。
	// EventFunctionCallArgsDelta Function call arguments delta: an increment of function call arguments, streaming the arguments piece by piece.
	EventFunctionCallArgsDelta = "response.function_call_arguments.delta"

	// EventFunctionCallArgsDone 函数调用参数已完成：函数调用参数完成，携带完整参数。
	// EventFunctionCallArgsDone Function call arguments done: the function call arguments are complete, carrying the full arguments.
	EventFunctionCallArgsDone = "response.function_call_arguments.done"

	// EventRefusalDelta 拒绝文本增量：模型拒绝回答时，逐步推送拒绝内容。
	// EventRefusalDelta Refusal delta: emitted incrementally when the model refuses to answer, streaming the refusal content.
	EventRefusalDelta = "response.refusal.delta"

	// EventCompleted 响应已完成：响应正常完成，是最后一个事件，携带完整 response 对象和 usage 信息。
	// EventCompleted Response completed: the response finished successfully; the final event, carrying the full response object and usage info.
	EventCompleted = "response.completed"

	// EventIncomplete 标记被截断的响应（如达到 max_output_tokens）；Err 携带截断原因。
	// EventIncomplete marks a truncated response (e.g. reached max_output_tokens); Err carries the incomplete reason.
	EventIncomplete = "response.incomplete"

	// EventFailed 响应失败：响应失败，携带含 error 详情的 response 对象。
	// EventFailed Response failed: the response failed, carrying a response object with error details.
	EventFailed = "response.failed"

	// EventError 通用错误事件。
	// EventError Generic error event.
	EventError = "error"
)

// ModelClient is an HTTP client for the OpenAI Responses API. It is safe for
// concurrent use once constructed; the zero value is not usable, so callers
// should use NewModelClient.
// ModelClient 是 OpenAI Responses API 的 HTTP 客户端。构造后可以安全地并发使用；
// 零值不可用，因此调用者应使用 NewModelClient。
type ModelClient struct {
	// apiKey is the bearer token used to authenticate API requests.
	// apiKey 是用于认证 API 请求的 bearer 令牌。
	apiKey string
	// baseURL is the API root URL (scheme + host, no trailing slash required).
	// baseURL 是 API 根 URL（协议 + 主机，无需尾部斜杠）。
	baseURL string
	// model is the default model identifier used when a prompt does not override it.
	// model 是提示未指定模型时使用的默认模型标识符。
	model string
	// httpClient performs the underlying HTTP requests with an overall timeout.
	// httpClient 执行带总体超时的底层 HTTP 请求。
	httpClient *http.Client
	// requestTrace, when set, receives every serialized request body right
	// before it is sent; the agent wires it to the thread log. It is
	// invoked on the caller's goroutine before any events flow, so its
	// ordering with the other turnLog writes is guaranteed.
	// requestTrace 非空时在每个序列化的请求体发送前接收它；由 agent 侧
	// 接入线程日志。它在调用方 goroutine 上、任何事件流出之前被调用，
	// 因此与其余 turnLog 写入之间的顺序有保证。
	requestTrace func(raw []byte)
	// extraParams holds provider-specific top-level fields (e.g. reasoning
	// knobs: {"reasoning":{"enabled":true}}, {"reasoning_effort":"high"},
	// {"enable_thinking":true}) merged into every request body. Set via
	// SetExtraParams.
	// extraParams 保存供应商特有的顶层字段（如推理开关：
	// {"reasoning":{"enabled":true}}、{"reasoning_effort":"high"}、
	// {"enable_thinking":true}），合并进每个请求体。通过 SetExtraParams 设置。
	extraParams json.RawMessage
	// reasoningEffort is the reasoning effort (none/low/medium/high)
	// applied to requests; it overrides reasoning.effort. Empty means
	// "not configured".
	// reasoningEffort 是应用到请求的推理强度（none/low/medium/high），
	// 覆盖 reasoning.effort。留空表示未配置。
	reasoningEffort string
	// reasoningSummary controls the returned reasoning summary
	// (auto/concise/detailed); empty means "not configured".
	// reasoningSummary 控制返回的推理摘要（auto/concise/detailed）；
	// 留空表示未配置。
	reasoningSummary string
}

// SetReasoningEffort stores the model-level reasoning effort override.
// SetReasoningEffort 保存模型级推理强度覆盖值。
func (c *ModelClient) SetReasoningEffort(effort string) {
	c.reasoningEffort = effort
}

// SetReasoningSummary stores the model-level reasoning summary preference.
// SetReasoningSummary 保存模型级推理摘要偏好。
func (c *ModelClient) SetReasoningSummary(summary string) {
	c.reasoningSummary = summary
}

// SetExtraParams stores provider-specific top-level request fields that are
// deep-merged into every request body (existing body keys win nothing:
// extras override). Invalid JSON is ignored.
// SetExtraParams 保存供应商特有的顶层请求字段，深合并进每个请求体
// （extra 覆盖同名键）。非法 JSON 会被忽略。
func (c *ModelClient) SetExtraParams(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return
	}
	c.extraParams = raw
}

// mergeExtra merges the configured extraParams into a marshaled JSON body
// and returns the combined body.
// mergeExtra 将配置的 extraParams 合并进已序列化的 JSON 请求体并返回。
func (c *ModelClient) mergeExtra(body []byte) []byte {
	if len(c.extraParams) == 0 {
		return body
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	var extra map[string]json.RawMessage
	if err := json.Unmarshal(c.extraParams, &extra); err != nil {
		return body
	}
	for k, v := range extra {
		m[k] = v
	}
	merged, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return merged
}

// NewModelClient creates a ModelClient configured to talk to the given model.
// If baseURL is empty, DefaultBaseURL is used. The returned client uses an
// *http.Client with an overall timeout so requests to invalid URLs or models
// do not hang indefinitely; rely on the context passed to Stream for
// cancellation of long-lived streams.
// NewModelClient 创建一个配置为与指定模型通信的 ModelClient。如果 baseURL 为空，
// 则使用 DefaultBaseURL。返回的客户端使用带总体超时的 *http.Client，
// 以便对无效 URL 或模型的请求不会无限挂起；请依赖传递给 Stream 的 context 来取消长时间运行的流。
func NewModelClient(apiKey, model, baseURL string) *ModelClient {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	// No Client.Timeout: it covers the whole response-body lifecycle and
	// would kill long streaming turns mid-flight. Instead the transport
	// bounds time-to-first-header, and responses.go bounds per-stream
	// silence via the idle watchdog.
	// 不设置 Client.Timeout：它覆盖整个响应体生命周期，会在流式中途腰斩
	// 长推理轮次。改为由 transport 限定响应头到达时限，responses.go 用
	// 空闲看门狗限定流的静默时长。
	return &ModelClient{
		apiKey:  apiKey,
		baseURL: baseURL,
		model:   model,
		httpClient: &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 60 * time.Second,
			},
		},
	}
}

// SetRequestTrace installs a callback that receives the exact JSON body of
// every outgoing request right before it is sent. Pass nil to disable.
// SetRequestTrace 安装一个回调，在每个发出请求的 JSON 请求体发送前接收
// 其确切内容。传 nil 表示禁用。
func (c *ModelClient) SetRequestTrace(cb func(raw []byte)) {
	c.requestTrace = cb
}

// Prompt describes a single request to the Responses API. Input carries the
// conversation history, Tools advertises callable tools, and Instructions is
// the optional system/developer instructions. When Model is non-empty it
// overrides the client's default model for this request.
// Prompt 描述对 Responses API 的单次请求。Input 携带对话历史，Tools 声明可调用的工具，
// Instructions 是可选的系统/开发者指令。当 Model 为非空时，它会为此请求覆盖客户端的默认模型。
type Prompt struct {
	Input             []protocol.ResponseItem
	Tools             []ToolSpec
	Instructions      string
	ParallelToolCalls bool
	Model             string
	ReasoningEffort   string
}

// Usage reports token usage for a response. Field names match the Responses
// API JSON keys.
// Usage 报告响应的令牌用量。字段名与 Responses API 的 JSON 键匹配。
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// ResponseEvent is a single event parsed from the SSE stream. Only the fields
// relevant to the event's Type are populated; for example, DeltaText is set
// for "*delta" events, Item is set for "response.output_item.*" events, and
// Usage is set for the terminal "response.completed" event.
// ResponseEvent 是从 SSE 流中解析出的单个事件。仅填充与事件 Type 相关的字段；
// 例如，DeltaText 为 "*delta" 事件设置，Item 为 "response.output_item.*" 事件设置，
// Usage 为终止事件 "response.completed" 事件设置。
type ResponseEvent struct {
	// Type is the SSE event type (one of the Event* constants).
	// Type 是 SSE 事件类型（Event* 常量之一）。
	Type string
	// Item is the response item associated with item-level events.
	// Item 是与条目级事件关联的响应条目。
	Item *protocol.ResponseItem
	// DeltaText is the incremental text for "*delta" events.
	// DeltaText 是 "*delta" 事件的增量文本。
	DeltaText string
	// Usage is the token usage reported by the terminal event.
	// Usage 是终止事件报告的令牌用量。
	Usage *Usage
	// DeltaReasoning carries incremental reasoning content from models
	// that expose a reasoning_content stream (e.g. DeepSeek-R1, o1-style).
	// DeltaReasoning 携带来自暴露 reasoning_content 流的模型（如 DeepSeek-R1、o1 系列）的增量思考内容。
	DeltaReasoning string
	// Err carries the typed error for EventFailed / EventIncomplete /
	// EventError events (classifyResponsesError output or a plain error).
	// Err 为 EventFailed / EventIncomplete / EventError 事件携带类型化
	// 错误（classifyResponsesError 的输出或普通错误）。
	Err error
	// ItemID / CallID attribute delta events to their output item, so
	// concurrent streams (e.g. multiple tool calls) can be told apart.
	// ItemID / CallID 把增量事件归属到其输出项，使并发流（如多个工具
	// 调用）的增量可以相互区分。
	ItemID string
	CallID string
	// Trail carries a self-contained SSE event-trail fragment (complete
	// lines prefixed with [type]) for debugging. It rides on the event
	// itself so the consumer writes it single-threaded, in exact event
	// order, instead of racing with item logging from another goroutine.
	// Trail 携带自包含的 SSE 事件轨迹片段（带 [type] 前缀的完整行），
	// 用于调试。它随事件本身传递，由消费方单线程按真实事件顺序写入，
	// 避免与另一个 goroutine 的条目日志写入相互竞争乱序。
	Trail string
}

// Stream sends a prompt to the /responses endpoint and returns a channel of
// ResponseEvent values parsed from the SSE stream. The channel is closed when
// the stream completes or the context is cancelled.
//
// A non-nil error is returned only for request setup failures and non-2xx HTTP
// responses (including rate-limit and authentication errors). Errors that occur
// mid-stream are surfaced as a ResponseEvent with Type EventError before the
// channel is closed, unless the context was cancelled.
// Stream 向 /responses 端点发送提示，并返回一个从 SSE 流中解析出的 ResponseEvent
// 值通道。流完成或 context 被取消时通道关闭。
//
// 仅在请求设置失败和非 2xx HTTP 响应（包括速率限制和认证错误）时返回非 nil 错误。
// 流中间发生的错误会在通道关闭前以 Type 为 EventError 的 ResponseEvent 形式呈现，
// 除非 context 已被取消。
func (c *ModelClient) Stream(ctx context.Context, prompt Prompt) (<-chan ResponseEvent, error) {
	// Resolve the model: the prompt's Model field takes precedence, falling
	// back to the client's default model when empty.
	// 解析模型：提示的 Model 字段优先，为空时回退到客户端的默认模型。
	model := prompt.Model
	if model == "" {
		model = c.model
	}
	return c.streamResponses(ctx, prompt, model)
}
