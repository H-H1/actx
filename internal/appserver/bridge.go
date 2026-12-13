package appserver

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/H-H1/actx/internal/protocol"
)

// bridgeEvent converts an internal protocol.Event to the appropriate
// bridgeEvent 将内部 protocol.Event 转换为适当的 JSON-RPC 通知
// JSON-RPC notification(s) and sends them to the client.
// 并发送给客户端。
// Legacy (Electron-era) threads receive the v1 notification set instead
// 旧代（Electron 桌面端）线程收到 v1 通知集而不是 v2 通知集，
// of the v2 one; the two sets are mutually exclusive per thread.
// 两套通知按线程互斥。
func (s *Server) bridgeEvent(threadID string, ts *threadState, ev protocol.Event) {
	msg := ev.Msg
	if ts.legacy {
		s.bridgeLegacyEvent(threadID, ts, msg)
		return
	}

	turnID := ts.activeTurn

	switch msg.Type {

	case protocol.EvSessionConfigured:
		// Already handled during thread/start response.
		// 已在 thread/start 响应期间处理。
		return

	case protocol.EvTurnStarted:
		// Already notified in turn/start handler.
		// 已在 turn/start 处理程序中通知。
		return

	case protocol.EvAgentMessageDelta:
		if msg.Delta == "" {
			return
		}
		itemID := "msg-" + turnID
		s.ensureAgentMessageItem(ts, turnID, itemID)
		s.sendNotification("item/agentMessage/delta", ItemDeltaParams{
			ThreadID: threadID,
			TurnID:   turnID,
			ItemID:   itemID,
			Delta:    msg.Delta,
		})
		return

	case protocol.EvAgentMessage:
		if msg.Message == "" {
			return
		}
		itemID := "msg-" + turnID
		item := s.completeAgentMessageItem(ts, turnID, itemID, msg.Message)
		if item == nil {
			return
		}
		s.sendNotification("item/completed", ItemNotificationParams{
			Item:          item,
			ThreadID:      threadID,
			TurnID:        turnID,
			CompletedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvAgentReasoning:
		if msg.Message == "" {
			return
		}
		itemID := "reasoning-" + turnID
		item := s.completeReasoningItem(ts, turnID, itemID, msg.Message)
		if item == nil {
			return
		}
		s.sendNotification("item/completed", ItemNotificationParams{
			Item:          item,
			ThreadID:      threadID,
			TurnID:        turnID,
			CompletedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvReasoningDelta:
		// Stream reasoning deltas to the client so IDE/JSON-RPC clients
		// 向客户端流式推送推理增量，以便 IDE/JSON-RPC 客户端
		// can render the model's live thinking stream.
		// 能渲染模型实时的思考流。
		if msg.Delta == "" {
			return
		}
		itemID := "reasoning-" + turnID
		s.ensureReasoningItem(ts, turnID, itemID)
		s.sendNotification("item/reasoning/textDelta", ReasoningTextDeltaParams{
			ThreadID:     threadID,
			TurnID:       turnID,
			ItemID:       itemID,
			Delta:        msg.Delta,
			ContentIndex: 0,
		})
		return

	case protocol.EvExecCommandBegin:
		itemID := "cmd-" + msg.CallID
		// v2 carries the command as a single string, not an argv array.
		// v2 以单字符串携带命令，而不是 argv 数组。
		command := strings.Join(msg.Command, " ")
		item := s.ensureCommandItem(ts, turnID, itemID, command, msg.Cwd)
		if item == nil {
			return
		}
		s.sendNotification("item/started", ItemNotificationParams{
			Item:        item,
			ThreadID:    threadID,
			TurnID:      turnID,
			StartedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvExecCommandOutputDelta:
		if msg.OutputDelta == "" {
			return
		}
		s.sendNotification("item/commandExecution/outputDelta", ItemDeltaParams{
			ThreadID: threadID,
			TurnID:   turnID,
			ItemID:   "cmd-" + msg.CallID,
			Delta:    msg.OutputDelta,
		})
		return

	case protocol.EvExecCommandEnd:
		itemID := "cmd-" + msg.CallID
		exitCode := 0
		if msg.ExitCode != nil {
			exitCode = *msg.ExitCode
		}
		item := s.completeCommandItem(ts, turnID, itemID, exitCode, msg.DurationMs, msg.Output)
		if item == nil {
			return
		}
		s.sendNotification("item/completed", ItemNotificationParams{
			Item:          item,
			ThreadID:      threadID,
			TurnID:        turnID,
			CompletedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvExecApprovalRequest:
		// Send approval request as a server-initiated JSON-RPC request.
		// 作为服务器发起的 JSON-RPC 请求发送审批请求。
		s.sendExecApprovalRequest(threadID, msg.CallID, msg.Command, msg.Cwd)
		return

	case protocol.EvPatchApplyBegin:
		itemID := "patch-" + msg.CallID
		item := s.ensureFileChangeItem(ts, turnID, itemID)
		if item == nil {
			return
		}
		s.sendNotification("item/started", ItemNotificationParams{
			Item:        item,
			ThreadID:    threadID,
			TurnID:      turnID,
			StartedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvPatchApplyUpdated:
		itemID := "patch-" + msg.CallID
		item := s.completeFileChangeItem(ts, turnID, itemID)
		if item == nil {
			return
		}
		s.sendNotification("item/completed", ItemNotificationParams{
			Item:          item,
			ThreadID:      threadID,
			TurnID:        turnID,
			CompletedAtMs: time.Now().UnixMilli(),
		})
		return

	case protocol.EvPatchApplyEnd:
		return

	case protocol.EvPatchApprovalRequest:
		s.sendPatchApprovalRequest(threadID, msg.CallID, msg.PatchContent)
		return

	case protocol.EvTokenCount:
		// Surface per-turn token usage so clients can show context usage.
		// 透传每轮 token 用量，供客户端展示上下文占用。
		s.sendNotification("turn/tokenCount", map[string]any{
			"conversationId": threadID,
			"turnId":         turnID,
			"inputTokens":    msg.InputTokens,
			"outputTokens":   msg.OutputTokens,
		})
		return

	case protocol.EvTurnComplete:
		// Mark the active turn as completed and emit turn/completed with
		// 将活动轮次标记为已完成，并发送含完整 turn 对象的
		// the full turn object, then flip the thread back to idle.
		// turn/completed 通知，随后把线程切回 idle。
		completed := s.finishTurn(ts, turnID, "completed", nil)
		s.sendNotification("turn/completed", TurnCompletedParams{
			ThreadID: threadID,
			Turn:     completed,
		})
		s.sendNotification("thread/status/changed", ThreadStatusChangedParams{
			ThreadID: threadID,
			Status:   ThreadStatus{Type: "idle"},
		})
		return

	case protocol.EvTurnAborted:
		aborted := s.finishTurn(ts, turnID, "interrupted", nil)
		s.sendNotification("turn/completed", TurnCompletedParams{
			ThreadID: threadID,
			Turn:     aborted,
		})
		s.sendNotification("thread/status/changed", ThreadStatusChangedParams{
			ThreadID: threadID,
			Status:   ThreadStatus{Type: "idle"},
		})
		return

	case protocol.EvStreamError:
		// Emit the error notification, then complete the failed turn.
		// 先发出错误通知，然后完成失败的轮次。
		s.sendNotification("error", ErrorNotificationParams{
			Error: ErrorNotificationError{
				Message: msg.ErrorMsg,
			},
			WillRetry: false,
			ThreadID:  threadID,
			TurnID:    turnID,
		})
		failed := s.finishTurn(ts, turnID, "failed", &TurnError{Message: msg.ErrorMsg})
		s.sendNotification("turn/completed", TurnCompletedParams{
			ThreadID: threadID,
			Turn:     failed,
		})
		s.sendNotification("thread/status/changed", ThreadStatusChangedParams{
			ThreadID: threadID,
			Status:   ThreadStatus{Type: "idle"},
		})
		return

	case protocol.EvShutdownComplete:
		return

	default:
		s.logger.Debug("unhandled event in bridge", "type", msg.Type)
		return
	}
}

// findTurn returns a pointer to the turn with the given id, or nil.
// findTurn 返回具有给定 id 的轮次指针，找不到时返回 nil。
// The caller must hold s.mu.
// 调用方必须持有 s.mu。
func findTurn(ts *threadState, turnID string) *Turn {
	for i := range ts.turns {
		if ts.turns[i].ID == turnID {
			return &ts.turns[i]
		}
	}
	return nil
}

// findItem returns the stored item with the given id inside the turn.
// findItem 返回轮次内具有给定 id 的已存储项目。
// The caller must hold s.mu.
// 调用方必须持有 s.mu。
func findItem(turn *Turn, itemID string) any {
	for _, it := range turn.Items {
		switch item := it.(type) {
		case *AgentMessageItem:
			if item.ID == itemID {
				return item
			}
		case *ReasoningItem:
			if item.ID == itemID {
				return item
			}
		case *CommandExecutionItem:
			if item.ID == itemID {
				return item
			}
		case *FileChangeItem:
			if item.ID == itemID {
				return item
			}
		case *ToolCallItem:
			if item.ID == itemID {
				return item
			}
		}
	}
	return nil
}

// ensureAgentMessageItem creates the agentMessage item in the turn if absent.
// ensureAgentMessageItem 在轮次中创建尚不存在的 agentMessage 项目。
func (s *Server) ensureAgentMessageItem(ts *threadState, turnID, itemID string) *AgentMessageItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	if it := findItem(turn, itemID); it != nil {
		return it.(*AgentMessageItem)
	}
	item := &AgentMessageItem{Type: "agentMessage", ID: itemID}
	turn.Items = append(turn.Items, item)
	return item
}

// completeAgentMessageItem ensures the agentMessage item and fills its text.
// completeAgentMessageItem 确保 agentMessage 项目存在并填充其文本。
func (s *Server) completeAgentMessageItem(ts *threadState, turnID, itemID, text string) *AgentMessageItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	var item *AgentMessageItem
	if it := findItem(turn, itemID); it != nil {
		item = it.(*AgentMessageItem)
	} else {
		item = &AgentMessageItem{Type: "agentMessage", ID: itemID}
		turn.Items = append(turn.Items, item)
	}
	item.Text = text
	return item
}

// ensureReasoningItem creates the reasoning item in the turn if absent.
// ensureReasoningItem 在轮次中创建尚不存在的 reasoning 项目。
func (s *Server) ensureReasoningItem(ts *threadState, turnID, itemID string) *ReasoningItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	if it := findItem(turn, itemID); it != nil {
		return it.(*ReasoningItem)
	}
	item := &ReasoningItem{Type: "reasoning", ID: itemID, Summary: []string{}, Content: []string{}}
	turn.Items = append(turn.Items, item)
	return item
}

// completeReasoningItem ensures the reasoning item and fills summary/content.
// completeReasoningItem 确保 reasoning 项目存在并填充 summary 与 content。
func (s *Server) completeReasoningItem(ts *threadState, turnID, itemID, text string) *ReasoningItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	var item *ReasoningItem
	if it := findItem(turn, itemID); it != nil {
		item = it.(*ReasoningItem)
	} else {
		item = &ReasoningItem{Type: "reasoning", ID: itemID}
		turn.Items = append(turn.Items, item)
	}
	item.Summary = []string{text}
	item.Content = []string{text}
	return item
}

// ensureCommandItem creates the commandExecution item in the turn if absent,
// ensureCommandItem 在轮次中创建尚不存在的 commandExecution 项目，
// with its in-progress fields (nulls for output/exit/duration).
// 填充进行中字段（output/exit/duration 为 null）。
func (s *Server) ensureCommandItem(ts *threadState, turnID, itemID, command, cwd string) *CommandExecutionItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	if it := findItem(turn, itemID); it != nil {
		return it.(*CommandExecutionItem)
	}
	item := &CommandExecutionItem{
		Type:           "commandExecution",
		ID:             itemID,
		Command:        command,
		Cwd:            cwd,
		Source:         "codex_cli",
		Status:         "inProgress",
		CommandActions: []json.RawMessage{},
	}
	turn.Items = append(turn.Items, item)
	return item
}

// completeCommandItem fills the commandExecution item's completion fields.
// completeCommandItem 填充 commandExecution 项目的完成字段。
func (s *Server) completeCommandItem(ts *threadState, turnID, itemID string, exitCode int, durationMs *int64, output string) *CommandExecutionItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	var item *CommandExecutionItem
	if it := findItem(turn, itemID); it != nil {
		item = it.(*CommandExecutionItem)
	} else {
		item = &CommandExecutionItem{Type: "commandExecution", ID: itemID}
		turn.Items = append(turn.Items, item)
	}
	status := "completed"
	if exitCode != 0 {
		status = "failed"
	}
	item.Status = status
	item.AggregatedOutput = &output
	item.ExitCode = &exitCode
	item.DurationMs = durationMs
	return item
}

// ensureFileChangeItem creates the fileChange item in the turn if absent.
// ensureFileChangeItem 在轮次中创建尚不存在的 fileChange 项目。
func (s *Server) ensureFileChangeItem(ts *threadState, turnID, itemID string) *FileChangeItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	if it := findItem(turn, itemID); it != nil {
		return it.(*FileChangeItem)
	}
	item := &FileChangeItem{
		Type:    "fileChange",
		ID:      itemID,
		Changes: []FileChangeEntry{},
		Status:  "inProgress",
	}
	turn.Items = append(turn.Items, item)
	return item
}

// completeFileChangeItem marks the fileChange item completed.
// completeFileChangeItem 将 fileChange 项目标记为完成。
func (s *Server) completeFileChangeItem(ts *threadState, turnID, itemID string) *FileChangeItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := findTurn(ts, turnID)
	if turn == nil {
		return nil
	}
	var item *FileChangeItem
	if it := findItem(turn, itemID); it != nil {
		item = it.(*FileChangeItem)
	} else {
		item = &FileChangeItem{Type: "fileChange", ID: itemID, Changes: []FileChangeEntry{}}
		turn.Items = append(turn.Items, item)
	}
	item.Status = "completed"
	return item
}

// finishTurn marks the turn finished (completed/interrupted/failed), fills
// finishTurn 将轮次标记为结束（completed/interrupted/failed），
// its completion timing, clears the active turn, and returns a snapshot.
// 填充完成时间、清除活动轮次并返回快照。
func (s *Server) finishTurn(ts *threadState, turnID, status string, terr *TurnError) Turn {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out Turn
	for i := range ts.turns {
		if ts.turns[i].ID == turnID {
			ts.turns[i].Status = status
			ts.turns[i].Error = terr
			now := time.Now().Unix()
			ts.turns[i].CompletedAt = &now
			if ts.turns[i].StartedAt != nil {
				d := (now - *ts.turns[i].StartedAt) * 1000
				ts.turns[i].DurationMs = &d
			}
			out = ts.turns[i]
		}
	}
	if ts.activeTurn == turnID {
		ts.activeTurn = ""
	}
	ts.updatedAt = time.Now().Unix()
	return out
}

// sendExecApprovalRequest sends a server-initiated JSON-RPC request for
// sendExecApprovalRequest 以 v1 兼容方法名 execCommandApproval 发送
// command execution approval (v1-compatible method name "execCommandApproval").
// 服务器发起的命令执行审批请求。
func (s *Server) sendExecApprovalRequest(threadID, callID string, command []string, cwd string) {
	s.mu.Lock()
	s.nextRequestID++
	reqID := s.nextRequestID
	if s.pendingApprovals == nil {
		s.pendingApprovals = make(map[int64]*pendingApproval)
	}
	s.pendingApprovals[reqID] = &pendingApproval{
		threadID: threadID,
		callID:   callID,
		kind:     "exec",
	}
	s.mu.Unlock()

	params := ExecApprovalParams{
		ConversationID: threadID,
		CallID:         callID,
		ApprovalID:     nil, // marshals as JSON null
		// marshals 为 JSON null
		Command:   command,
		Cwd:       cwd,
		Reason:    nil,
		ParsedCmd: []json.RawMessage{},
	}

	s.send(JSONRPCRequest{
		ID:     json.RawMessage(strconv.FormatInt(reqID, 10)),
		Method: "execCommandApproval",
		Params: mustMarshal(params),
	})
}

// sendPatchApprovalRequest sends a server-initiated JSON-RPC request for
// sendPatchApprovalRequest 以 v1 兼容方法名 applyPatchApproval 发送
// patch application approval (v1-compatible method name "applyPatchApproval").
// 服务器发起的补丁应用审批请求。
func (s *Server) sendPatchApprovalRequest(threadID, callID string, patchContent string) {
	s.mu.Lock()
	s.nextRequestID++
	reqID := s.nextRequestID
	if s.pendingApprovals == nil {
		s.pendingApprovals = make(map[int64]*pendingApproval)
	}
	s.pendingApprovals[reqID] = &pendingApproval{
		threadID: threadID,
		callID:   callID,
		kind:     "patch",
	}
	s.mu.Unlock()

	// The agent exposes no structured per-file change info, so the whole
	// 代理不提供结构化的逐文件变更信息，因此整份补丁文本
	// patch text is carried as a single diff under an empty path key.
	// 以空路径键下的单个 diff 形式携带。
	params := PatchApprovalParams{
		ConversationID: threadID,
		CallID:         callID,
		FileChanges: map[string]PatchFileChange{
			"": {ChangeKind: "add", Diff: patchContent},
		},
		GrantRoot: nil,
		Reason:    nil,
	}

	s.send(JSONRPCRequest{
		ID:     json.RawMessage(strconv.FormatInt(reqID, 10)),
		Method: "applyPatchApproval",
		Params: mustMarshal(params),
	})
}
