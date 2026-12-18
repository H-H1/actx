package agent

import (
	"log/slog"
	"testing"

	"github.com/H-H1/actx/internal/config"
	"github.com/H-H1/actx/internal/protocol"
	"github.com/H-H1/actx/internal/tools"
)

// TestHandleUpdateSettingsSwapsClientAndCreds verifies that a hot settings
// swap rebuilds the model client around the new provider/model, copies only
// the model-level config fields, and refreshes web tool credentials.
// TestHandleUpdateSettingsSwapsClientAndCreds 验证设置热替换会围绕新供应商/
// 模型重建模型客户端，仅复制模型级配置字段，并刷新 web 工具凭证。
func TestHandleUpdateSettingsSwapsClientAndCreds(t *testing.T) {
	oldCfg := &config.Config{
		Model:                "old-model",
		ModelReasoningEffort: "low",
		ApprovalPolicy:       config.ApprovalOnRequest,
		SandboxPolicy:        config.SandboxReadOnly,
	}
	oldClient := buildModelClient("old-key", "https://old.example.com", oldCfg)

	registry := tools.NewToolRegistry()
	RegisterBuiltinTools(registry, "old-key", "https://old.example.com")

	s := &Session{
		config:   oldCfg,
		client:   oldClient,
		registry: registry,
		logger:   slog.Default(),
		turnLog:  nil, // all TurnLogger methods are nil-safe
	}
	c := &ACTX{session: s}

	newExtra := []byte(`{"reasoning":{"enabled":true}}`)
	c.handleUpdateSettings(&protocol.SettingsUpdate{
		APIKey:           "new-key",
		BaseURL:          "https://new.example.com",
		Model:            "new-model",
		ExtraParams:      newExtra,
		ReasoningEffort:  "high",
		ReasoningSummary: "concise",
		ApprovalPolicy:   "never",
		SandboxPolicy:    "workspace-write",
	})

	// Policies swapped for subsequent turns.
	// 策略已替换，作用于后续轮次。
	if s.config.ApprovalPolicy != config.ApprovalNever {
		t.Errorf("ApprovalPolicy = %v, want never", s.config.ApprovalPolicy)
	}
	if s.config.SandboxPolicy != config.SandboxWorkspaceWrite {
		t.Errorf("SandboxPolicy = %v, want workspace-write", s.config.SandboxPolicy)
	}

	// Model-level fields swapped on the config snapshot.
	// 配置快照上的模型级字段已替换。
	if s.config.Model != "new-model" {
		t.Errorf("Model = %q, want %q", s.config.Model, "new-model")
	}
	if string(s.config.ModelExtraParams) != string(newExtra) {
		t.Errorf("ModelExtraParams = %s, want %s", s.config.ModelExtraParams, newExtra)
	}
	if s.config.ModelReasoningEffort != "high" || s.config.ModelReasoningSummary != "concise" {
		t.Errorf("reasoning prefs = %q/%q, want high/concise",
			s.config.ModelReasoningEffort, s.config.ModelReasoningSummary)
	}

	// A new client was built for the new provider/model.
	// 已为新供应商/模型构建新客户端。
	if s.client == oldClient {
		t.Error("client was not rebuilt")
	}

	// Web tool credentials follow the new provider.
	// web 工具凭证已跟随新供应商。
	for _, name := range []struct {
		tool  string
		check func(*webToolsClient)
	}{
		{"web_search", nil}, {"web_fetch", nil},
	} {
		exec, ok := registry.Get(protocol.ToolName(name.tool))
		if !ok {
			t.Fatalf("%s not registered", name.tool)
		}
		var got *webToolsClient
		switch tool := exec.(type) {
		case *WebSearchTool:
			got = tool.client
		case *WebFetchTool:
			got = tool.client
		}
		if got == nil {
			t.Fatalf("%s has no webToolsClient", name.tool)
		}
		if got.APIKey != "new-key" || got.BaseURL != "https://new.example.com" {
			t.Errorf("%s creds = %q/%q, want new-key/https://new.example.com",
				name.tool, got.APIKey, got.BaseURL)
		}
	}
}

// TestHandleUpdateSettingsPartialIgnored verifies that a swap without a full
// provider endpoint (apiKey/baseUrl) is rejected, leaving state untouched.
// TestHandleUpdateSettingsPartialIgnored 验证缺少完整端点（apiKey/baseUrl）
// 的热替换会被拒绝，状态保持不变。
func TestHandleUpdateSettingsPartialIgnored(t *testing.T) {
	cfg := &config.Config{Model: "old-model", ApprovalPolicy: config.ApprovalOnRequest}
	oldClient := buildModelClient("old-key", "https://old.example.com", cfg)

	s := &Session{
		config:   cfg,
		client:   oldClient,
		registry: tools.NewToolRegistry(),
		logger:   slog.Default(),
	}
	c := &ACTX{session: s}

	c.handleUpdateSettings(&protocol.SettingsUpdate{Model: "new-model"})
	if s.client != oldClient || s.config.Model != "old-model" {
		t.Error("partial update must not change client or config")
	}

	// Invalid policy values abort the whole swap.
	// 非法策略值会中止整个替换。
	c.handleUpdateSettings(&protocol.SettingsUpdate{
		APIKey:         "new-key",
		BaseURL:        "https://new.example.com",
		ApprovalPolicy: "bogus",
	})
	if s.client != oldClient || s.config.ApprovalPolicy != config.ApprovalOnRequest {
		t.Error("invalid policy must abort the swap")
	}

	// nil payload is a no-op.
	// nil 载荷为无操作。
	c.handleUpdateSettings(nil)
	if s.client != oldClient {
		t.Error("nil update must not change client")
	}
}
