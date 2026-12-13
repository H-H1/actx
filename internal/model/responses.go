package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/H-H1/actx/internal/protocol"
)

// streamIdleTimeout bounds how long a /responses SSE stream may stay
// completely silent. Reasoning models legitimately pause between deltas, but
// a healthy stream never goes byte-silent for minutes; past this threshold
// the connection is dead and must be torn down so the turn can abort.
// Overridable via ACTX_STREAM_IDLE_TIMEOUT (Go duration, e.g. "30s") for
// tests and constrained environments.
// streamIdleTimeout 限定 /responses SSE 流允许的完全静默时长。推理模型在
// 增量之间合理停顿是正常的，但健康的流绝不会连续数分钟一个字节都不来；
// 超过该阈值即视为连接已死，必须拆除，让该轮能够中止。可通过
// ACTX_STREAM_IDLE_TIMEOUT（Go 时长，如 "30s"）为测试或受限环境覆盖。
func streamIdleTimeout() time.Duration {
	if v := os.Getenv("ACTX_STREAM_IDLE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return 3 * time.Minute
}

// idleTimeoutBody closes the underlying body when no bytes arrive within the
// timeout, turning a stalled stream into a scanner read error. Reads run on
// the scanner goroutine; the watchdog runs on its own goroutine and only
// closes the body, which unblocks the pending read.
// idleTimeoutBody 在超时内无字节到达时关闭底层 body，把停滞的流转成
// scanner 读取错误。Read 运行在 scanner goroutine 上；看门狗运行在独立
// goroutine 上，只负责关闭 body 以解除阻塞的读取。
type idleTimeoutBody struct {
	rc       io.ReadCloser
	timeout  time.Duration
	lastRead atomic.Int64
	done     chan struct{}
	once     sync.Once
}

func newIdleTimeoutBody(rc io.ReadCloser, timeout time.Duration) *idleTimeoutBody {
	b := &idleTimeoutBody{rc: rc, timeout: timeout, done: make(chan struct{})}
	b.lastRead.Store(time.Now().UnixNano())
	go b.watch()
	return b
}

func (b *idleTimeoutBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.lastRead.Store(time.Now().UnixNano())
	}
	return n, err
}

func (b *idleTimeoutBody) watch() {
	ticker := time.NewTicker(b.timeout / 4)
	defer ticker.Stop()
	for {
		select {
		case <-b.done:
			return
		case <-ticker.C:
			last := time.Unix(0, b.lastRead.Load())
			if time.Since(last) > b.timeout {
				// Closing the body aborts any blocked Read in the scanner.
				// 关闭 body 以中止 scanner 中阻塞的 Read。
				b.rc.Close()
				return
			}
		}
	}
}

func (b *idleTimeoutBody) Close() error {
	b.once.Do(func() { close(b.done) })
	return b.rc.Close()
}

// responsesRequest is the JSON body sent to the /responses endpoint.
// responsesRequest 是发送到 /responses 端点的 JSON 请求体。
type responsesRequest struct {
	// Model is the model identifier for the request.
	// Model 是请求的模型标识符。
	Model string `json:"model"`
	// Input is the list of input items (conversation history).
	// Input 是输入项列表（对话历史）。
	Input []responsesItem `json:"input"`
	// Instructions becomes the first system message server-side.
	// Instructions 会成为服务端的第一条 system 消息。
	Instructions string `json:"instructions,omitempty"`
	// Tools advertises callable functions to the model.
	// Tools 向模型声明可调用的函数。
	Tools []responsesTool `json:"tools,omitempty"`
	// ToolChoice controls how the model picks tools; "auto" lets it decide.
	// ToolChoice 控制模型如何选择工具；"auto" 由模型自行决定。
	ToolChoice string `json:"tool_choice,omitempty"`
	// Reasoning selects the reasoning effort when non-empty.
	// Reasoning 非空时选择推理投入程度。
	Reasoning *responsesReasoning `json:"reasoning,omitempty"`
	// Stream enables SSE streaming.
	// Stream 启用 SSE 流式返回。
	Stream bool `json:"stream"`
}

// responsesReasoning configures reasoning effort on the Responses API.
// responsesReasoning 配置 Responses API 的推理投入程度。
type responsesReasoning struct {
	Effort string `json:"effort,omitempty"`
	// Summary controls whether (and how) reasoning summaries are returned;
	// "auto" lets the server decide.
	// Summary 控制是否（以及如何）返回推理摘要；"auto" 由服务端决定。
	Summary string `json:"summary,omitempty"`
}

// responsesItem is one input item in the /responses request body.
// DeepSeek accepts messages with plain-string content, function_call /
// function_call_output items, and reasoning items whose content is a block
// array of reasoning_text.
// responsesItem 是 /responses 请求体中的一个输入项。
// DeepSeek 接受纯字符串 content 的 message、function_call /
// function_call_output 项，以及 content 为 reasoning_text 块数组的
// reasoning 项。
type responsesItem struct {
	// Type is the item type: message / function_call / function_call_output /
	// reasoning / custom_tool_call / custom_tool_call_output.
	// Type 是项类型：message / function_call / function_call_output /
	// reasoning / custom_tool_call / custom_tool_call_output。
	Type string `json:"type"`
	// Role is the message author (user / assistant / system / developer).
	// Role 是消息作者（user / assistant / system / developer）。
	Role string `json:"role,omitempty"`
	// Content carries the item body: a plain JSON string for message items,
	// or a block array ([{type, text}]) for reasoning items. The any type
	// keeps a single wire field for both shapes.
	// Content 携带项主体：message 项为纯 JSON 字符串，reasoning 项为
	// 块数组（[{type, text}]）。用 any 类型让两种形态共用同一线上字段。
	Content any `json:"content,omitempty"`
	// CallID pairs function_call and function_call_output items.
	// CallID 配对 function_call 与 function_call_output 项。
	CallID string `json:"call_id,omitempty"`
	// Name is the function name for function_call items.
	// Name 是 function_call 项的函数名称。
	Name string `json:"name,omitempty"`
	// Arguments is the JSON-encoded arguments for function_call items.
	// Arguments 是 function_call 项的 JSON 编码参数。
	Arguments string `json:"arguments,omitempty"`
	// Output is the tool result for function_call_output items. It is a
	// pointer so the field is always serialized for function_call_output
	// items even when the result is an empty string: DeepSeek's Responses
	// API rejects the request with "missing field `output`" when the field
	// is absent (a plain string + omitempty would drop it).
	// Output 是 function_call_output 项的工具结果。用指针类型保证
	// function_call_output 项即使结果为空字符串也始终序列化该字段：
	// DeepSeek Responses API 在字段缺失时报 "missing field `output`"
	// （普通 string + omitempty 会丢掉空值字段）。
	Output *string `json:"output,omitempty"`
}

// responsesTool is the flat Responses API function tool definition.
// responsesTool 是扁平的 Responses API 函数工具定义。
type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// responsesStreamEvent is the union shape of every SSE event payload from
// the /responses stream; only the fields relevant to a given event type are
// populated. The event type is carried in the JSON "type" field.
// responsesStreamEvent 是 /responses 流中所有 SSE 事件负载的联合结构；
// 仅填充与具体事件类型相关的字段。事件类型由 JSON 的 "type" 字段携带。
type responsesStreamEvent struct {
	// Type is the SSE event type, e.g. "response.output_text.delta".
	// Type 是 SSE 事件类型，例如 "response.output_text.delta"。
	Type string `json:"type"`
	// Delta carries incremental text for "*delta" events.
	// Delta 为 "*delta" 事件携带增量文本。
	Delta string `json:"delta"`
	// ItemID / CallID attribute delta events to their output item.
	// ItemID / CallID 把增量事件归属到其输出项。
	ItemID string `json:"item_id"`
	CallID string `json:"call_id"`
	// Item holds the completed output item for output_item.done events.
	// Item 为 output_item.done 事件携带完成的输出项。
	Item *responsesOutputItem `json:"item"`
	// Response wraps usage and error info on terminal events.
	// Response 在终止事件上包装用量与错误信息。
	Response *responsesOutput `json:"response"`
	// Code / Message carry top-level error details on bare "error" events:
	// some providers send no response envelope at all, and dereferencing
	// Response.Error then panics (killing the whole process).
	// Code / Message 在裸 "error" 事件上携带顶层错误信息：部分供应商
	// 完全不带 response 包装，此时解引用 Response.Error 会 panic
	// （并杀死整个进程）。
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// responsesOutput is the top-level response object carried by terminal
// events (response.completed / incomplete / failed).
// responsesOutput 是终止事件（response.completed / incomplete / failed）
// 携带的顶层响应对象。
type responsesOutput struct {
	// Usage reports token usage.
	// Usage 报告令牌用量。
	Usage *Usage `json:"usage"`
	// Error describes the failure for response.failed events.
	// Error 描述 response.failed 事件的失败原因。
	Error *responsesError `json:"error"`
	// IncompleteDetails explains why response.incomplete was truncated
	// (e.g. "max_output_tokens").
	// IncompleteDetails 解释 response.incomplete 被截断的原因
	// （例如 "max_output_tokens"）。
	IncompleteDetails *responsesIncompleteDetails `json:"incomplete_details"`
}

// responsesIncompleteDetails carries the truncation reason on
// response.incomplete events.
// responsesIncompleteDetails 在 response.incomplete 事件上携带截断原因。
type responsesIncompleteDetails struct {
	Reason string `json:"reason"`
}

// responsesError is the error detail on response.failed events.
// responsesError 是 response.failed 事件上的错误详情。
type responsesError struct {
	Message string `json:"message"`
}

// responsesOutputItem is an output item in a /responses stream event.
// responsesOutputItem 是 /responses 流事件中的输出项。
type responsesOutputItem struct {
	// Type is the item type: message / function_call / reasoning /
	// custom_tool_call / web_search_call.
	// Type 是项类型：message / function_call / reasoning /
	// custom_tool_call / web_search_call。
	Type string `json:"type"`
	// Role is the message author.
	// Role 是消息作者。
	Role string `json:"role,omitempty"`
	// Content holds output_text blocks for message items.
	// Content 为 message 项持有 output_text 块。
	Content []responsesContentBlock `json:"content,omitempty"`
	// Summary holds summary blocks for reasoning items.
	// Summary 为 reasoning 项持有摘要块。
	Summary []responsesContentBlock `json:"summary,omitempty"`
	// CallID identifies the function call.
	// CallID 标识函数调用。
	CallID string `json:"call_id,omitempty"`
	// Name is the function name.
	// Name 是函数名称。
	Name string `json:"name,omitempty"`
	// Arguments is the JSON-encoded call arguments.
	// Arguments 是 JSON 编码的调用参数。
	Arguments string `json:"arguments,omitempty"`
}

// responsesContentBlock is one content block of an output item.
// responsesContentBlock 是输出项的一个内容块。
type responsesContentBlock struct {
	// Type is the block type, e.g. "output_text" / "summary_text" /
	// "reasoning_text".
	// Type 是块类型，例如 "output_text" / "summary_text" / "reasoning_text"。
	Type string `json:"type,omitempty"`
	// Text is the block's text content.
	// Text 是块的文本内容。
	Text string `json:"text,omitempty"`
}

// trailLineMax caps one aggregated trail line so merging cannot produce an
// unboundedly long single line; output stays readable, parseable, and safe
// for terminals and log systems.
// trailLineMax 限制单条聚合轨迹行的长度上限，防止合并逻辑产生无限长的
// 单行，保证输出可读、可解析、可被终端与日志系统安全承载。
const trailLineMax = 80

// trailAggregator folds SSE wire events into self-contained trail lines
// (each prefixed with [type]). Consecutive same-type deltas accumulate in
// buf until a newline, a type switch, an item-level event (forceBreak), or
// trailLineMax flushes them into a complete line. One instance per stream,
// owned by the stream goroutine.
// trailAggregator 把 SSE 线上事件折叠成自包含的轨迹行（每行带 [type]
// 前缀）。同 type 的连续增量累积在 buf 中，直到遇到换行、type 切换、
// 条目级事件（forceBreak）或 trailLineMax 上限才冲刷成完整行。每条流
// 一个实例，由流 goroutine 独占。
type trailAggregator struct {
	evType string
	buf    strings.Builder
}

// flush renders and clears the pending buffer.
// flush 渲染并清空待写缓冲。
func (a *trailAggregator) flush() string {
	if a.buf.Len() == 0 {
		return ""
	}
	line := a.line(a.evType, a.buf.String())
	a.buf.Reset()
	return line
}

// line renders one complete trail line.
// line 渲染一条完整的轨迹行。
func (a *trailAggregator) line(evType, text string) string {
	if text == "" {
		return "[" + evType + "]\n"
	}
	return "[" + evType + "] " + text + "\n"
}

// add folds one event's payload into the aggregator and returns the trail
// fragment to carry on the emitted event.
// add 把一个事件的载荷折叠进聚合器，返回随事件传递的轨迹片段。
func (a *trailAggregator) add(evType, text string, forceBreak bool) string {
	var out string
	if evType != a.evType || forceBreak {
		out = a.flush()
		a.evType = evType
	}
	a.buf.WriteString(text)
	if forceBreak || strings.ContainsRune(text, '\n') || a.buf.Len() >= trailLineMax {
		out += a.line(evType, a.buf.String())
		a.buf.Reset()
	}
	return out
}

// streamResponses sends a prompt to the /responses endpoint and returns a
// channel of ResponseEvent values parsed from the SSE stream. The channel
// closes when the stream ends (response.completed / incomplete / failed or
// EOF) or the context is cancelled. Called by Stream.
// streamResponses 向 /responses 端点发送提示，并返回从 SSE 流中解析出的
// ResponseEvent 值通道。流结束（response.completed / incomplete / failed
// 或 EOF）或 context 取消时通道关闭。由 Stream 调用。
func (c *ModelClient) streamResponses(ctx context.Context, prompt Prompt, model string) (<-chan ResponseEvent, error) {
	// Build the /responses request body from the prompt.
	// 从提示构建 /responses 请求体。
	effort := prompt.ReasoningEffort
	if effort == "" {
		effort = "medium"
	}
	// Model-level configured effort (providers.json) overrides the
	// per-turn/default value.
	// 模型级配置的推理强度（providers.json）覆盖按轮次/默认的取值。
	if c.reasoningEffort != "" {
		effort = c.reasoningEffort
	}
	summary := "auto"
	// Configured summary preference wins over the "auto" default.
	// 配置的摘要偏好覆盖默认的 "auto"。
	if c.reasoningSummary != "" {
		summary = c.reasoningSummary
	}
	reqBody := responsesRequest{
		Model:        model,
		Input:        buildResponsesInput(prompt.Input),
		Instructions: prompt.Instructions,
		Tools:        buildResponsesTools(prompt.Tools),
		ToolChoice:   "auto",
		Reasoning: &responsesReasoning{
			Effort:  effort,
			Summary: summary,
		},
		Stream: true,
	}

	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	raw = c.mergeExtra(raw)

	// The /responses endpoint hangs off the configured base URL; trim any
	// trailing slash to avoid "//".
	// /responses 端点挂在配置的基地址下；去除尾部斜杠避免 "//"。
	url := strings.TrimRight(c.baseURL, "/") + "/responses"
	// Hand the exact wire body to the request trace (thread log) before
	// sending; runs on the caller's goroutine, before any events flow.
	// 发送前把实际线上请求体交给 requestTrace（线程日志）；在调用方
	// goroutine 上、任何事件流出之前执行。
	if c.requestTrace != nil {
		c.requestTrace(raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, parseAPIError(resp)
	}

	events := make(chan ResponseEvent)
	// A stalled provider stream (no bytes at all) must surface as a scanner
	// error instead of blocking scanner.Next() forever. Wrap the body with an
	// idle watchdog: when nothing arrives within streamIdleTimeout the body
	// is closed, the blocked read fails, and the post-loop handler emits an
	// EventError so the turn aborts cleanly.
	// 停滞的供应商流（完全无字节）必须以 scanner 错误浮现，而不是让
	// scanner.Next() 永久阻塞。用空闲看门狗包装 body：streamIdleTimeout
	// 内无任何数据到达就关闭 body，阻塞的读取随之失败，循环后的处理
	// 会发出 EventError，使该轮干净地中止。
	scanner := NewSSEScanner(newIdleTimeoutBody(resp.Body, streamIdleTimeout()))

	go func() {
		defer resp.Body.Close()
		defer close(events)
		// Last-resort guard: a malformed provider event must degrade to a
		// stream error, never take the whole process down. Registered last
		// so it runs BEFORE close(events) (LIFO) and can still emit.
		// 最后防线：供应商的畸形事件必须降级为流错误，绝不能拖垮整个
		// 进程。最后注册，因而按 LIFO 先于 close(events) 执行，仍可发事件。
		defer func() {
			if r := recover(); r != nil {
				select {
				case <-ctx.Done():
				case events <- ResponseEvent{Type: EventError, Err: fmt.Errorf("responses stream panic: %v", r)}:
				}
			}
		}()
		// The SSE event trail aggregates wire events into self-contained
		// lines (each prefixed with [type]) carried on the emitted
		// ResponseEvent via its Trail field. The consumer (processStream)
		// writes them single-threaded, so trail lines and item log lines
		// interleave in exact event order. Consecutive same-type deltas
		// aggregate into one line until a newline, a type switch, an
		// item-level event, or trailLineMax flushes it. Each case derives
		// its own payload and calls trailAggregator.add inline, so a
		// single switch drives both emission and trail.
		// SSE 事件轨迹把线上事件聚合成自包含的行（每行带 [type] 前缀），
		// 随发出的 ResponseEvent 的 Trail 字段传递。消费方（processStream）
		// 单线程写入，因此轨迹行与条目日志行按真实事件顺序交错。同 type
		// 的连续增量聚合到同一行，直到遇到换行、type 切换、条目级事件或
		// trailLineMax 上限时才冲刷成行。各 case 自行派生载荷并内联调用
		// trailAggregator.add，单一 switch 同时驱动事件发出与轨迹记录。
		var trailAgg trailAggregator

		for scanner.Next() {
			data := scanner.Data()
			if data == "" {
				continue
			}

			var ev responsesStreamEvent
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				continue
			}

			switch ev.Type {
			case "response.output_text.delta":
				if ev.Delta != "" {
					if !c.emit(ctx, events, ResponseEvent{Type: EventOutputTextDelta, DeltaText: ev.Delta, ItemID: ev.ItemID, Trail: trailAgg.add(ev.Type, ev.Delta, false)}) {
						return
					}
				}

			case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
				// DeepSeek streams chain-of-thought via reasoning_text.delta;
				// OpenAI uses reasoning_summary_text.delta. Map both to the
				// internal EventReasoningDelta event.
				// DeepSeek 通过 reasoning_text.delta 流式输出思维链；
				// OpenAI 使用 reasoning_summary_text.delta。两者都映射到
				// 内部的 EventReasoningDelta 事件。
				if ev.Delta != "" {
					if !c.emit(ctx, events, ResponseEvent{Type: EventReasoningDelta, DeltaReasoning: ev.Delta, ItemID: ev.ItemID, Trail: trailAgg.add(ev.Type, ev.Delta, false)}) {
						return
					}
				}

			case "response.output_item.done":
				if ev.Item == nil {
					continue
				}
				if item, ok := ev.Item.toResponseItem(); ok {
					if !c.emit(ctx, events, ResponseEvent{Type: EventOutputItemDone, Item: &item, Trail: trailAgg.add(ev.Type, ev.Item.traceLabel(), true)}) {
						return
					}
				}

			case "response.completed":
				// Terminal event carries usage.
				// 终止事件携带用量。
				if ev.Response != nil && ev.Response.Usage != nil {
					if !c.emit(ctx, events, ResponseEvent{Type: EventCompleted, Usage: ev.Response.Usage, Trail: trailAgg.add(ev.Type, "", true)}) {
						return
					}
				}
				// Terminal events end the stream: unlike Chat Completions
				// there is no [DONE] sentinel, and the server may keep the
				// SSE connection open afterwards. Stop reading here instead
				// of waiting for EOF or the HTTP client timeout.
				// 终止事件即流结束：与 Chat Completions 不同，这里没有
				// [DONE] 哨兵，且服务器之后可能保持 SSE 连接打开。
				// 在此停止读取，而不是等待 EOF 或 HTTP 客户端超时。
				return

			case "response.incomplete":
				// The response was truncated (e.g. max_output_tokens) but
				// already-delivered output items remain valid: still emit
				// usage, then surface the truncation reason as a typed
				// EventIncomplete instead of silently treating it as a
				// normal completion.
				// 响应被截断（如达到 max_output_tokens），但已交付的输出项
				// 仍然有效：仍然发出用量，然后以类型化的 EventIncomplete
				// 呈现截断原因，而不是静默地当作正常完成。
				reason := "unknown"
				if ev.Response != nil && ev.Response.IncompleteDetails != nil && ev.Response.IncompleteDetails.Reason != "" {
					reason = ev.Response.IncompleteDetails.Reason
				}
				if ev.Response != nil && ev.Response.Usage != nil {
					if !c.emit(ctx, events, ResponseEvent{Type: EventCompleted, Usage: ev.Response.Usage}) {
						return
					}
				}
				if !c.emit(ctx, events, ResponseEvent{
					Type:  EventIncomplete,
					Err:   fmt.Errorf("incomplete response, reason: %s", reason),
					Trail: trailAgg.add(ev.Type, "reason: "+reason, true),
				}) {
					return
				}
				return

			case "response.failed":
				// Classify the failure message into a typed error (context
				// window / quota / overloaded / rate limit) and emit it as
				// EventFailed with Err — the failure must NOT be disguised
				// as an assistant message item, which would make it look
				// like normal model output downstream.
				// 把失败消息分类为类型化错误（上下文窗口/配额/超载/限速）
				// 并以携带 Err 的 EventFailed 发出——失败绝不能伪装成
				// assistant 消息项，否则下游会把它当成模型的正常输出。
				msg := "responses stream failed"
				if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
					msg = ev.Response.Error.Message
				}
				if !c.emit(ctx, events, ResponseEvent{Type: EventFailed, Err: classifyResponsesError(msg), Trail: trailAgg.add(ev.Type, msg, true)}) {
					return
				}
				// response.failed is also terminal; stop reading.
				// response.failed 同样是终止事件；停止读取。
				return

			case "error":
				// Error events arrive in two shapes: a bare top-level event
				// (code/message) or one wrapping a response object. Neither
				// is guaranteed present — never dereference blindly.
				// 错误事件有两种形态：裸顶层事件（code/message）或包装了
				// response 对象的事件。两者都不保证存在——绝不能盲目解引用。
				msg := "responses stream error"
				if ev.Message != "" {
					msg += ", " + ev.Message
				} else if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
					msg += ", " + ev.Response.Error.Message
				}
				if !c.emit(ctx, events, ResponseEvent{Type: EventError, Err: fmt.Errorf("%s", msg), Trail: trailAgg.add(ev.Type, msg, true)}) {
					return
				}
			}
		}

		if err := scanner.Err(); err != nil {
			select {
			case <-ctx.Done():
			case events <- ResponseEvent{Type: EventError, Err: fmt.Errorf("stream read: %w", err)}:
			}
		}
	}()

	return events, nil
}

// emit sends ev on the channel unless the context is cancelled. It reports
// whether the send succeeded.
// emit 在 context 未取消时把 ev 发送到通道。返回发送是否成功。
func (c *ModelClient) emit(ctx context.Context, ch chan<- ResponseEvent, ev ResponseEvent) bool {
	select {
	case <-ctx.Done():
		return false
	case ch <- ev:
		return true
	}
}

// traceLabel returns a short one-line label describing the item for the
// SSE event trail (e.g. "message: 你好…", "function_call shell (call_00_x…)",
// "reasoning (512 chars)").
// traceLabel 返回描述该项的单行短标签，用于 SSE 事件轨迹
// （例如 "message: 你好…"、"function_call shell (call_00_x…)"、
// "reasoning (512 chars)"）。
func (item *responsesOutputItem) traceLabel() string {
	const maxText = 40
	clip := func(s string) string {
		r := []rune(s)
		if len(r) > maxText {
			return string(r[:maxText]) + "…"
		}
		return s
	}
	switch item.Type {
	case "message":
		var b strings.Builder
		for _, blk := range item.Content {
			b.WriteString(blk.Text)
		}
		return "message: " + clip(b.String())
	case "function_call":
		return "function_call " + item.Name + " (" + clip(item.CallID) + ")"
	case "reasoning":
		n := 0
		for _, blk := range item.Summary {
			n += len([]rune(blk.Text))
		}
		for _, blk := range item.Content {
			n += len([]rune(blk.Text))
		}
		return fmt.Sprintf("reasoning (%d chars)", n)
	}
	return item.Type
}

// toResponseItem converts a /responses output item into a protocol
// ResponseItem. Unsupported item types (web_search_call, custom_tool_call)
// return ok=false and are skipped.
// toResponseItem 把 /responses 输出项转换为 protocol ResponseItem。
// 不支持的项类型（web_search_call、custom_tool_call）返回 ok=false 并被跳过。
func (item *responsesOutputItem) toResponseItem() (protocol.ResponseItem, bool) {
	switch item.Type {
	case "message":
		// Concatenate all text blocks (normally a single output_text).
		// 拼接所有文本块（通常只有一个 output_text）。
		var b strings.Builder
		for _, blk := range item.Content {
			b.WriteString(blk.Text)
		}
		text := b.String()
		if text == "" {
			return protocol.ResponseItem{}, false
		}
		role := item.Role
		if role == "" {
			role = "assistant"
		}
		return protocol.ResponseItem{
			Type: protocol.RITypeMessage,
			Role: role,
			Content: []protocol.ContentBlock{
				{Type: protocol.CTOutputText, Text: text},
			},
		}, true

	case "function_call":
		return protocol.NewFunctionCall(
			protocol.CallId(item.CallID),
			item.Name,
			item.Arguments,
		), true

	case "reasoning":
		// Prefer the summary blocks; fall back to plaintext content blocks
		// (DeepSeek reasoning items carry reasoning_text content).
		// 优先使用摘要块；回退到明文内容块（DeepSeek 的 reasoning 项携带
		// reasoning_text 内容）。
		var b strings.Builder
		for _, blk := range item.Summary {
			b.WriteString(blk.Text)
		}
		if b.Len() == 0 {
			for _, blk := range item.Content {
				b.WriteString(blk.Text)
			}
		}
		if b.Len() == 0 {
			return protocol.ResponseItem{}, false
		}
		return protocol.NewReasoning(b.String()), true
	}
	return protocol.ResponseItem{}, false
}

// buildResponsesInput converts the conversation history into /responses
// input items. System messages are skipped (use the instructions parameter
// instead); reasoning items are echoed back as reasoning_text blocks, which
// DeepSeek's thinking models require in front of their function calls.
// buildResponsesInput 把对话历史转换为 /responses 输入项。跳过 system
// 消息（改用 instructions 参数）；reasoning 项以 reasoning_text 块回传，
// DeepSeek 思维链模型要求其 function_call 前带有对应推理内容。
func buildResponsesInput(items []protocol.ResponseItem) []responsesItem {
	out := make([]responsesItem, 0, len(items))
	for _, item := range items {
		switch {
		case item.IsMessage():
			// Skip system messages: instructions already carry them.
			// 跳过 system 消息：instructions 已携带它们。
			if item.Role == "system" {
				continue
			}
			role := item.Role
			if role == "" {
				role = "user"
			}
			out = append(out, responsesItem{
				Type:    "message",
				Role:    role,
				Content: item.GetText(),
			})

		case item.Type == protocol.RITypeFunctionCall:
			out = append(out, responsesItem{
				Type:      "function_call",
				CallID:    string(item.CallID),
				Name:      item.Name,
				Arguments: item.Arguments,
			})

		case item.Type == protocol.RITypeFunctionCallOutput || item.Type == protocol.RITypeCustomToolCallOutput:
			// Always serialize the output field, even when empty.
			// 始终序列化 output 字段，即使为空。
			output := item.Output
			out = append(out, responsesItem{
				Type:   "function_call_output",
				CallID: string(item.CallID),
				Output: &output,
			})

		case item.Type == protocol.RITypeReasoning:
			// Echo reasoning items back as reasoning_text blocks: DeepSeek's
			// Responses API validates that thinking-model function calls are
			// preceded by their reasoning, and rejects requests where the
			// reasoning is missing with a 400 ("The reasoning_text ...").
			// Empty reasoning items are still skipped.
			// 把 reasoning 项以 reasoning_text 块回传：DeepSeek 的
			// Responses API 校验思维链模型的 function_call 前须有对应
			// reasoning，缺失时以 400 拒绝（"The reasoning_text ..."）。
			// 空的 reasoning 项仍然跳过。
			if item.Summary == "" {
				continue
			}
			out = append(out, responsesItem{
				Type: "reasoning",
				Content: []responsesContentBlock{
					{Type: "reasoning_text", Text: item.Summary},
				},
			})
		}
	}
	return regroupParallelCalls(out)
}

// regroupParallelCalls reorders interleaved call/output sequences so that all
// calls of one assistant turn come first, followed by their outputs.
// DeepSeek's Responses API merges a function_call into the adjacent assistant
// message; with parallel tool calls our context stores them interleaved
// (call_a, output_a, call_b, output_b — outputs are appended when each tool
// finishes during the stream), which leaves call_b stranded after a tool
// message with no reasoning in front, failing the thinking-mode validation
// ("The reasoning_text in the thinking mode must be passed back to the API").
// Grouping calls before outputs restores the standard parallel-tool-call shape
// (reasoning, message, call_a, call_b, output_a, output_b) so the whole turn
// merges into one assistant message. The call_id pairing keeps semantics.
// regroupParallelCalls 把交错的 call/output 序列重排为同一回合的所有
// call 在前、output 统一在后。DeepSeek 的 Responses API 会把 function_call
// 合并进相邻的 assistant 消息；并行工具调用时本地上下文按流中执行顺序
// 交错存储（call_a、output_a、call_b、output_b——每个工具在流中执行完就
// 追加其输出），导致 call_b 前面是 tool 消息而没有 reasoning，触发思维链
// 校验失败（"The reasoning_text in the thinking mode must be passed back"）。
// 分组重排恢复并行工具调用的标准形态（reasoning、message、call_a、
// call_b、output_a、output_b），整个回合得以合并为一条 assistant 消息。
// call_id 配对保证语义不变。
func regroupParallelCalls(items []responsesItem) []responsesItem {
	out := make([]responsesItem, 0, len(items))
	var calls, outputs []responsesItem
	flush := func() {
		out = append(out, calls...)
		out = append(out, outputs...)
		calls, outputs = nil, nil
	}
	for _, it := range items {
		switch it.Type {
		case "function_call", "custom_tool_call":
			calls = append(calls, it)
		case "function_call_output", "custom_tool_call_output":
			outputs = append(outputs, it)
		default:
			// Any other item (reasoning / message / user message) ends the
			// current call-output group.
			// 其他项（reasoning / message / user 消息）结束当前分组。
			flush()
			out = append(out, it)
		}
	}
	flush()
	return out
}

// buildResponsesTools converts ToolSpecs to the flat Responses API tool
// definition format.
// buildResponsesTools 将 ToolSpec 转换为扁平的 Responses API 工具定义格式。
func buildResponsesTools(specs []ToolSpec) []responsesTool {
	tools := make([]responsesTool, 0, len(specs))
	for _, s := range specs {
		tools = append(tools, responsesTool{
			Type:        "function",
			Name:        s.Name,
			Description: s.Description,
			Parameters:  s.Parameters,
		})
	}
	return tools
}
