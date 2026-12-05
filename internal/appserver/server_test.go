package appserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/H-H1/actx/internal/config"
)

// tempDirJSON returns a temp dir path safe to embed in JSON strings
// tempDirJSON 返回可安全嵌入 JSON 字符串的临时目录路径
// (backslashes converted to forward slashes).
// （反斜杠转换为正斜杠）。
func tempDirJSON(t *testing.T) string {
	t.Helper()
	return filepath.ToSlash(t.TempDir())
}

// newTestServer creates a Server with a pipe-based scanner for testing.
// newTestServer 创建一个使用管道扫描器的测试用服务器。
func newTestServer(cfg *config.Config, stdin io.Reader, stdout io.Writer) *Server {
	return &Server{
		scanner:          bufio.NewScanner(stdin),
		writer:           stdout,
		cfg:              cfg,
		threads:          make(map[string]*threadState),
		pendingApprovals: make(map[int64]*pendingApproval),
		initialized:      true,
	}
}

// newInitTestServer creates an initialized Server writing to stdout.
// newInitTestServer 创建一个已初始化、写入 stdout 的测试用服务器。
func newInitTestServer(cfg *config.Config, stdout io.Writer) *Server {
	return &Server{
		writer:           stdout,
		cfg:              cfg,
		threads:          make(map[string]*threadState),
		pendingApprovals: make(map[int64]*pendingApproval),
		initialized:      true,
	}
}

// parseResponses parses newline-delimited JSON-RPC output into responses,
// parseResponses 将换行分隔的 JSON-RPC 输出解析为响应，
// skipping notification lines (method present, no id).
// 跳过通知行（有 method、无 id）。
func parseResponses(t *testing.T, output string) []JSONRPCResponse {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	responses := make([]JSONRPCResponse, 0, len(lines))
	for i, line := range lines {
		var head struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			t.Fatalf("line %d: unmarshal response head: %v (line: %s)", i, err, line)
		}
		if head.Method != "" {
			continue // notification or server request, not a response
			// 通知或服务器请求，不是响应
		}
		var resp JSONRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d: unmarshal response: %v (line: %s)", i, err, line)
		}
		responses = append(responses, resp)
	}
	return responses
}

// parseNotifications parses newline-delimited JSON-RPC output into
// parseNotifications 将换行分隔的 JSON-RPC 输出解析为通知，
// notifications, skipping response lines (id present, no method).
// 跳过响应行（有 id、无 method）。
func parseNotifications(t *testing.T, output string) []JSONRPCNotification {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	notifications := make([]JSONRPCNotification, 0, len(lines))
	for i, line := range lines {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("line %d: unmarshal notification: %v (line: %s)", i, err, line)
		}
		if msg.Method != "" && (len(msg.ID) == 0 || string(msg.ID) == "null") {
			notifications = append(notifications, JSONRPCNotification{
				Method: msg.Method,
				Params: msg.Params,
			})
		}
	}
	return notifications
}

// notificationByMethod returns the first notification with the method.
// notificationByMethod 返回第一个具有指定方法的通知。
func notificationByMethod(t *testing.T, notifs []JSONRPCNotification, method string) *JSONRPCNotification {
	for i := range notifs {
		if notifs[i].Method == method {
			return &notifs[i]
		}
	}
	t.Fatalf("expected notification %q, got methods %v", method, notificationMethods(notifs))
	return nil
}

// notificationMethods lists all notification methods seen.
// notificationMethods 列出出现的所有通知方法名。
func notificationMethods(notifs []JSONRPCNotification) []string {
	methods := make([]string, 0, len(notifs))
	for _, n := range notifs {
		methods = append(methods, n.Method)
	}
	return methods
}

// --- Protocol type tests ---
// --- 协议类型测试 ---

// TestProtocolTypes verifies that the JSON-RPC request marshals without the
// TestProtocolTypes 验证 JSON-RPC 请求序列化时不带 "jsonrpc" 头。
// "jsonrpc" header (v2 wire format).
func TestProtocolTypes(t *testing.T) {
	req := JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "initialize",
		Params:  json.RawMessage(`{"clientInfo":{"name":"test","version":"0.1"}}`),
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["method"] != "initialize" {
		t.Errorf("expected method 'initialize', got %v", parsed["method"])
	}
	if _, ok := parsed["jsonrpc"]; ok {
		t.Errorf("expected no 'jsonrpc' header in v2 wire format, got %v", parsed["jsonrpc"])
	}
}

// TestNewResponse verifies response creation.
// TestNewResponse 验证响应创建。
func TestNewResponse(t *testing.T) {
	id := json.RawMessage(`1`)
	resp := newResponse(id, map[string]any{"status": "ok"})

	if string(resp.ID) != `1` {
		t.Errorf("expected id '1', got %s", resp.ID)
	}
	if resp.Error != nil {
		t.Errorf("expected no error, got %v", resp.Error)
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if result["status"] != "ok" {
		t.Errorf("expected status 'ok', got %v", result["status"])
	}
}

// TestNewResponseNullResult verifies that a nil result marshals as JSON null.
// TestNewResponseNullResult 验证 nil 结果序列化为 JSON null。
func TestNewResponseNullResult(t *testing.T) {
	id := json.RawMessage(`7`)
	resp := newResponse(id, nil)
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(data) != `{"id":7,"result":null}` {
		t.Errorf("expected null-result response line, got %s", data)
	}
	if strings.Contains(string(data), "jsonrpc") {
		t.Errorf("expected no jsonrpc header, got %s", data)
	}
}

// TestNewErrorResponse verifies error response creation.
// TestNewErrorResponse 验证错误响应创建。
func TestNewErrorResponse(t *testing.T) {
	id := json.RawMessage(`2`)
	resp := newErrorResponse(id, ErrCodeMethodNotFound, "method not found: foo")

	if resp.Error == nil {
		t.Fatal("expected error, got nil")
	}
	if resp.Error.Code != ErrCodeMethodNotFound {
		t.Errorf("expected code %d, got %d", ErrCodeMethodNotFound, resp.Error.Code)
	}
	if resp.Error.Message != "method not found: foo" {
		t.Errorf("expected message 'method not found: foo', got %s", resp.Error.Message)
	}
}

// TestNewNotification verifies notification creation.
// TestNewNotification 验证通知创建。
func TestNewNotification(t *testing.T) {
	notif := newNotification("turn/started", map[string]any{"threadId": "abc"})

	if notif.Method != "turn/started" {
		t.Errorf("expected method 'turn/started', got %s", notif.Method)
	}

	var params map[string]any
	if err := json.Unmarshal(notif.Params, &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params["threadId"] != "abc" {
		t.Errorf("expected threadId 'abc', got %v", params["threadId"])
	}

	data, _ := json.Marshal(notif)
	if strings.Contains(string(data), "jsonrpc") {
		t.Errorf("expected no jsonrpc header, got %s", data)
	}
}

// TestInitializeResponse verifies the InitializeResponse type marshals to
// TestInitializeResponse 验证 InitializeResponse 序列化为
// the v2 JSON shape with the "codexHome" key.
// 带 "codexHome" 键的 v2 JSON 形状。
func TestInitializeResponse(t *testing.T) {
	resp := InitializeResponse{
		UserAgent:      "actx/0.1.0 (windows; windows) harbor; 1.0.0",
		ACTXHome:       "/home/user/.ACTX",
		PlatformFamily: "windows",
		PlatformOS:     "windows",
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	required := []string{"userAgent", "codexHome", "platformFamily", "platformOs"}
	for _, key := range required {
		if _, ok := parsed[key]; !ok {
			t.Errorf("missing field %s in response", key)
		}
	}
	if _, ok := parsed["ACTXHome"]; ok {
		t.Errorf("legacy ACTXHome key must not be emitted; got %v", parsed["ACTXHome"])
	}
	if parsed["codexHome"] != "/home/user/.ACTX" {
		t.Errorf("expected codexHome '/home/user/.ACTX', got %v", parsed["codexHome"])
	}
}

// TestThreadMarshalShape verifies the v2 Thread wire shape: constant
// TestThreadMarshalShape 验证 v2 Thread 线形状：常量字段、
// fields, nulls, and empty turns list.
// null 字段与空轮次列表。
func TestThreadMarshalShape(t *testing.T) {
	thread := Thread{ID: "thread-1", Cwd: "/project", Source: "codex_cli", CliVersion: "0.1.0"}
	data, err := json.Marshal(thread)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["source"] != "codex_cli" {
		t.Errorf("expected source 'codex_cli', got %v", parsed["source"])
	}
	if parsed["cliVersion"] != "0.1.0" {
		t.Errorf("expected cliVersion '0.1.0', got %v", parsed["cliVersion"])
	}
	if parsed["ephemeral"] != false {
		t.Errorf("expected ephemeral false, got %v", parsed["ephemeral"])
	}
	for _, key := range []string{"forkedFromId", "parentThreadId", "threadSource", "agentNickname", "agentRole", "gitInfo", "name", "path"} {
		if parsed[key] != nil {
			t.Errorf("expected %s to be JSON null, got %v", key, parsed[key])
		}
	}
}

// TestTurnMarshalShape verifies the v2 Turn wire shape.
// TestTurnMarshalShape 验证 v2 Turn 线形状。
func TestTurnMarshalShape(t *testing.T) {
	turn := Turn{ID: "turn-1", Status: "inProgress", ItemsView: "full"}
	data, err := json.Marshal(turn)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["itemsView"] != "full" {
		t.Errorf("expected itemsView 'full', got %v", parsed["itemsView"])
	}
	for _, key := range []string{"error", "startedAt", "completedAt", "durationMs"} {
		if parsed[key] != nil {
			t.Errorf("expected %s to be JSON null, got %v", key, parsed[key])
		}
	}
}

// TestCommandExecutionItemShape verifies nullable v2 command item fields.
// TestCommandExecutionItemShape 验证 v2 命令项目的可空字段。
func TestCommandExecutionItemShape(t *testing.T) {
	item := CommandExecutionItem{
		Type:           "commandExecution",
		ID:             "cmd-1",
		Command:        "ls -la",
		Cwd:            "/project",
		Source:         "codex_cli",
		Status:         "inProgress",
		CommandActions: []json.RawMessage{},
	}
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["command"] != "ls -la" {
		t.Errorf("expected command to be a single string, got %v", parsed["command"])
	}
	for _, key := range []string{"processId", "aggregatedOutput", "exitCode", "durationMs"} {
		if parsed[key] != nil {
			t.Errorf("expected %s to be JSON null, got %v", key, parsed[key])
		}
	}
	if _, ok := parsed["commandActions"].([]any); !ok {
		t.Errorf("expected commandActions to be an array, got %v", parsed["commandActions"])
	}
}

// TestUserMessageItemShape verifies the userMessage item wire shape.
// TestUserMessageItemShape 验证 userMessage 项目的线形状。
func TestUserMessageItemShape(t *testing.T) {
	item := UserMessageItem{
		Type: "userMessage",
		ID:   "user-turn-1",
		Content: []UserInput{
			{Type: "text", Text: "hello"},
			{Type: "image", Text: ""},
		},
	}
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["clientId"] != nil {
		t.Errorf("expected clientId null, got %v", parsed["clientId"])
	}
	content, ok := parsed["content"].([]any)
	if !ok || len(content) != 2 {
		t.Fatalf("expected content array with 2 entries, got %v", parsed["content"])
	}
}

// TestThreadListResponse verifies thread/list response shape.
// TestThreadListResponse 验证 thread/list 响应形状。
func TestThreadListResponse(t *testing.T) {
	resp := ThreadListResponse{
		Data: []Thread{
			{ID: "thread-1", Cwd: "/project"},
		},
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	dataArr, ok := parsed["data"].([]any)
	if !ok {
		t.Fatal("expected data to be an array")
	}
	if len(dataArr) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(dataArr))
	}

	thread := dataArr[0].(map[string]any)
	if thread["id"] != "thread-1" {
		t.Errorf("expected id 'thread-1', got %v", thread["id"])
	}
}

// TestModelListResponse verifies model/list response shape.
// TestModelListResponse 验证 model/list 响应形状。
func TestModelListResponse(t *testing.T) {
	resp := ModelListResponse{
		Data: []ModelInfo{
			{
				ID:          "gpt-5.2",
				Model:       "gpt-5.2",
				DisplayName: "GPT-5.2",
				IsDefault:   true,
				SupportedReasoningEfforts: []ReasoningEffortOption{
					{ReasoningEffort: "low"},
					{ReasoningEffort: "medium"},
					{ReasoningEffort: "high"},
				},
				DefaultReasoningEffort: "medium",
			},
		},
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	dataArr, ok := parsed["data"].([]any)
	if !ok {
		t.Fatal("expected data to be an array")
	}
	if len(dataArr) != 1 {
		t.Fatalf("expected 1 model, got %d", len(dataArr))
	}

	model := dataArr[0].(map[string]any)
	if model["id"] != "gpt-5.2" {
		t.Errorf("expected id 'gpt-5.2', got %v", model["id"])
	}
	if model["isDefault"] != true {
		t.Errorf("expected isDefault true, got %v", model["isDefault"])
	}
}

// TestAccountReadResponse verifies account/read response shape.
// TestAccountReadResponse 验证 account/read 响应形状。
func TestAccountReadResponse(t *testing.T) {
	resp := AccountReadResponse{
		Account: &AccountInfo{
			Type:  "api_key",
			Email: "user@example.com",
		},
		RequiresOpenaiAuth: false,
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["requiresOpenaiAuth"] != false {
		t.Errorf("expected requiresOpenaiAuth false, got %v", parsed["requiresOpenaiAuth"])
	}

	account, ok := parsed["account"].(map[string]any)
	if !ok {
		t.Fatal("expected account to be an object")
	}
	if account["type"] != "api_key" {
		t.Errorf("expected type 'api_key', got %v", account["type"])
	}
}

// TestTurnStartParams verifies turn/start params parsing.
// TestTurnStartParams 验证 turn/start 参数解析。
func TestTurnStartParams(t *testing.T) {
	jsonStr := `{
		"threadId": "thread-123",
		"clientUserMessageId": "msg-abc",
		"input": [{"type": "text", "text": "Hello"}, {"type": "image", "imageUrl": "x"}],
		"cwd": "/project",
		"model": "gpt-5.2",
		"effort": "medium",
		"approvalPolicy": "onRequest",
		"sandboxPolicy": {"type": "workspaceWrite", "writableRoots": ["/project"], "networkAccess": true}
	}`

	var p TurnStartParams
	if err := json.Unmarshal([]byte(jsonStr), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if p.ThreadID != "thread-123" {
		t.Errorf("expected threadId 'thread-123', got %s", p.ThreadID)
	}
	if p.ClientUserMessageID != "msg-abc" {
		t.Errorf("expected clientUserMessageId 'msg-abc', got %s", p.ClientUserMessageID)
	}
	if len(p.Input) != 2 {
		t.Fatalf("expected 2 input, got %d", len(p.Input))
	}
	if p.Input[0].Text != "Hello" {
		t.Errorf("expected text 'Hello', got %s", p.Input[0].Text)
	}
	if p.Cwd != "/project" {
		t.Errorf("expected cwd '/project', got %s", p.Cwd)
	}
	if p.Effort != "medium" {
		t.Errorf("expected effort 'medium', got %s", p.Effort)
	}
}

// TestThreadStartParams verifies thread/start params parsing, including the
// TestThreadStartParams 验证 thread/start 参数解析，
// instruction overrides introduced in v2.
// 包括 v2 引入的指令覆盖字段。
func TestThreadStartParams(t *testing.T) {
	jsonStr := `{
		"cwd": "/srv/project",
		"model": "gpt-5.2",
		"approvalPolicy": "onRequest",
		"sandbox": "workspaceWrite",
		"serviceName": "ACTXharbor",
		"baseInstructions": "be terse",
		"developerInstructions": "and safe"
	}`

	var p ThreadStartParams
	if err := json.Unmarshal([]byte(jsonStr), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if p.Cwd != "/srv/project" {
		t.Errorf("expected cwd '/srv/project', got %s", p.Cwd)
	}
	if p.Model != "gpt-5.2" {
		t.Errorf("expected model 'gpt-5.2', got %s", p.Model)
	}
	if p.ServiceName != "ACTXharbor" {
		t.Errorf("expected serviceName 'ACTXharbor', got %s", p.ServiceName)
	}
	if p.BaseInstructions != "be terse" {
		t.Errorf("expected baseInstructions 'be terse', got %s", p.BaseInstructions)
	}
	if p.DeveloperInstructions != "and safe" {
		t.Errorf("expected developerInstructions 'and safe', got %s", p.DeveloperInstructions)
	}
}

// TestReasoningTextDeltaParams verifies the reasoning textDelta shape.
// TestReasoningTextDeltaParams 验证推理 textDelta 形状。
func TestReasoningTextDeltaParams(t *testing.T) {
	params := ReasoningTextDeltaParams{
		ThreadID:     "thread-1",
		TurnID:       "turn-1",
		ItemID:       "reasoning-turn-1",
		Delta:        "thinking...",
		ContentIndex: 0,
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["contentIndex"] != float64(0) {
		t.Errorf("expected contentIndex 0, got %v", parsed["contentIndex"])
	}
	if parsed["delta"] != "thinking..." {
		t.Errorf("expected delta, got %v", parsed["delta"])
	}
}

// TestExecApprovalParams verifies the v1-compatible exec approval shape.
// TestExecApprovalParams 验证 v1 兼容的执行审批形状。
func TestExecApprovalParams(t *testing.T) {
	params := ExecApprovalParams{
		ConversationID: "thread-1",
		CallID:         "call-123",
		Command:        []string{"ls", "-la"},
		Cwd:            "/project",
		ParsedCmd:      []json.RawMessage{},
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["conversationId"] != "thread-1" {
		t.Errorf("expected conversationId 'thread-1', got %v", parsed["conversationId"])
	}
	if parsed["callId"] != "call-123" {
		t.Errorf("expected callId 'call-123', got %v", parsed["callId"])
	}
	if parsed["approvalId"] != nil {
		t.Errorf("expected approvalId null, got %v", parsed["approvalId"])
	}
	if parsed["reason"] != nil {
		t.Errorf("expected reason null, got %v", parsed["reason"])
	}
	cmd, ok := parsed["command"].([]any)
	if !ok {
		t.Fatal("expected command to be an array")
	}
	if len(cmd) != 2 || cmd[0] != "ls" {
		t.Errorf("expected command argv [ls -la], got %v", parsed["command"])
	}
	if _, ok := parsed["parsedCmd"].([]any); !ok {
		t.Errorf("expected parsedCmd to be an array, got %v", parsed["parsedCmd"])
	}
}

// TestPatchApprovalParams verifies the v1-compatible patch approval shape.
// TestPatchApprovalParams 验证 v1 兼容的补丁审批形状。
func TestPatchApprovalParams(t *testing.T) {
	params := PatchApprovalParams{
		ConversationID: "thread-1",
		CallID:         "call-123",
		FileChanges: map[string]PatchFileChange{
			"": {ChangeKind: "add", Diff: "*** patch"},
		},
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["conversationId"] != "thread-1" {
		t.Errorf("expected conversationId 'thread-1', got %v", parsed["conversationId"])
	}
	if parsed["grantRoot"] != nil {
		t.Errorf("expected grantRoot null, got %v", parsed["grantRoot"])
	}
	if parsed["reason"] != nil {
		t.Errorf("expected reason null, got %v", parsed["reason"])
	}
	changes, ok := parsed["fileChanges"].(map[string]any)
	if !ok {
		t.Fatalf("expected fileChanges map, got %v", parsed["fileChanges"])
	}
	entry, ok := changes[""].(map[string]any)
	if !ok {
		t.Fatalf("expected fileChanges entry, got %v", changes)
	}
	if entry["changeKind"] != "add" {
		t.Errorf("expected changeKind 'add', got %v", entry["changeKind"])
	}
	if entry["diff"] != "*** patch" {
		t.Errorf("expected diff '*** patch', got %v", entry["diff"])
	}
}

// --- Server handler tests ---
// --- 服务器处理程序测试 ---

// TestServerHandleLine tests the JSON-RPC dispatch with a real pipe.
// TestServerHandleLine 使用真实管道测试 JSON-RPC 分发。
func TestServerHandleLine(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := &Server{
		writer:  &stdout,
		cfg:     cfg,
		threads: make(map[string]*threadState),
	}

	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"test","version":"0.1"}}}`
	server.handleLine(context.Background(), []byte(initReq))

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 response line, got %d", len(lines))
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal([]byte(lines[0]), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	var initResp InitializeResponse
	if err := json.Unmarshal(resp.Result, &initResp); err != nil {
		t.Fatalf("unmarshal init response: %v", err)
	}

	// userAgent follows "actx/0.1.0 (family; goos) name; version".
	// userAgent 遵循 "actx/0.1.0 (family; goos) name; version" 样式。
	if !strings.HasPrefix(initResp.UserAgent, "actx/0.1.0 (") {
		t.Errorf("expected userAgent to start with 'actx/0.1.0 (', got %s", initResp.UserAgent)
	}
	if !strings.Contains(initResp.UserAgent, "test; 0.1") {
		t.Errorf("expected userAgent to embed client info, got %s", initResp.UserAgent)
	}
	if initResp.ACTXHome != "/tmp/test-ACTX" {
		t.Errorf("expected codexHome '/tmp/test-ACTX', got %s", initResp.ACTXHome)
	}
}

// TestInitializeGate verifies the initialize gating rules: requests before
// TestInitializeGate 验证 initialize 门控规则：initialize 之前的请求、
// initialize and duplicate initialize are both rejected with -32000.
// 以及重复 initialize 都以 -32000 拒绝。
func TestInitializeGate(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := &Server{
		writer:  &stdout,
		cfg:     cfg,
		threads: make(map[string]*threadState),
	}
	ctx := context.Background()

	// Request before initialize is rejected.
	// initialize 之前的请求被拒绝。
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"model/list","params":{}}`))

	// Initialize once.
	// 初始化一次。
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"clientInfo":{"name":"t","version":"1"}}}`))

	// Duplicate initialize is rejected.
	// 重复 initialize 被拒绝。
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"clientInfo":{"name":"t","version":"1"}}}`))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(responses))
	}

	if responses[0].Error == nil || responses[0].Error.Code != ErrCodeGate {
		t.Errorf("expected -32000 Not initialized, got %v", responses[0].Error)
	} else if responses[0].Error.Message != "Not initialized" {
		t.Errorf("expected 'Not initialized', got %s", responses[0].Error.Message)
	}

	if responses[1].Error != nil {
		t.Errorf("expected initialize to succeed, got %v", responses[1].Error)
	}

	if responses[2].Error == nil || responses[2].Error.Code != ErrCodeGate {
		t.Errorf("expected -32000 Already initialized, got %v", responses[2].Error)
	} else if responses[2].Error.Message != "Already initialized" {
		t.Errorf("expected 'Already initialized', got %s", responses[2].Error.Message)
	}
}

// TestServerModelList tests the model/list handler.
// TestServerModelList 测试 model/list 处理程序。
func TestServerModelList(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":2,"method":"model/list","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var modelResp ModelListResponse
	if err := json.Unmarshal(responses[0].Result, &modelResp); err != nil {
		t.Fatalf("unmarshal model response: %v", err)
	}

	if len(modelResp.Data) != 1 {
		t.Fatalf("expected 1 model, got %d", len(modelResp.Data))
	}

	if modelResp.Data[0].ID != "gpt-5.2" {
		t.Errorf("expected model id 'gpt-5.2', got %s", modelResp.Data[0].ID)
	}

	if !modelResp.Data[0].IsDefault {
		t.Error("expected model to be default")
	}
}

// TestServerThreadList tests the thread/list handler with an empty server.
// TestServerThreadList 使用空服务器测试 thread/list 处理程序。
func TestServerThreadList(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":3,"method":"thread/list","params":{"limit":100,"sourceKinds":["cli","appServer"]}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var threadResp ThreadListResponse
	if err := json.Unmarshal(responses[0].Result, &threadResp); err != nil {
		t.Fatalf("unmarshal thread response: %v", err)
	}

	if len(threadResp.Data) != 0 {
		t.Fatalf("expected 0 threads, got %d", len(threadResp.Data))
	}
}

// TestServerMethodNotFound tests the error response for unknown methods.
// TestServerMethodNotFound 测试未知方法的错误响应。
func TestServerMethodNotFound(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":4,"method":"unknown/method","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if resp.Error == nil {
		t.Fatal("expected error response")
	}
	if resp.Error.Code != ErrCodeMethodNotFound {
		t.Errorf("expected code %d, got %d", ErrCodeMethodNotFound, resp.Error.Code)
	}
}

// TestServerConfigRead tests the config/read handler.
// TestServerConfigRead 测试 config/read 处理程序。
func TestServerConfigRead(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp/test-ACTX",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":5,"method":"config/read","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var result map[string]any
	if err := json.Unmarshal(responses[0].Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}

	if result["model"] != "gpt-5.2" {
		t.Errorf("expected model 'gpt-5.2', got %v", result["model"])
	}
}

// TestServerAccountRead tests the account/read handler.
// TestServerAccountRead 测试 account/read 处理程序。
func TestServerAccountRead(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/nonexistent-path",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":6,"method":"account/read","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var result AccountReadResponse
	if err := json.Unmarshal(responses[0].Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}

	// Since /nonexistent-path has no auth.json, we expect requiresOpenaiAuth=true.
	// 由于 /nonexistent-path 没有 auth.json，预期 requiresOpenaiAuth=true。
	if !result.RequiresOpenaiAuth {
		t.Error("expected requiresOpenaiAuth to be true for nonexistent ACTX home")
	}
}

// --- Notification param tests ---
// --- 通知参数测试 ---

// TestItemDeltaParams verifies the streaming delta notification shape.
// TestItemDeltaParams 验证流式增量通知形状。
func TestItemDeltaParams(t *testing.T) {
	params := ItemDeltaParams{
		ThreadID: "thread-1",
		TurnID:   "turn-1",
		ItemID:   "msg-turn-1",
		Delta:    "Hello",
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["threadId"] != "thread-1" {
		t.Errorf("expected threadId 'thread-1', got %v", parsed["threadId"])
	}
	if parsed["itemId"] != "msg-turn-1" {
		t.Errorf("expected itemId 'msg-turn-1', got %v", parsed["itemId"])
	}
	if parsed["delta"] != "Hello" {
		t.Errorf("expected delta 'Hello', got %v", parsed["delta"])
	}
}

// TestTurnStartedParams verifies the turn/started notification shape.
// TestTurnStartedParams 验证 turn/started 通知形状。
func TestTurnStartedParams(t *testing.T) {
	params := TurnStartedParams{
		ThreadID: "thread-1",
		Turn:     Turn{ID: "turn-1", Status: "inProgress"},
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["threadId"] != "thread-1" {
		t.Errorf("expected threadId, got %v", parsed["threadId"])
	}

	turn, ok := parsed["turn"].(map[string]any)
	if !ok {
		t.Fatal("expected turn to be an object")
	}
	if turn["id"] != "turn-1" {
		t.Errorf("expected turn id 'turn-1', got %v", turn["id"])
	}
	if turn["status"] != "inProgress" {
		t.Errorf("expected status 'inProgress', got %v", turn["status"])
	}
}

// TestTurnCompletedParams verifies the turn/completed notification shape:
// TestTurnCompletedParams 验证 turn/completed 通知形状：
// only threadId and turn, with the full turn object.
// 仅 threadId 与 turn，且 turn 为完整对象。
func TestTurnCompletedParams(t *testing.T) {
	params := TurnCompletedParams{
		ThreadID: "thread-1",
		Turn:     Turn{ID: "turn-1", Status: "completed"},
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if _, ok := parsed["turnId"]; ok {
		t.Errorf("turn/completed must not carry a turnId field, got %s", data)
	}

	turn, ok := parsed["turn"].(map[string]any)
	if !ok {
		t.Fatal("expected turn to be an object")
	}
	if turn["id"] != "turn-1" {
		t.Errorf("expected turn id 'turn-1', got %v", turn["id"])
	}
	if turn["status"] != "completed" {
		t.Errorf("expected status 'completed', got %v", turn["status"])
	}
}

// TestThreadStartedParams verifies the thread/started notification shape:
// TestThreadStartedParams 验证 thread/started 通知形状：
// only the thread field.
// 仅 thread 一个字段。
func TestThreadStartedParams(t *testing.T) {
	params := ThreadStartedParams{
		Thread: Thread{ID: "thread-1", Cwd: "/project"},
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if _, ok := parsed["threadId"]; ok {
		t.Errorf("thread/started must not carry a threadId field, got %s", data)
	}

	thread, ok := parsed["thread"].(map[string]any)
	if !ok {
		t.Fatal("expected thread to be an object")
	}
	if thread["id"] != "thread-1" {
		t.Errorf("expected thread id 'thread-1', got %v", thread["id"])
	}
}

// TestErrorNotificationParams verifies the error notification shape.
// TestErrorNotificationParams 验证错误通知形状。
func TestErrorNotificationParams(t *testing.T) {
	params := ErrorNotificationParams{
		Error:     ErrorNotificationError{Message: "boom"},
		WillRetry: false,
		ThreadID:  "thread-1",
		TurnID:    "turn-1",
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	errObj, ok := parsed["error"].(map[string]any)
	if !ok {
		t.Fatal("expected error to be an object")
	}
	if errObj["message"] != "boom" {
		t.Errorf("expected message 'boom', got %v", errObj["message"])
	}
	if errObj["codexErrorInfo"] != nil {
		t.Errorf("expected codexErrorInfo null, got %v", errObj["codexErrorInfo"])
	}
	if errObj["additionalDetails"] != nil {
		t.Errorf("expected additionalDetails null, got %v", errObj["additionalDetails"])
	}
	if parsed["willRetry"] != false {
		t.Errorf("expected willRetry false, got %v", parsed["willRetry"])
	}
}

// --- Integration tests ---
// --- 集成测试 ---

// TestFullProtocolFlow simulates a full ACTXHarbor connection flow.
// TestFullProtocolFlow 模拟完整的 ACTXHarbor 连接流程。
func TestFullProtocolFlow(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/nonexistent-test-home",
		Cwd:           "/tmp",
	}

	var stdout bytes.Buffer
	server := &Server{
		writer:  &stdout,
		cfg:     cfg,
		threads: make(map[string]*threadState),
	}

	ctx := context.Background()

	// Step 1: Initialize
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"ACTXharbor","title":"ACTXHarbor","version":"0.1.0"},"capabilities":{"mcpServerOpenaiFormElicitation":true}}}`))

	// Step 2: initialized notification (no response expected)
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`))

	// Step 3: model/list
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"model/list","params":{"limit":100,"includeHidden":false}}`))

	// Step 4: account/read
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":3,"method":"account/read","params":{"refreshToken":false}}`))

	// Step 5: thread/list
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":4,"method":"thread/list","params":{"limit":100,"sortKey":"recency_at","sortDirection":"desc"}}`))

	// Step 6: config/read
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":5,"method":"config/read","params":{}}`))

	// Verify all responses were sent (initialized notification should not produce a response).
	// 验证所有响应已发送（initialized 通知不应产生响应）。
	responses := parseResponses(t, stdout.String())
	if len(responses) != 5 {
		t.Fatalf("expected 5 responses, got %d", len(responses))
	}

	// Verify each response has the right id.
	// 验证每个响应的 id 正确。
	for i, resp := range responses {
		expectedID := json.RawMessage(string(rune('1' + i)))
		if string(resp.ID) != string(expectedID) {
			t.Errorf("response %d: expected id %s, got %s", i, string(expectedID), string(resp.ID))
		}

		if resp.Error != nil {
			t.Errorf("response %d: unexpected error: %v", i, resp.Error)
		}
	}

	// Verify the v2 wire format: no "jsonrpc" header on any output line.
	// 验证 v2 线格式：任何输出行都不带 "jsonrpc" 头。
	for i, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if strings.Contains(line, "jsonrpc") {
			t.Errorf("line %d carries a jsonrpc header: %s", i, line)
		}
	}
}

// TestACTXHarborFullConnectionFlow simulates the exact sequence of requests
// TestACTXHarborFullConnectionFlow 模拟 ACTXHarbor 连接
// that ACTXHarbor sends when connecting to a ACTX app-server.
// 到 ACTX app-server 时发送的精确请求序列。
func TestACTXHarborFullConnectionFlow(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/nonexistent-test-home",
		Cwd:           "/tmp",
	}

	var stdout bytes.Buffer
	server := &Server{
		writer:  &stdout,
		cfg:     cfg,
		threads: make(map[string]*threadState),
	}

	ctx := context.Background()

	// 1. Initialize handshake (exactly what ACTXHarbor sends)
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"ACTXharbor","title":"ACTXHarbor","version":"0.1.0"},"capabilities":{"mcpServerOpenaiFormElicitation":true}}}`))

	// 2. initialized notification
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`))

	// 3. model/list
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"model/list","params":{"limit":100,"includeHidden":false}}`))

	// 4. account/read
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":3,"method":"account/read","params":{"refreshToken":false}}`))

	// 5. thread/list
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":4,"method":"thread/list","params":{"limit":100,"sortKey":"recency_at","sortDirection":"desc","modelProviders":[],"sourceKinds":["cli","vscode","exec","appServer"],"archived":false,"useStateDbOnly":false}}`))

	// 6. config/read
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":5,"method":"config/read","params":{}}`))

	// 7. account/rateLimits/read
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":6,"method":"account/rateLimits/read","params":{}}`))

	// 8. app/list
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":7,"method":"app/list","params":{}}`))

	// Verify responses
	responses := parseResponses(t, stdout.String())
	if len(responses) != 7 {
		t.Fatalf("expected 7 responses (initialized notification has no response), got %d", len(responses))
	}

	// Verify initialize response
	var initResp InitializeResponse
	if err := json.Unmarshal(responses[0].Result, &initResp); err != nil {
		t.Fatalf("unmarshal init response: %v", err)
	}
	if !strings.HasPrefix(initResp.UserAgent, "actx/0.1.0 (") {
		t.Errorf("expected userAgent to start with 'actx/0.1.0 (', got %s", initResp.UserAgent)
	}
	if !strings.Contains(initResp.UserAgent, "ACTXharbor; 0.1.0") {
		t.Errorf("expected userAgent to embed client info, got %s", initResp.UserAgent)
	}

	// Verify model/list response
	var modelResp ModelListResponse
	if err := json.Unmarshal(responses[1].Result, &modelResp); err != nil {
		t.Fatalf("unmarshal model response: %v", err)
	}
	if len(modelResp.Data) == 0 {
		t.Error("expected at least 1 model")
	}

	// Verify account/read response
	var accountResp AccountReadResponse
	if err := json.Unmarshal(responses[2].Result, &accountResp); err != nil {
		t.Fatalf("unmarshal account response: %v", err)
	}
	if !accountResp.RequiresOpenaiAuth {
		t.Error("expected requiresOpenaiAuth=true for nonexistent ACTX home")
	}

	// Verify thread/list response
	var threadResp ThreadListResponse
	if err := json.Unmarshal(responses[3].Result, &threadResp); err != nil {
		t.Fatalf("unmarshal thread response: %v", err)
	}
	if len(threadResp.Data) != 0 {
		t.Errorf("expected 0 threads, got %d", len(threadResp.Data))
	}

	// Verify config/read response
	var configResult map[string]any
	if err := json.Unmarshal(responses[4].Result, &configResult); err != nil {
		t.Fatalf("unmarshal config response: %v", err)
	}
	if configResult["model"] != "gpt-5.2" {
		t.Errorf("expected model 'gpt-5.2', got %v", configResult["model"])
	}

	// Verify account/rateLimits/read response
	var rateLimitsResp AccountRateLimitsResponse
	if err := json.Unmarshal(responses[5].Result, &rateLimitsResp); err != nil {
		t.Fatalf("unmarshal rate limits response: %v", err)
	}

	// Verify app/list response
	var appResult map[string]any
	if err := json.Unmarshal(responses[6].Result, &appResult); err != nil {
		t.Fatalf("unmarshal app response: %v", err)
	}
	data, ok := appResult["data"].([]any)
	if !ok {
		t.Fatal("expected app/list to return data array")
	}
	if len(data) != 0 {
		t.Errorf("expected empty app list, got %d items", len(data))
	}
}

// TestACTXHarborThreadListWithArchived tests that archived threads are filtered.
// TestACTXHarborThreadListWithArchived 测试已归档线程被过滤。
func TestACTXHarborThreadListWithArchived(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	// Add one active and one archived thread.
	// 添加一个活动线程和一个已归档线程。
	now := time.Now().Unix()
	server.threads["thread-1"] = &threadState{
		id:        "thread-1",
		cwd:       "/project1",
		createdAt: now,
		updatedAt: now,
	}
	server.threads["thread-2"] = &threadState{
		id:        "thread-2",
		cwd:       "/project2",
		archived:  true,
		createdAt: now,
		updatedAt: now,
	}

	// Query non-archived threads.
	// 查询未归档线程。
	req := `{"jsonrpc":"2.0","id":1,"method":"thread/list","params":{"archived":false}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var threadResp ThreadListResponse
	if err := json.Unmarshal(responses[0].Result, &threadResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if len(threadResp.Data) != 1 {
		t.Fatalf("expected 1 non-archived thread, got %d", len(threadResp.Data))
	}
	if threadResp.Data[0].ID != "thread-1" {
		t.Errorf("expected thread-1, got %s", threadResp.Data[0].ID)
	}
}

// TestACTXHarborThreadReadNotFound tests thread/read with a nonexistent thread.
// TestACTXHarborThreadReadNotFound 测试读取不存在的线程。
func TestACTXHarborThreadReadNotFound(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"thread/read","params":{"threadId":"nonexistent"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	if responses[0].Error == nil {
		t.Fatal("expected error response for nonexistent thread")
	}
	if responses[0].Error.Code != ErrCodeInternal {
		t.Errorf("expected code %d, got %d", ErrCodeInternal, responses[0].Error.Code)
	}
}

// TestACTXHarborThreadArchive tests thread archive flow.
// TestACTXHarborThreadArchive 测试线程归档流程。
func TestACTXHarborThreadArchive(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	now := time.Now().Unix()
	server.threads["thread-1"] = &threadState{
		id:        "thread-1",
		cwd:       "/project",
		createdAt: now,
		updatedAt: now,
	}

	// Archive it.
	// 归档。
	req := `{"jsonrpc":"2.0","id":1,"method":"thread/archive","params":{"threadId":"thread-1"}}`
	server.handleLine(context.Background(), []byte(req))

	// Should get a response and a notification.
	// 应得到一个响应和一个通知。
	allLines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(allLines) < 2 {
		t.Fatalf("expected at least 2 lines (response + notification), got %d", len(allLines))
	}

	// First line should be the response.
	// 第一行应为响应。
	var resp JSONRPCResponse
	if err := json.Unmarshal([]byte(allLines[0]), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	// Second line should be the thread/archived notification.
	// 第二行应为 thread/archived 通知。
	var notif JSONRPCNotification
	if err := json.Unmarshal([]byte(allLines[1]), &notif); err != nil {
		t.Fatalf("unmarshal notification: %v", err)
	}
	if notif.Method != "thread/archived" {
		t.Errorf("expected method 'thread/archived', got %s", notif.Method)
	}

	var params ThreadArchivedParams
	if err := json.Unmarshal(notif.Params, &params); err != nil {
		t.Fatalf("unmarshal notification params: %v", err)
	}
	if params.ThreadID != "thread-1" {
		t.Errorf("expected threadId 'thread-1', got %s", params.ThreadID)
	}

	// Verify the thread is now archived.
	// 验证线程已归档。
	if !server.threads["thread-1"].archived {
		t.Error("expected thread to be archived")
	}
}

// TestThreadUnarchive tests the thread/unarchive flow.
// TestThreadUnarchive 测试 thread/unarchive 流程。
func TestThreadUnarchive(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	now := time.Now().Unix()
	server.threads["thread-1"] = &threadState{
		id:        "thread-1",
		cwd:       "/project",
		archived:  true,
		createdAt: now,
		updatedAt: now,
	}

	req := `{"jsonrpc":"2.0","id":1,"method":"thread/unarchive","params":{"threadId":"thread-1"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}

	// Response contains the unarchived thread.
	// 响应包含取消归档的线程。
	var resp struct {
		Thread Thread `json:"thread"`
	}
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Thread.ID != "thread-1" {
		t.Errorf("expected thread id 'thread-1', got %s", resp.Thread.ID)
	}
	if server.threads["thread-1"].archived {
		t.Error("expected thread to be unarchived")
	}

	notifs := parseNotifications(t, stdout.String())
	unarchived := notificationByMethod(t, notifs, "thread/unarchived")
	var params ThreadUnarchivedParams
	if err := json.Unmarshal(unarchived.Params, &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params.ThreadID != "thread-1" {
		t.Errorf("expected threadId 'thread-1', got %s", params.ThreadID)
	}
}

// TestACTXHarborShutdown tests the shutdown method.
// TestACTXHarborShutdown 测试 shutdown 方法。
func TestACTXHarborShutdown(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"shutdown","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Errorf("unexpected error: %v", responses[0].Error)
	}
}

// TestACTXHarborLoginCancel tests account/login/cancel.
// TestACTXHarborLoginCancel 测试 account/login/cancel。
func TestACTXHarborLoginCancel(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"account/login/cancel","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Errorf("unexpected error: %v", responses[0].Error)
	}
}

// TestACTXHarborConfigList tests config/list.
// TestACTXHarborConfigList 测试 config/list。
func TestACTXHarborConfigList(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"config/list","params":{}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	var result map[string]any
	if err := json.Unmarshal(responses[0].Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	data, ok := result["data"].([]any)
	if !ok {
		t.Fatal("expected data to be an array")
	}
	if len(data) != 1 {
		t.Fatalf("expected 1 config entry, got %d", len(data))
	}
}

// TestACTXHarborPipeBasedFlow tests the full protocol using actual pipes,
// TestACTXHarborPipeBasedFlow 使用真实管道测试完整协议，
// simulating how ACTXHarbor communicates over SSH stdio.
// 模拟 ACTXHarbor 通过 SSH stdio 的通信方式。
func TestACTXHarborPipeBasedFlow(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/nonexistent-test-home",
		Cwd:           "/tmp",
	}

	// Create a pipe for stdin.
	// 为标准输入创建管道。
	stdinR, stdinW := io.Pipe()
	var stdout bytes.Buffer

	server := newTestServer(cfg, stdinR, &stdout)
	// The pipe flow starts with initialize; reset the pre-initialized flag
	// 管道流程以 initialize 开始；重置预置的 initialized 标志，
	// so the gating test path stays exercised.
	// 以便覆盖门控测试路径。
	server.initialized = false

	// Start the server in a goroutine.
	// 在 goroutine 中启动服务器。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Run(ctx)
	}()

	// Send requests through the pipe (simulating ACTXHarbor over SSH).
	// 通过管道发送请求（模拟 ACTXHarbor 经由 SSH）。
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"ACTXharbor","title":"ACTXHarbor","version":"0.1.0"},"capabilities":{"mcpServerOpenaiFormElicitation":true}}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"model/list","params":{"limit":100,"includeHidden":false}}`,
		`{"jsonrpc":"2.0","id":3,"method":"account/read","params":{"refreshToken":false}}`,
		`{"jsonrpc":"2.0","id":4,"method":"thread/list","params":{"limit":100,"sourceKinds":["cli","appServer"],"archived":false}}`,
		`{"jsonrpc":"2.0","id":5,"method":"config/read","params":{}}`,
		`{"jsonrpc":"2.0","id":6,"method":"shutdown","params":{}}`,
	}

	for _, req := range requests {
		stdinW.Write([]byte(req + "\n"))
	}

	// Close stdin to end the server loop.
	// 关闭标准输入以结束服务器循环。
	stdinW.Close()

	// Wait for server to finish.
	// 等待服务器结束。
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("server error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not finish within 5 seconds")
	}

	// Verify responses.
	// 验证响应。
	responses := parseResponses(t, stdout.String())
	// Should have 6 responses (initialized notification has no response).
	// 应有 6 个响应（initialized 通知没有响应）。
	if len(responses) != 6 {
		t.Fatalf("expected 6 responses, got %d", len(responses))
	}

	// Verify each response id.
	// 验证每个响应 id。
	for i, resp := range responses {
		expectedID := json.RawMessage(string(rune('1' + i)))
		if string(resp.ID) != string(expectedID) {
			t.Errorf("response %d: expected id %s, got %s", i, string(expectedID), string(resp.ID))
		}
		if resp.Error != nil {
			t.Errorf("response %d: unexpected error: %v", i, resp.Error)
		}
	}
}

// TestACTXHarborNotificationMethodNames verifies that all v2 notification
// TestACTXHarborNotificationMethodNames 验证所有 v2 通知方法名
// method names match what ACTXHarbor expects.
// 与 ACTXHarbor 期望的一致。
func TestACTXHarborNotificationMethodNames(t *testing.T) {
	expectedMethods := []string{
		"turn/started",
		"turn/completed",
		"thread/status/changed",
		"thread/started",
		"thread/archived",
		"thread/unarchived",
		"item/started",
		"item/completed",
		"item/agentMessage/delta",
		"item/reasoning/textDelta",
		"item/commandExecution/outputDelta",
		"error",
	}

	for _, method := range expectedMethods {
		notif := newNotification(method, map[string]any{})
		if notif.Method != method {
			t.Errorf("expected method %s, got %s", method, notif.Method)
		}
	}
}

// TestThreadStateToThread verifies thread state conversion.
// TestThreadStateToThread 验证线程状态转换。
func TestThreadStateToThread(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	server := &Server{
		cfg:     cfg,
		threads: make(map[string]*threadState),
	}

	now := time.Now().Unix()
	ts := &threadState{
		id:        "thread-1",
		cwd:       "/project",
		model:     "gpt-5.2",
		provider:  "openai",
		approval:  "on-request",
		sandbox:   "workspace-write",
		createdAt: now,
		updatedAt: now,
		preview:   "hello world",
	}

	thread := server.threadStateToThread(ts)

	if thread.ID != "thread-1" {
		t.Errorf("expected id 'thread-1', got %s", thread.ID)
	}
	if thread.Cwd != "/project" {
		t.Errorf("expected cwd '/project', got %s", thread.Cwd)
	}
	if thread.Status.Type != "idle" {
		t.Errorf("expected status 'idle', got %s", thread.Status.Type)
	}
	if thread.Preview != "hello world" {
		t.Errorf("expected preview 'hello world', got %s", thread.Preview)
	}
	if thread.Source != "codex_cli" {
		t.Errorf("expected source 'codex_cli', got %s", thread.Source)
	}
	if thread.SessionID != "thread-1" {
		t.Errorf("expected sessionId 'thread-1', got %s", thread.SessionID)
	}

	// Test active status.
	// 测试活动状态。
	ts.activeTurn = "turn-1"
	thread = server.threadStateToThread(ts)
	if thread.Status.Type != "active" {
		t.Errorf("expected status 'active', got %s", thread.Status.Type)
	}
	if thread.Status.ActiveFlags == nil {
		t.Error("expected activeFlags to be present on active status")
	}

	// Archived threads report idle in v2 (archive is not a v2 status type).
	// 归档线程在 v2 中报告 idle（archived 不是 v2 状态类型）。
	ts.archived = true
	thread = server.threadStateToThread(ts)
	if thread.Status.Type != "active" {
		t.Errorf("expected status 'active' for archived-but-active thread, got %s", thread.Status.Type)
	}
}

// TestTurnSteerGate verifies turn/steer rejects inactive turns.
// TestTurnSteerGate 验证 turn/steer 拒绝不活动轮次。
func TestTurnSteerGate(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	now := time.Now().Unix()
	server.threads["thread-1"] = &threadState{
		id:        "thread-1",
		cwd:       "/project",
		createdAt: now,
		updatedAt: now,
	}

	// No active turn: steer must fail with -32000.
	// 没有活动轮次：steer 必须以 -32000 失败。
	req := `{"jsonrpc":"2.0","id":1,"method":"turn/steer","params":{"threadId":"thread-1","expectedTurnId":"turn-x","input":[{"type":"text","text":"more"}]}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != ErrCodeGate {
		t.Fatalf("expected -32000 turn is not active, got %v", responses[0].Error)
	}
	if responses[0].Error.Message != "turn is not active" {
		t.Errorf("expected 'turn is not active', got %s", responses[0].Error.Message)
	}
}

// TestTurnInterruptRequiresTurnID verifies turnId is mandatory.
// TestTurnInterruptRequiresTurnID 验证 turnId 为必填。
func TestTurnInterruptRequiresTurnID(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"turn/interrupt","params":{"threadId":"thread-1"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != ErrCodeInvalidParams {
		t.Fatalf("expected -32602 invalid params, got %v", responses[0].Error)
	}
}

// TestACTXHarborServerErrorHandling tests various error conditions.
// TestACTXHarborServerErrorHandling 测试各种错误条件。
func TestACTXHarborServerErrorHandling(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	ctx := context.Background()

	// Test 1: thread/read with missing threadId
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"thread/read","params":{}}`))

	// Test 2: thread/archive with missing threadId
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":2,"method":"thread/archive","params":{}}`))

	// Test 3: turn/start with missing threadId
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":3,"method":"turn/start","params":{"input":[{"type":"text","text":"hello"}]}}`))

	// Test 4: turn/steer with missing threadId
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":4,"method":"turn/steer","params":{"input":[]}}`))

	// Test 5: turn/interrupt with missing threadId
	server.handleLine(ctx, []byte(`{"jsonrpc":"2.0","id":5,"method":"turn/interrupt","params":{}}`))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 5 {
		t.Fatalf("expected 5 responses, got %d", len(responses))
	}

	// All should have errors (thread not found or invalid params).
	// 全部应返回错误（线程未找到或参数无效）。
	for i, resp := range responses {
		if resp.Error == nil {
			t.Errorf("response %d: expected error, got nil", i)
		}
	}
}

// TestACTXHarborInvalidJSON tests handling of malformed JSON input.
// TestACTXHarborInvalidJSON 测试对畸形 JSON 输入的处理。
func TestACTXHarborInvalidJSON(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	// Send invalid JSON - should be silently ignored (no response).
	// 发送非法 JSON —— 应被静默忽略（无响应）。
	server.handleLine(context.Background(), []byte(`{invalid json`))

	// Verify no output was produced.
	// 验证没有产生输出。
	if stdout.Len() > 0 {
		t.Errorf("expected no output for invalid JSON, got: %s", stdout.String())
	}
}

// TestACTXHarborServerRequestResponse tests handling of client responses
// TestACTXHarborServerRequestResponse 测试对服务器发起请求的客户端响应处理
// to server-initiated requests when no approval is pending.
// （无待决审批时）。
func TestACTXHarborServerRequestResponse(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	// Simulate a client response to an unknown server request.
	// 模拟对未知服务器请求的客户端响应。
	// This should not crash and should be silently handled.
	// 这不应崩溃，且应被静默处理。
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"result":{"decision":"accept"}}`))

	// No response should be sent for a client response.
	// 客户端响应不应产生任何输出。
	if stdout.Len() > 0 {
		t.Errorf("expected no output for client response, got: %s", stdout.String())
	}
}

// TestACTXHarborAccountLoginStart tests that account/login/start returns
// TestACTXHarborAccountLoginStart 测试 account/login/start 返回
// an appropriate error since device-code login is not supported.
// 适当的错误，因为不支持设备码登录。
func TestACTXHarborAccountLoginStart(t *testing.T) {
	cfg := &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      "/tmp",
	}

	var stdout bytes.Buffer
	server := newInitTestServer(cfg, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"account/login/start","params":{"type":"chatgpt"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}

	if responses[0].Error == nil {
		t.Fatal("expected error response for account/login/start")
	}
}

// --- Agent-backed integration tests ---
// --- 基于真实代理的集成测试 ---

// newSpawnConfig returns a config for tests that spawn real agents.
// newSpawnConfig 返回用于启动真实代理的测试配置。
func newSpawnConfig(t *testing.T) *config.Config {
	t.Helper()
	tmp := t.TempDir()
	return &config.Config{
		Model:         "gpt-5.2",
		ModelProvider: "openai",
		ACTXHome:      tmp,
		Cwd:           tmp,
	}
}

// newSpawnServer returns an initialized server able to spawn agents.
// newSpawnServer 返回能够启动代理的已初始化服务器。
func newSpawnServer(t *testing.T, stdout io.Writer) *Server {
	t.Helper()
	srv := &Server{
		writer:  stdout,
		cfg:     newSpawnConfig(t),
		apiKey:  "test-key",
		baseURL: "http://127.0.0.1:1", // fails fast, no real network
		// 连接立即失败，不触碰真实网络
		threads:          make(map[string]*threadState),
		pendingApprovals: make(map[int64]*pendingApproval),
		initialized:      true,
	}
	// Shut every spawned thread down when the test ends so the per-thread
	// turn-log file handles are released — on Windows an open append
	// handle makes t.TempDir cleanup (RemoveAll) fail.
	// 测试结束时关闭所有线程，释放按线程轮次日志的文件句柄——Windows
	// 上未关闭的追加句柄会让 t.TempDir 清理（RemoveAll）失败。
	t.Cleanup(func() {
		srv.mu.Lock()
		threads := make([]*threadState, 0, len(srv.threads))
		for _, ts := range srv.threads {
			threads = append(threads, ts)
		}
		srv.mu.Unlock()
		for _, ts := range threads {
			// Fake thread states (built directly by tests) carry no agent.
			// 测试直接构造的假线程状态没有代理实例。
			if ts.ACTX == nil {
				continue
			}
			ts.ACTX.Shutdown()
		}
	})
	return srv
}

// TestThreadStartResponseShape verifies thread/start returns only {thread}
// TestThreadStartResponseShape 验证 thread/start 仅返回 {thread}，
// and emits thread/started with only the thread field.
// 并且 thread/started 仅携带 thread 字段。
func TestThreadStartResponseShape(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"thread/start","params":{"cwd":"` + tempDirJSON(t) + `","baseInstructions":"be terse","developerInstructions":"stay safe"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}

	// Result must contain only the "thread" key.
	// 结果必须只包含 "thread" 键。
	var result map[string]json.RawMessage
	if err := json.Unmarshal(responses[0].Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected exactly 1 key in thread/start result, got %v", result)
	}
	if _, ok := result["thread"]; !ok {
		t.Fatalf("expected 'thread' key, got %v", result)
	}

	var resp ThreadStartResponse
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal thread/start response: %v", err)
	}
	thread := resp.Thread
	if thread.ID == "" {
		t.Fatal("expected non-empty thread id")
	}
	if thread.SessionID == "" {
		t.Error("expected non-empty sessionId")
	}
	if thread.Source != "codex_cli" {
		t.Errorf("expected source 'codex_cli', got %s", thread.Source)
	}
	if thread.Status.Type != "idle" {
		t.Errorf("expected idle status, got %s", thread.Status.Type)
	}
	if len(thread.Turns) != 0 {
		t.Errorf("expected no turns, got %d", len(thread.Turns))
	}

	// thread/started notification carries only the thread field.
	// thread/started 通知仅携带 thread 字段。
	notifs := parseNotifications(t, stdout.String())
	started := notificationByMethod(t, notifs, "thread/started")
	var startedParams map[string]json.RawMessage
	if err := json.Unmarshal(started.Params, &startedParams); err != nil {
		t.Fatalf("unmarshal thread/started params: %v", err)
	}
	if len(startedParams) != 1 {
		t.Fatalf("expected only 'thread' in thread/started params, got %v", startedParams)
	}
}

// TestTurnStartNotificationSequence verifies the notification sequence
// TestTurnStartNotificationSequence 验证 turn/start 后的通知序列：
// after turn/start: turn/started, item/started + item/completed
// turn/started、item/started + item/completed（userMessage）、
// (userMessage), and thread/status/changed (active).
// 以及 thread/status/changed（active）。
func TestTurnStartNotificationSequence(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	// Create a thread first.
	// 先创建线程。
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"thread/start","params":{}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("thread/start failed: %v", responses)
	}
	var startResp ThreadStartResponse
	if err := json.Unmarshal(responses[0].Result, &startResp); err != nil {
		t.Fatalf("unmarshal thread/start: %v", err)
	}
	threadID := startResp.Thread.ID

	stdout.Reset()

	// Start a turn with a text input plus an ignored image variant.
	// 用文本输入加一个被忽略的 image 变体启动轮次。
	req := `{"jsonrpc":"2.0","id":2,"method":"turn/start","params":{"threadId":"` + threadID + `","input":[{"type":"text","text":"hello world"},{"type":"image","text":""}]}}`
	server.handleLine(context.Background(), []byte(req))

	// Let the doomed agent turn (127.0.0.1:1) drain asynchronously so the
	// 等待注定失败的代理轮次（127.0.0.1:1）异步排空，
	// buffer is stable before reading.
	// 以便读取前缓冲区已稳定。
	time.Sleep(300 * time.Millisecond)

	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}

	// The response carries the full turn with the userMessage item.
	// 响应携带含 userMessage 项目的完整轮次。
	var turnResp struct {
		Turn Turn `json:"turn"`
	}
	if err := json.Unmarshal(responses[0].Result, &turnResp); err != nil {
		t.Fatalf("unmarshal turn/start response: %v", err)
	}
	turn := turnResp.Turn
	if turn.ID == "" {
		t.Fatal("expected non-empty turn id")
	}
	if turn.Status != "inProgress" {
		t.Errorf("expected status 'inProgress', got %s", turn.Status)
	}
	if turn.ItemsView != "full" {
		t.Errorf("expected itemsView 'full', got %s", turn.ItemsView)
	}
	if len(turn.Items) != 1 {
		t.Fatalf("expected 1 item (userMessage), got %d", len(turn.Items))
	}
	if turn.StartedAt == nil {
		t.Error("expected startedAt to be set")
	}

	// Notification sequence.
	// 通知序列。
	notifs := parseNotifications(t, stdout.String())
	started := notificationByMethod(t, notifs, "turn/started")
	var turnStarted TurnStartedParams
	if err := json.Unmarshal(started.Params, &turnStarted); err != nil {
		t.Fatalf("unmarshal turn/started: %v", err)
	}
	if turnStarted.ThreadID != threadID || turnStarted.Turn.ID != turn.ID {
		t.Errorf("unexpected turn/started params: %+v", turnStarted)
	}

	itemStarted := notificationByMethod(t, notifs, "item/started")
	var itemParams ItemNotificationParams
	if err := json.Unmarshal(itemStarted.Params, &itemParams); err != nil {
		t.Fatalf("unmarshal item/started: %v", err)
	}
	if itemParams.ThreadID != threadID || itemParams.TurnID != turn.ID {
		t.Errorf("unexpected item/started ids: %+v", itemParams)
	}
	if itemParams.StartedAtMs == 0 {
		t.Error("expected non-zero startedAtMs")
	}
	userItem, ok := itemParams.Item.(map[string]any)
	if !ok {
		t.Fatalf("expected item object, got %v", itemParams.Item)
	}
	if userItem["type"] != "userMessage" {
		t.Errorf("expected userMessage item, got %v", userItem["type"])
	}
	if userItem["id"] != "user-"+turn.ID {
		t.Errorf("expected item id 'user-%s', got %v", turn.ID, userItem["id"])
	}
	if userItem["clientId"] != nil {
		t.Errorf("expected clientId null, got %v", userItem["clientId"])
	}
	content, ok := userItem["content"].([]any)
	if !ok || len(content) != 2 {
		t.Fatalf("expected content array preserved verbatim, got %v", userItem["content"])
	}

	itemCompleted := notificationByMethod(t, notifs, "item/completed")
	var completedParams ItemNotificationParams
	if err := json.Unmarshal(itemCompleted.Params, &completedParams); err != nil {
		t.Fatalf("unmarshal item/completed: %v", err)
	}
	if completedParams.CompletedAtMs == 0 {
		t.Error("expected non-zero completedAtMs")
	}
	if completedParams.Item.(map[string]any)["type"] != "userMessage" {
		t.Errorf("expected userMessage completion, got %v", completedParams.Item)
	}

	statusChanged := notificationByMethod(t, notifs, "thread/status/changed")
	var statusParams ThreadStatusChangedParams
	if err := json.Unmarshal(statusChanged.Params, &statusParams); err != nil {
		t.Fatalf("unmarshal thread/status/changed: %v", err)
	}
	if statusParams.ThreadID != threadID || statusParams.Status.Type != "active" {
		t.Errorf("unexpected thread/status/changed params: %+v", statusParams)
	}
	if statusParams.Status.ActiveFlags == nil {
		t.Error("expected activeFlags to be an array (possibly empty)")
	}
}

// TestThreadReadIncludesTurns verifies thread/read fills turns when asked.
// TestThreadReadIncludesTurns 验证 thread/read 按需填充轮次。
func TestThreadReadIncludesTurns(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	// Seed a thread state with one completed turn.
	// 预置一个带有一条已完成轮次的线程状态。
	now := time.Now().Unix()
	server.threads["thread-1"] = &threadState{
		id:        "thread-1",
		cwd:       "/project",
		createdAt: now,
		updatedAt: now,
		turns: []Turn{
			{ID: "turn-1", Items: []any{}, ItemsView: "full", Status: "completed"},
		},
	}

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"thread/read","params":{"threadId":"thread-1","includeTurns":true}}`))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("thread/read failed: %v", responses)
	}
	var readResp ThreadReadResponse
	if err := json.Unmarshal(responses[0].Result, &readResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(readResp.Thread.Turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(readResp.Thread.Turns))
	}
	if readResp.Thread.Turns[0].ID != "turn-1" {
		t.Errorf("expected turn-1, got %s", readResp.Thread.Turns[0].ID)
	}

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"thread/read","params":{"threadId":"thread-1"}}`))

	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("thread/read failed: %v", responses)
	}
	if err := json.Unmarshal(responses[0].Result, &readResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(readResp.Thread.Turns) != 0 {
		t.Errorf("expected no turns without includeTurns, got %d", len(readResp.Thread.Turns))
	}
}

// TestThreadRollback verifies thread/rollback responds with the thread.
// TestThreadRollback 验证 thread/rollback 以线程响应。
func TestThreadRollback(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"thread/start","params":{}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("thread/start failed: %v", responses)
	}
	var startResp ThreadStartResponse
	_ = json.Unmarshal(responses[0].Result, &startResp)
	threadID := startResp.Thread.ID

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"thread/rollback","params":{"threadId":"`+threadID+`","count":1}}`))

	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}
	var rollbackResp ThreadResumeResponse
	if err := json.Unmarshal(responses[0].Result, &rollbackResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rollbackResp.Thread.ID != threadID {
		t.Errorf("expected thread id %s, got %s", threadID, rollbackResp.Thread.ID)
	}
}

// --- Legacy alias tests ---
// --- 旧代别名测试 ---

// TestLegacyNewConversation verifies the newConversation alias shape.
// TestLegacyNewConversation 验证 newConversation 别名的形状。
func TestLegacyNewConversation(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	req := `{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"cwd":"` + tempDirJSON(t) + `","model":"gpt-5.2","instructions":"be brief"}}`
	server.handleLine(context.Background(), []byte(req))

	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}

	var resp NewConversationResponse
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal newConversation response: %v", err)
	}
	if resp.ConversationID == "" {
		t.Fatal("expected non-empty conversationId")
	}
	if resp.Model != "gpt-5.2" {
		t.Errorf("expected model 'gpt-5.2', got %s", resp.Model)
	}
	if resp.ReasoningEffort != "medium" {
		t.Errorf("expected reasoningEffort 'medium', got %s", resp.ReasoningEffort)
	}

	// The thread must be marked legacy and no thread/started is emitted.
	// 线程必须标记为 legacy，且不发送 thread/started。
	if !server.threads[resp.ConversationID].legacy {
		t.Error("expected legacy thread state")
	}
	notifs := parseNotifications(t, stdout.String())
	for _, n := range notifs {
		if n.Method == "thread/started" {
			t.Errorf("legacy conversations must not emit thread/started, got %s", n.Params)
		}
	}
}

// TestLegacyConversationIDReuse verifies a valid client-supplied
// TestLegacyConversationIDReuse 验证客户端提供的有效会话 id 被沿用，
// conversation id is reused while an invalid one is regenerated.
// 无效 id 则重新生成。
func TestLegacyConversationIDReuse(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	valid := "123e4567-e89b-12d3-a456-426614174000"
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"conversationId":"`+valid+`","cwd":"`+tempDirJSON(t)+`"}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	var resp NewConversationResponse
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.ConversationID != valid {
		t.Errorf("expected conversationId to be reused, got %s", resp.ConversationID)
	}

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"newConversation","params":{"conversationId":"not-a-uuid","cwd":"`+tempDirJSON(t)+`"}}`))
	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.ConversationID == "not-a-uuid" {
		t.Error("expected invalid conversationId to be regenerated")
	}
}

// TestLegacySendUserTurn verifies sendUserTurn returns null and emits the
// TestLegacySendUserTurn 验证 sendUserTurn 返回 null 并发出旧代
// legacy turn/start notification.
// turn/start 通知。
func TestLegacySendUserTurn(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"cwd":"`+tempDirJSON(t)+`"}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	var resp NewConversationResponse
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	stdout.Reset()

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"sendUserTurn","params":{"conversationId":"`+resp.ConversationID+`","items":[{"type":"text","text":"hi"}]}}`))

	// Let the doomed agent turn drain asynchronously.
	// 等待注定失败的代理轮次异步排空。
	time.Sleep(300 * time.Millisecond)

	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}
	if string(responses[0].Result) != "null" {
		t.Errorf("expected null result for sendUserTurn, got %s", responses[0].Result)
	}

	notifs := parseNotifications(t, stdout.String())
	turnStart := notificationByMethod(t, notifs, "turn/start")
	var turnStartParams LegacyTurnStartParams
	if err := json.Unmarshal(turnStart.Params, &turnStartParams); err != nil {
		t.Fatalf("unmarshal turn/start: %v", err)
	}
	if turnStartParams.ConversationID != resp.ConversationID {
		t.Errorf("expected conversationId %s, got %s", resp.ConversationID, turnStartParams.ConversationID)
	}
	if turnStartParams.TurnID == "" {
		t.Error("expected non-empty turnId")
	}
}

// TestLegacyNoopMethods verifies the listener and interrupt aliases.
// TestLegacyNoopMethods 验证监听器与中断别名。
func TestLegacyNoopMethods(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"cwd":"`+tempDirJSON(t)+`"}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	var resp NewConversationResponse
	_ = json.Unmarshal(responses[0].Result, &resp)

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"addConversationListener","params":{"conversationId":"`+resp.ConversationID+`"}}`))
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"removeConversationListener","params":{"conversationId":"`+resp.ConversationID+`"}}`))
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":4,"method":"interruptConversation","params":{"conversationId":"`+resp.ConversationID+`"}}`))

	responses = parseResponses(t, stdout.String())
	if len(responses) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(responses))
	}
	for i, r := range responses {
		if r.Error != nil {
			t.Errorf("response %d: unexpected error: %v", i, r.Error)
		}
	}
}

// TestLegacySendUserMessageDeprecation delegates to sendUserTurn.
// TestLegacySendUserMessageDeprecation 委托到 sendUserTurn。
func TestLegacySendUserMessageDeprecation(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"cwd":"`+tempDirJSON(t)+`"}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	var resp NewConversationResponse
	_ = json.Unmarshal(responses[0].Result, &resp)

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"sendUserMessage","params":{"conversationId":"`+resp.ConversationID+`","items":[{"type":"text","text":"hi"}]}}`))

	time.Sleep(300 * time.Millisecond)

	responses = parseResponses(t, stdout.String())
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("unexpected error: %v", responses[0].Error)
	}
	if string(responses[0].Result) != "null" {
		t.Errorf("expected null result for sendUserMessage, got %s", responses[0].Result)
	}
	// The deprecated alias emits the same legacy turn/start notification.
	// 弃用别名发出相同的旧代 turn/start 通知。
	notifs := parseNotifications(t, stdout.String())
	notificationByMethod(t, notifs, "turn/start")
}

// TestLegacyInstructionsReachSystemPrompt verifies the workspace-instruction
// chain end to end: newConversation {instructions} must land in the model
// request's system instructions (checked via the per-thread turn log that
// already records the full instructions section).
// TestLegacyInstructionsReachSystemPrompt 端到端验证工作区指令链路：
// newConversation 的 instructions 必须进入模型请求的系统提示词
// （通过按线程轮次日志中完整记录的 instructions 段检查）。
func TestLegacyInstructionsReachSystemPrompt(t *testing.T) {
	var stdout bytes.Buffer
	server := newSpawnServer(t, &stdout)

	marker := "WS_INSTR_MARKER_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"newConversation","params":{"cwd":"`+tempDirJSON(t)+`","instructions":"`+marker+`"}}`))
	responses := parseResponses(t, stdout.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("newConversation failed: %v", responses)
	}
	var resp NewConversationResponse
	if err := json.Unmarshal(responses[0].Result, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	stdout.Reset()
	server.handleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"sendUserMessage","params":{"conversationId":"`+resp.ConversationID+`","items":[{"type":"text","text":"hi"}]}}`))

	// Wait until the thread's turn log records the request, then confirm
	// the marker appears inside the [instructions] section. Note the log
	// file is named after the INTERNAL thread id (a snowflake), not the
	// conversation id, so scan all logs for the unique marker.
	// 等待线程轮次日志记录请求，然后确认标记出现在 [instructions] 段内。
	// 注意日志文件名是内部线程 id（雪花号）而非会话 id，因此用唯一标记
	// 扫描全部日志。
	logsDir := filepath.Join(server.cfg.ACTXHome, "logs")
	deadline := time.Now().Add(3 * time.Second)
	var found bool
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		entries, err := os.ReadDir(logsDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(logsDir, e.Name()))
			if err != nil {
				continue
			}
			content := string(data)
			// Skip stale logs from earlier runs: only a log that both
			// belongs to this submission window and carries the marker
			// counts. The marker is unique per test run.
			// 跳过旧运行的日志：标记每次运行唯一，同时含标记即命中。
			if strings.Contains(content, "[instructions]") && strings.Contains(content, marker) {
				found = true
			}
		}
		if found {
			break
		}
	}
	if !found {
		t.Fatalf("workspace instructions %q did not reach the model request instructions", marker)
	}
}
