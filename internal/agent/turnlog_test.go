package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/H-H1/actx/internal/model"
)

// homeTemp returns a fresh temp directory to use as the ACTX home for the
// test, so the per-thread log resolves inside it (not the user's real
// ~/.ACTX), and is cleaned up automatically.
// homeTemp 返回一个全新临时目录作为测试用 ACTX 主目录，使按线程日志
// 解析在其内（而非用户真实的 ~/.ACTX），结束后自动清理。
func homeTemp(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// TestLogRequestInstructionsDedup verifies the instructions (system prompt)
// are logged once per thread: the first request writes them, identical
// follow-up requests do not, and a changed instructions text is written again.
// TestLogRequestInstructionsDedup 验证 instructions（系统提示词）每线程
// 只记录一次：首个请求写入，后续相同请求不重复，内容变化时再次写入。
func TestLogRequestInstructionsDedup(t *testing.T) {
	home := homeTemp(t)
	logger := NewTurnLogger("thread-test", home)
	if logger == nil {
		t.Fatal("NewTurnLogger returned nil")
	}
	defer logger.Close()

	p := model.Prompt{Instructions: "be brief and safe"}
	logger.LogRequest(p)
	logger.LogRequest(p)
	logger.LogRequest(model.Prompt{Instructions: "be brief and safe + tool prompt"})

	raw, err := os.ReadFile(filepath.Join(home, "logs", "thread-test.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	content := string(raw)
	if got := strings.Count(content, "be brief and safe"); got != 2 {
		t.Errorf("expected base instructions twice (initial + changed variant), got %d:\n%s", got, content)
	}
	if n := strings.Count(content, "[instructions]"); n != 2 {
		t.Errorf("expected 2 [instructions] sections, got %d:\n%s", n, content)
	}
	if n := strings.Count(content, "Request #"); n != 3 {
		t.Errorf("expected 3 request headers, got %d", n)
	}
}
