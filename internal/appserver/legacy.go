package appserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/H-H1/actx/internal/config"
	"github.com/H-H1/actx/internal/protocol"
)

// This file implements the legacy Electron-desktop era method aliases
// 本文件实现用户点名的旧一代 Electron 桌面端方法别名
// (newConversation, sendUserTurn, sendUserMessage, interruptConversation,
// （newConversation、sendUserTurn、sendUserMessage、interruptConversation、
// add/removeConversationListener) and the v1 notification set those clients
// add/removeConversationListener），以及这些客户端期望的 v1 通知集。
// expect. Legacy threads keep v2 bookkeeping internally but emit only the
// 旧代线程内部保持 v2 记账，但只发射 v1 通知；
// v1 notifications; the two sets are mutually exclusive per thread.
// 两套通知按线程互斥。

// --- Legacy method params / responses ---
// --- 旧代方法参数 / 响应 ---

// NewConversationParams is the legacy newConversation request.
// NewConversationParams 是旧代 newConversation 请求。
type NewConversationParams struct {
	// ConversationID is the client-supplied conversation id; validated as a
	// ConversationID 是客户端提供的会话 id；作为 UUID 校验，
	// UUID and regenerated when invalid or absent.
	// 无效或缺省时重新生成。
	ConversationID string `json:"conversationId,omitempty"`
	// Model is the model to use for the conversation.
	// Model 是会话使用的模型。
	Model string `json:"model,omitempty"`
	// Cwd is the working directory for the conversation.
	// Cwd 是会话的工作目录。
	Cwd string `json:"cwd"`
	// ApprovalPolicy is the approval policy for the conversation.
	// ApprovalPolicy 是会话的审批策略。
	ApprovalPolicy string `json:"approvalPolicy,omitempty"`
	// SandboxPolicy is the sandbox policy for the conversation.
	// SandboxPolicy 是会话的沙箱策略。
	SandboxPolicy string `json:"sandboxPolicy,omitempty"`
	// Instructions become the thread's user instructions.
	// Instructions 作为该线程的用户指令。
	Instructions string `json:"instructions,omitempty"`
}

// NewConversationResponse is the legacy newConversation response.
// NewConversationResponse 是旧代 newConversation 响应。
type NewConversationResponse struct {
	// ConversationID is the id of the created conversation.
	// ConversationID 是所创建会话的 id。
	ConversationID string `json:"conversationId"`
	// Model is the model used by the conversation.
	// Model 是会话使用的模型。
	Model string `json:"model"`
	// ReasoningEffort is the fixed reasoning effort report.
	// ReasoningEffort 是固定汇报的推理努力级别。
	ReasoningEffort string `json:"reasoningEffort"`
}

// SendUserTurnParams is the legacy sendUserTurn / sendUserMessage request.
// SendUserTurnParams 是旧代 sendUserTurn / sendUserMessage 请求。
type SendUserTurnParams struct {
	// ConversationID is the id of the conversation to send input to.
	// ConversationID 是接收输入的会话 id。
	ConversationID string `json:"conversationId"`
	// Items is the list of input items ({type:"text", text}).
	// Items 是输入项列表（{type:"text", text}）。
	Items []UserInput `json:"items"`
}

// ConversationIDParams is the legacy single-conversation-id request.
// ConversationIDParams 是旧代仅含会话 id 的请求。
type ConversationIDParams struct {
	// ConversationID is the id of the conversation.
	// ConversationID 是会话 id。
	ConversationID string `json:"conversationId"`
}

// --- Legacy notification params ---
// --- 旧代通知参数 ---

// LegacyTurnStartParams is used for the legacy turn/start notification.
// LegacyTurnStartParams 用于旧代 turn/start 通知。
type LegacyTurnStartParams struct {
	// ConversationID is the id of the conversation owning the turn.
	// ConversationID 是轮次所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the started turn.
	// TurnID 是已启动轮次的 id。
	TurnID string `json:"turnId"`
}

// LegacyItemParams is used for legacy item/started and item/completed.
// LegacyItemParams 用于旧代 item/started 与 item/completed 通知。
type LegacyItemParams struct {
	// ConversationID is the id of the conversation owning the item.
	// ConversationID 是项目所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the turn owning the item.
	// TurnID 是项目所属轮次的 id。
	TurnID string `json:"turnId"`
	// Item is the legacy-shaped thread item.
	// Item 是旧代形状的线程项目。
	Item any `json:"item"`
}

// LegacyTurnCompletedParams is used for the legacy turn/completed notification.
// LegacyTurnCompletedParams 用于旧代 turn/completed 通知。
type LegacyTurnCompletedParams struct {
	// ConversationID is the id of the conversation owning the turn.
	// ConversationID 是轮次所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the completed turn.
	// TurnID 是已完成轮次的 id。
	TurnID string `json:"turnId"`
}

// LegacyTokenCountParams is used for the turn/tokenCount notification.
// LegacyTokenCountParams 用于 turn/tokenCount 通知。
type LegacyTokenCountParams struct {
	// ConversationID is the id of the conversation owning the turn.
	// ConversationID 是轮次所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the finished turn.
	// TurnID 是已完成轮次的 id。
	TurnID string `json:"turnId"`
	// InputTokens is the prompt size (whole context) of the last model call.
	// InputTokens 是最近一次模型调用的提示规模（整个上下文）。
	InputTokens int `json:"inputTokens"`
	// OutputTokens is the completion size of the finished turn.
	// OutputTokens 是该轮次生成的补全规模。
	OutputTokens int `json:"outputTokens"`
}

// LegacyTurnAbortedParams is used for the legacy turn/aborted notification.
// LegacyTurnAbortedParams 用于旧代 turn/aborted 通知。
type LegacyTurnAbortedParams struct {
	// ConversationID is the id of the conversation owning the turn.
	// ConversationID 是轮次所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the aborted turn.
	// TurnID 是被中止轮次的 id。
	TurnID string `json:"turnId"`
	// Reason is the abort reason, e.g. "user interrupt".
	// Reason 是中止原因，例如 "user interrupt"。
	Reason string `json:"reason"`
}

// LegacyTurnFailedParams is used for the legacy turn/failed notification.
// LegacyTurnFailedParams 用于旧代 turn/failed 通知。
type LegacyTurnFailedParams struct {
	// ConversationID is the id of the conversation owning the turn.
	// ConversationID 是轮次所属会话的 id。
	ConversationID string `json:"conversationId"`
	// TurnID is the id of the failed turn.
	// TurnID 是失败轮次的 id。
	TurnID string `json:"turnId"`
	// Error holds the failure message.
	// Error 保存失败消息。
	Error struct {
		// Message is the error message.
		// Message 是错误消息。
		Message string `json:"message"`
	} `json:"error"`
}

// LegacyErrorParams is used for the legacy error notification.
// LegacyErrorParams 用于旧代 error 通知。
type LegacyErrorParams struct {
	// Message is the error message.
	// Message 是错误消息。
	Message string `json:"message"`
}

// --- Legacy thread item shapes ---
// --- 旧代线程项目形状 ---

// LegacyAgentMessageItem is the legacy agentMessage item.
// LegacyAgentMessageItem 是旧代 agentMessage 项目。
type LegacyAgentMessageItem struct {
	// Type is the item type discriminator, always "agentMessage".
	// Type 是项目类型判别值，恒为 "agentMessage"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Text is the message text.
	// Text 是消息文本。
	Text string `json:"text"`
}

// LegacyAgentReasoningItem is the legacy agentReasoning item.
// LegacyAgentReasoningItem 是旧代 agentReasoning 项目。
type LegacyAgentReasoningItem struct {
	// Type is the item type discriminator, always "agentReasoning".
	// Type 是项目类型判别值，恒为 "agentReasoning"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Text is the reasoning text.
	// Text 是推理文本。
	Text string `json:"text"`
}

// LegacyItemStatus is the legacy nested status object.
// LegacyItemStatus 是旧代的嵌套 status 对象。
type LegacyItemStatus struct {
	// Type is the status type: "inProgress", "completed" or "failed".
	// Type 是状态类型："inProgress"、"completed" 或 "failed"。
	Type string `json:"type"`
}

// LegacyCommandExecutionItem is the legacy commandExecution item: the
// LegacyCommandExecutionItem 是旧代 commandExecution 项目：
// command is an argv array and status is a nested object.
// command 是 argv 数组，status 是嵌套对象。
type LegacyCommandExecutionItem struct {
	// Type is the item type discriminator, always "commandExecution".
	// Type 是项目类型判别值，恒为 "commandExecution"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Command is the command argv array.
	// Command 是命令 argv 数组。
	Command []string `json:"command"`
	// AggregatedOutput is the full command output.
	// AggregatedOutput 是完整命令输出。
	AggregatedOutput string `json:"aggregatedOutput"`
	// ExitCode is the command exit code.
	// ExitCode 是命令退出码。
	ExitCode int `json:"exitCode"`
	// Status is the nested status object.
	// Status 是嵌套的 status 对象。
	Status LegacyItemStatus `json:"status"`
}

// LegacyFileChangeEntry describes one change in a legacy fileChange item.
// LegacyFileChangeEntry 描述旧代 fileChange 项目中的一个变更。
type LegacyFileChangeEntry struct {
	// Path is the changed file path.
	// Path 是被变更文件的路径。
	Path string `json:"path"`
	// Kind is the change kind: "add" or "remove".
	// Kind 是变更类型："add" 或 "remove"。
	Kind string `json:"kind"`
}

// LegacyFileChangeItem is the legacy fileChange item.
// LegacyFileChangeItem 是旧代 fileChange 项目。
type LegacyFileChangeItem struct {
	// Type is the item type discriminator, always "fileChange".
	// Type 是项目类型判别值，恒为 "fileChange"。
	Type string `json:"type"`
	// ID is the unique item identifier.
	// ID 是唯一的项目标识符。
	ID string `json:"id"`
	// Changes lists the individual file changes.
	// Changes 列出各个文件变更。
	Changes []LegacyFileChangeEntry `json:"changes"`
	// AggregatedOutput is the patch text.
	// AggregatedOutput 是补丁文本。
	AggregatedOutput string `json:"aggregatedOutput"`
	// Status is the nested status object.
	// Status 是嵌套的 status 对象。
	Status LegacyItemStatus `json:"status"`
}

// --- Legacy handlers ---
// --- 旧代处理程序 ---

// handleNewConversation implements the legacy newConversation alias: it spawns
// handleNewConversation 实现旧代 newConversation 别名：像 thread/start 一样
// a thread like thread/start, marks it legacy, and replies with the v1 shape.
// 启动线程、标记为 legacy，并以 v1 形状响应。
func (s *Server) handleNewConversation(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var p NewConversationParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			s.sendError(id, ErrCodeInvalidParams, "invalid newConversation params")
			return
		}
	}

	// Reuse the client-supplied conversation id when it is a valid UUID;
	// 客户端提供的会话 id 是有效 UUID 时沿用；
	// otherwise generate a snowflake id (protocol.NewThreadId), which is
	// time-ordered and used as the persistent uid on the client side.
	// 否则生成雪花 id（protocol.NewThreadId）：按时间有序，作为客户端
	// 持久化保存的 uid。
	conversationID := p.ConversationID
	if conversationID == "" {
		conversationID = protocol.NewThreadId()
	} else if _, err := uuid.Parse(conversationID); err != nil {
		conversationID = protocol.NewThreadId()
	}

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
	// Approval / sandbox overrides: parsed and validated eagerly so a typo
	// fails the request instead of silently using the server default.
	// 审批 / 沙箱覆盖：先解析校验，拼写错误直接报错而不是静默用服务端默认。
	if p.ApprovalPolicy != "" {
		ap, err := config.ParseApprovalPolicy(p.ApprovalPolicy)
		if err != nil {
			s.sendError(id, ErrCodeInvalidParams, fmt.Sprintf("invalid approvalPolicy %q: %v", p.ApprovalPolicy, err))
			return
		}
		copyCfg := *threadCfg
		copyCfg.ApprovalPolicy = ap
		threadCfg = &copyCfg
	}
	if p.SandboxPolicy != "" {
		sp, err := config.ParseSandboxPolicy(p.SandboxPolicy)
		if err != nil {
			s.sendError(id, ErrCodeInvalidParams, fmt.Sprintf("invalid sandboxPolicy %q: %v", p.SandboxPolicy, err))
			return
		}
		copyCfg := *threadCfg
		copyCfg.SandboxPolicy = sp
		threadCfg = &copyCfg
	}
	// Legacy instructions become the thread's user instructions.
	// 旧代 instructions 作为该线程的用户指令。
	if p.Instructions != "" {
		copyCfg := *threadCfg
		copyCfg.UserInstructions = p.Instructions
		threadCfg = &copyCfg
	}

	cwd := p.Cwd
	if cwd == "" {
		cwd = s.cfg.Cwd
	}

	// Spawn as a legacy thread: no thread/started notification is emitted
	// 以 legacy 线程启动：旧代没有 thread/started 通知，不发送。
	// for legacy threads (the old protocol has none).
	ts, err := s.spawnThread(ctx, threadCfg, conversationID, cwd, true, nil)
	if err != nil {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("failed to spawn agent: %v", err))
		return
	}

	s.sendResponse(id, NewConversationResponse{
		ConversationID:  ts.id,
		Model:           ts.model,
		ReasoningEffort: "medium",
	})
}

// handleSendUserTurn implements the legacy sendUserTurn alias.
// handleSendUserTurn 实现旧代 sendUserTurn 别名。
func (s *Server) handleSendUserTurn(id json.RawMessage, params json.RawMessage) {
	var p SendUserTurnParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid sendUserTurn params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ConversationID]
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ConversationID))
		return
	}

	turn := s.beginTurn(ts, p.Items)

	if ts.legacy {
		// Legacy clients get the v1 turn/start notification and a null result.
		// 旧代客户端收到 v1 turn/start 通知，result 为 null。
		s.sendNotification("turn/start", LegacyTurnStartParams{
			ConversationID: p.ConversationID,
			TurnID:         turn.ID,
		})
		s.sendResponse(id, nil)
		return
	}

	// A v2 thread driven through the legacy alias still gets the v2
	// 通过旧代别名驱动的 v2 线程仍收到 v2 通知序列。
	// notification sequence.
	s.notifyTurnStarted(p.ConversationID, turn)
	s.sendResponse(id, nil)
}

// handleSendUserMessage implements the deprecated sendUserMessage alias.
// handleSendUserMessage 实现已弃用的 sendUserMessage 别名。
func (s *Server) handleSendUserMessage(id json.RawMessage, params json.RawMessage) {
	if s.logger != nil {
		s.logger.Warn("sendUserMessage is deprecated; use sendUserTurn")
	}
	s.handleSendUserTurn(id, params)
}

// handleInterruptConversation implements the legacy interruptConversation
// handleInterruptConversation 实现旧代 interruptConversation 别名：
// alias: it submits an interrupt op to the conversation's agent.
// 向会话代理提交中断 Op。
func (s *Server) handleInterruptConversation(id json.RawMessage, params json.RawMessage) {
	var p ConversationIDParams
	if err := json.Unmarshal(params, &p); err != nil {
		s.sendError(id, ErrCodeInvalidParams, "invalid interruptConversation params")
		return
	}

	s.mu.Lock()
	ts, ok := s.threads[p.ConversationID]
	if ok {
		ts.ACTX.Submit(protocol.NewInterruptOp())
	}
	s.mu.Unlock()

	if !ok {
		s.sendError(id, ErrCodeInternal, fmt.Sprintf("thread not found: %s", p.ConversationID))
		return
	}

	s.sendResponse(id, map[string]any{})
}

// handleConversationConversation implements add/removeConversationListener:
// handleConversationListener 实现 add/removeConversationListener：
// no-ops that acknowledge with an empty object.
// 无操作，返回空对象确认。
func (s *Server) handleConversationListener(id json.RawMessage, params json.RawMessage) {
	var p ConversationIDParams
	if len(params) > 0 {
		_ = json.Unmarshal(params, &p)
	}
	s.sendResponse(id, map[string]any{})
}

// --- Legacy event bridge ---
// --- 旧代事件桥接 ---

// bridgeLegacyEvent maps agent events to the v1 (Electron-era) notification
// bridgeLegacyEvent 将代理事件映射为 v1（Electron 桌面端）通知集。
// set. Internal turn bookkeeping stays v2 so thread/read stays consistent.
// 内部轮次记账保持 v2，使 thread/read 保持一致。
func (s *Server) bridgeLegacyEvent(threadID string, ts *threadState, msg protocol.EventMsg) {
	turnID := ts.activeTurn

	switch msg.Type {

	case protocol.EvAgentMessage:
		if msg.Message == "" {
			return
		}
		itemID := "msg-" + turnID
		s.completeAgentMessageItem(ts, turnID, itemID, msg.Message)
		s.sendNotification("item/completed", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyAgentMessageItem{
				Type: "agentMessage",
				ID:   itemID,
				Text: msg.Message,
			},
		})
		return

	case protocol.EvAgentReasoning:
		if msg.Message == "" {
			return
		}
		itemID := "reasoning-" + turnID
		s.completeReasoningItem(ts, turnID, itemID, msg.Message)
		s.sendNotification("item/completed", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyAgentReasoningItem{
				Type: "agentReasoning",
				ID:   itemID,
				Text: msg.Message,
			},
		})
		return

	case protocol.EvExecCommandBegin:
		itemID := "cmd-" + msg.CallID
		s.ensureCommandItem(ts, turnID, itemID, strings.Join(msg.Command, " "), msg.Cwd)
		s.sendNotification("item/started", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyCommandExecutionItem{
				Type:             "commandExecution",
				ID:               itemID,
				Command:          msg.Command,
				AggregatedOutput: "",
				ExitCode:         0,
				Status:           LegacyItemStatus{Type: "inProgress"},
			},
		})
		return

	case protocol.EvExecCommandEnd:
		itemID := "cmd-" + msg.CallID
		exitCode := 0
		if msg.ExitCode != nil {
			exitCode = *msg.ExitCode
		}
		status := "completed"
		if exitCode != 0 {
			status = "failed"
		}
		s.completeCommandItem(ts, turnID, itemID, exitCode, msg.DurationMs, msg.Output)
		s.sendNotification("item/completed", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyCommandExecutionItem{
				Type:             "commandExecution",
				ID:               itemID,
				Command:          msg.Command,
				AggregatedOutput: msg.Output,
				ExitCode:         exitCode,
				Status:           LegacyItemStatus{Type: status},
			},
		})
		return

	case protocol.EvToolCallBegin:
		itemID := "tool-" + msg.CallID
		s.ensureToolCallItem(ts, turnID, itemID, msg.ToolName, msg.Arguments)
		s.sendNotification("item/started", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: ToolCallItem{
				Type:      "toolCall",
				ID:        itemID,
				Tool:      msg.ToolName,
				Arguments: msg.Arguments,
				Output:    nil,
				Status:    "inProgress",
			},
		})
		return

	case protocol.EvToolCallEnd:
		itemID := "tool-" + msg.CallID
		status := "completed"
		if strings.HasPrefix(msg.Message, "error: ") {
			status = "failed"
		}
		s.completeToolCallItem(ts, turnID, itemID, msg.Message, status)
		s.sendNotification("item/completed", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: ToolCallItem{
				Type:      "toolCall",
				ID:        itemID,
				Tool:      msg.ToolName,
				Arguments: msg.Arguments,
				Output:    &msg.Message,
				Status:    status,
			},
		})
		return

	case protocol.EvExecApprovalRequest:
		// Approval requests use the same v1-compatible methods; the
		// 审批请求使用相同的 v1 兼容方法；
		// conversationId field carries the thread id.
		// conversationId 字段承载线程 id。
		s.sendExecApprovalRequest(threadID, msg.CallID, msg.Command, msg.Cwd)
		return

	case protocol.EvPatchApplyBegin:
		itemID := "patch-" + msg.CallID
		s.ensureFileChangeItem(ts, turnID, itemID)
		s.sendNotification("item/started", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyFileChangeItem{
				Type:    "fileChange",
				ID:      itemID,
				Changes: []LegacyFileChangeEntry{},
				Status:  LegacyItemStatus{Type: "inProgress"},
			},
		})
		return

	case protocol.EvPatchApplyUpdated:
		itemID := "patch-" + msg.CallID
		s.completeFileChangeItem(ts, turnID, itemID)
		s.sendNotification("item/completed", LegacyItemParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Item: LegacyFileChangeItem{
				Type:             "fileChange",
				ID:               itemID,
				Changes:          []LegacyFileChangeEntry{},
				AggregatedOutput: msg.Message,
				Status:           LegacyItemStatus{Type: "completed"},
			},
		})
		return

	case protocol.EvPatchApprovalRequest:
		s.sendPatchApprovalRequest(threadID, msg.CallID, msg.PatchContent)
		return

	case protocol.EvTurnComplete:
		s.finishTurn(ts, turnID, "completed", nil)
		s.sendNotification("turn/completed", LegacyTurnCompletedParams{
			ConversationID: threadID,
			TurnID:         turnID,
		})
		return

	case protocol.EvTurnAborted:
		s.finishTurn(ts, turnID, "interrupted", nil)
		s.sendNotification("turn/aborted", LegacyTurnAbortedParams{
			ConversationID: threadID,
			TurnID:         turnID,
			Reason:         "user interrupt",
		})
		return

	case protocol.EvStreamError:
		s.sendNotification("error", LegacyErrorParams{
			Message: msg.ErrorMsg,
		})
		s.finishTurn(ts, turnID, "failed", &TurnError{Message: msg.ErrorMsg})
		failed := LegacyTurnFailedParams{
			ConversationID: threadID,
			TurnID:         turnID,
		}
		failed.Error.Message = msg.ErrorMsg
		s.sendNotification("turn/failed", failed)
		return

	case protocol.EvTokenCount:
		s.sendNotification("turn/tokenCount", LegacyTokenCountParams{
			ConversationID: threadID,
			TurnID:         turnID,
			InputTokens:    msg.InputTokens,
			OutputTokens:   msg.OutputTokens,
		})
		return

	default:
		s.logger.Debug("unhandled legacy event in bridge", "type", msg.Type)
		return
	}
}

// ensureToolCallItem creates the toolCall item in the turn if absent.
// ensureToolCallItem 在轮次中创建尚不存在的 toolCall 项目。
func (s *Server) ensureToolCallItem(ts *threadState, turnID, itemID, tool, arguments string) *ToolCallItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	if it := findItem(turn, itemID); it != nil {
		return it.(*ToolCallItem)
	}
	item := &ToolCallItem{
		Type:      "toolCall",
		ID:        itemID,
		Tool:      tool,
		Arguments: arguments,
		Output:    nil,
		Status:    "inProgress",
	}
	turn.Items = append(turn.Items, item)
	return item
}

// completeToolCallItem fills the toolCall item's completion fields.
// completeToolCallItem 填充 toolCall 项目的完成字段。
func (s *Server) completeToolCallItem(ts *threadState, turnID, itemID, output, status string) *ToolCallItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	var item *ToolCallItem
	if it := findItem(turn, itemID); it != nil {
		item = it.(*ToolCallItem)
	} else {
		item = &ToolCallItem{Type: "toolCall", ID: itemID}
		turn.Items = append(turn.Items, item)
	}
	item.Output = &output
	item.Status = status
	return item
}
