package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/H-H1/actx/internal/config"
	"github.com/H-H1/actx/internal/model"
	"github.com/H-H1/actx/internal/protocol"
	"github.com/H-H1/actx/internal/tools"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// ShellTool executes shell commands on the local system. It is the primary
// ShellTool 在本地系统上执行 shell 命令。它是代理与用户环境交互的
// tool used by the agent to interact with the user's environment.
type ShellTool struct {
	// spec is the tool specification sent to the model API.
	// spec 是发送给模型 API 的工具规范。
	spec model.ToolSpec
}

// NewShellTool creates a ShellTool with the standard tool specification.
// NewShellTool 使用标准工具规范创建一个 ShellTool。
func NewShellTool() *ShellTool {
	return &ShellTool{spec: ShellToolSpec()}
}

// Name returns the tool name.
// Name 返回工具名称。
func (t *ShellTool) Name() protocol.ToolName { return "shell" }

// Spec returns the tool specification for the model API.
// Spec 返回用于模型 API 的工具规范。
func (t *ShellTool) Spec() model.ToolSpec { return t.spec }

// shellArgs represents the arguments parsed from the model's function call.
// shellArgs 表示从模型的函数调用中解析的参数。
type shellArgs struct {
	// Command is the command to execute, given as an argv array or a single string.
	// Command 是要执行的命令，以 argv 数组或单个字符串形式给出。
	Command flexibleStringSlice `json:"command"`
	// Cwd is the optional working directory for the command.
	// Cwd 是命令的可选工作目录。
	Cwd string `json:"cwd,omitempty"`
	// TimeoutMs is the optional execution timeout in milliseconds.
	// TimeoutMs 是可选的执行超时时间（毫秒）。
	TimeoutMs int `json:"timeout_ms,omitempty"`
	// Env holds optional environment variables for the command process.
	// Env 保存命令进程的可选环境变量。
	Env map[string]string `json:"env,omitempty"`
}

// flexibleStringSlice accepts both a JSON string and a JSON array of strings,
// normalizing to []string. Some models (e.g. DeepSeek) return command as a
// single string instead of an array.
// flexibleStringSlice 同时接受 JSON 字符串和 JSON 字符串数组，
// 统一转换为 []string。某些模型（如 DeepSeek）会将命令作为单个字符串返回。
type flexibleStringSlice []string

func (f *flexibleStringSlice) UnmarshalJSON(data []byte) error {
	// Try array first.
	// 先尝试数组。
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*f = arr
		return nil
	}
	// Fall back to a single string: keep it verbatim as one element so that
	// quoting and $variables survive untouched. Splitting by whitespace would
	// destroy embedded quotes and mangle PowerShell syntax like foreach($i ...).
	// 回退到单个字符串：整体保留为一个元素，确保引号和 $ 变量不被破坏。
	// 按空白分割会破坏内嵌引号并损坏 foreach($i ...) 等 PowerShell 语法。
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*f = []string{s}
	return nil
}

// parseShellArgs decodes the raw shell arguments. When strict JSON decoding
// fails, it attempts a narrow repair for the common model mistake of emitting
// an unquoted bare command value, e.g. {"command": Get-Location}. The original
// strict error is returned when repair is not applicable.
// parseShellArgs 解析 shell 原始参数。严格 JSON 解码失败时，仅对常见错误
// 做收窄修复——模型把命令写成未加引号的裸文本，例如 {"command": Get-Location}。
// 不适用修复时返回原始严格解析错误。
func parseShellArgs(raw string) (shellArgs, error) {
	var args shellArgs
	err := json.Unmarshal([]byte(raw), &args)
	if err == nil {
		return args, nil
	}
	repaired, ok := repairBareCommandJSON(raw)
	if !ok {
		return shellArgs{}, err
	}
	if rerr := json.Unmarshal([]byte(repaired), &args); rerr != nil {
		return shellArgs{}, err
	}
	return args, nil
}

// repairBareCommandJSON rewrites a complete JSON object whose top-level
// "command" value is unquoted raw text into valid JSON by encoding that text
// as a JSON string. Known trailing members (cwd, timeout_ms, env) are kept.
// Truncated input, malformed arrays/objects, or any shape it cannot prove safe
// returns ok=false so the caller surfaces the original error.
// repairBareCommandJSON 把顶层 "command" 值为未加引号裸文本的完整 JSON 对象
// 重写为合法 JSON（将裸文本按 JSON 字符串编码），保留 cwd/timeout_ms/env 等
// 已知尾随字段。截断输入、畸形数组/对象或无法判定安全的形态返回 ok=false，
// 让调用方呈现原始错误。
func repairBareCommandJSON(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return "", false
	}
	start, ok := findTopLevelValueStart(s, "command")
	if !ok || start >= len(s)-1 {
		return "", false
	}
	// A quoted string, array/object, or other JSON value start is not the
	// bare-text shape we repair; let the strict error surface instead.
	// 以引号、数组/对象等合法 JSON 值起点开头的不属于要修复的裸文本形态，
	// 直接保留严格解析错误。
	switch s[start] {
	case '"', '[', '{', '}', ',', ':', ']':
		return "", false
	}
	prefix := s[:start]
	// Keys before "command" must already form a valid object when closed.
	// "command" 之前的键在补全闭合后必须本身是合法对象。
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(prefix+`""}`), &probe); err != nil {
		return "", false
	}
	end := len(s) - 1
	suffix := ""
	cut, found, reject := splitTrailingShellFields(s, start, end)
	if reject {
		return "", false
	}
	if found {
		end = cut
		suffix = s[cut : len(s)-1]
	}
	cmd := strings.TrimSpace(s[start:end])
	if cmd == "" {
		return "", false
	}
	encoded, err := json.Marshal(cmd)
	if err != nil {
		return "", false
	}
	repaired := prefix + string(encoded) + suffix + "}"
	var check shellArgs
	if err := json.Unmarshal([]byte(repaired), &check); err != nil || len(check.Command) == 0 {
		return "", false
	}
	return repaired, true
}

// splitTrailingShellFields finds the comma that separates the bare command
// from valid trailing shell fields (cwd, timeout_ms, env). It returns the
// comma index and found=true only when the suffix after it parses as a JSON
// object containing exclusively those known fields. A suffix that parses as a
// JSON object with unknown keys reports reject=true so the caller declines
// repair instead of swallowing those fields into the command.
// splitTrailingShellFields 找到裸命令与合法尾随 shell 字段之间的逗号索引；
// 仅当其后缀可解析为只含已知字段（cwd/timeout_ms/env）的 JSON 对象时返回
// found=true。若后缀可解析但含未知键，则返回 reject=true，让调用方放弃修复
// 而不是把那些字段吞进命令。
func splitTrailingShellFields(s string, start, end int) (cut int, found bool, reject bool) {
	for i := start; i < end; i++ {
		if s[i] != ',' {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte("{"+s[i+1:end]+"}"), &fields); err != nil {
			continue
		}
		if len(fields) == 0 {
			continue
		}
		for key := range fields {
			switch key {
			case "cwd", "timeout_ms", "env":
			default:
				return 0, false, true
			}
		}
		return i, true, false
	}
	return 0, false, false
}

// findTopLevelValueStart returns the index just past the colon (and following
// whitespace) of a top-level key in s, scanning JSON string literals and
// nesting so keys inside nested values are ignored.
// findTopLevelValueStart 返回 s 中顶层键冒号之后（跳过空白）的下标，扫描时
// 跳过字符串字面量与嵌套结构，忽略嵌套值里的同名键。
func findTopLevelValueStart(s, key string) (int, bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case '"':
			begin := i
			i++
			for i < len(s) {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == '"' {
					break
				}
				i++
			}
			if i >= len(s) || depth != 1 {
				continue
			}
			literal := s[begin : i+1]
			j := i + 1
			for j < len(s) && isJSONSpace(s[j]) {
				j++
			}
			if j >= len(s) || s[j] != ':' {
				continue
			}
			var decoded string
			if err := json.Unmarshal([]byte(literal), &decoded); err != nil || decoded != key {
				continue
			}
			j++
			for j < len(s) && isJSONSpace(s[j]) {
				j++
			}
			return j, true
		}
	}
	return 0, false
}

// isJSONSpace reports whether b is JSON whitespace.
// isJSONSpace 判断 b 是否为 JSON 空白字符。
func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// Handle executes the shell command and returns the output.
// Handle 执行 shell 命令并返回输出。
func (t *ShellTool) Handle(ctx context.Context, inv tools.ToolInvocation) (tools.ToolOutput, error) {
	args, err := parseShellArgs(inv.Arguments)
	if err != nil {
		return nil, tools.NewRespondToModelError(fmt.Sprintf(
			"invalid JSON arguments: %v. "+
				"command must be a quoted string or array of strings, e.g. "+
				`{"command": ["dir"]} or {"command": "dir"}`+
				". Raw: %s", err, inv.Arguments))
	}

	if len(args.Command) == 0 {
		return nil, tools.NewRespondToModelError("command is required")
	}

	// Drop a redundant nested powershell wrapper before anything else so the
	// sandbox check sees the real command and $variables are not double-parsed.
	// 先剥离多余的嵌套 powershell 包装，让沙箱检查看到真实命令，
	// 同时避免 $ 变量被外层 shell 双重解析。
	args.Command = stripNestedPowerShell(args.Command)

	// Analyze the command once: write detection, network usage, write targets.
	// 一次性分析命令：写检测、网络使用、写目标。
	analysis := analyzeCommand(args.Command)

	// Enforce sandbox policy.
	// 强制执行沙箱策略。
	if inv.SandboxPolicy == config.SandboxReadOnly && analysis.writes {
		return nil, tools.NewFatalError("command blocked by read-only sandbox policy")
	}

	// Network is disabled for every policy except danger-full-access.
	// 除 danger-full-access 外，所有策略都禁用网络。
	if inv.SandboxPolicy != config.SandboxDangerFullAccess && analysis.network {
		return nil, tools.NewFatalError("command blocked: network access is disabled by sandbox policy")
	}

	cwd := args.Cwd
	if cwd == "" {
		cwd = inv.Cwd
	}

	// In workspace-write mode the command's cwd and every write target must
	// resolve inside the writable roots.
	// 在 workspace-write 模式下，命令的 cwd 和每个写目标都必须落在可写根目录内。
	if inv.SandboxPolicy == config.SandboxWorkspaceWrite && len(inv.WritableRoots) > 0 {
		if !pathWithinRoots(cwd, inv.WritableRoots) {
			return nil, tools.NewFatalError(fmt.Sprintf("command blocked: cwd %s is outside writable roots", cwd))
		}
		if analysis.writes {
			var outside []string
			for _, target := range analysis.targets {
				resolved := resolveWriteTarget(target, cwd)
				if !pathWithinRoots(resolved, inv.WritableRoots) {
					outside = append(outside, resolved)
				}
			}
			if len(outside) > 0 {
				return nil, tools.NewFatalError(fmt.Sprintf(
					"command blocked: write target(s) %s outside writable roots %v",
					strings.Join(outside, ", "), inv.WritableRoots))
			}
			if analysis.unresolved {
				return nil, tools.NewFatalError(
					"command blocked: cannot verify write target is inside writable roots " +
						"(variable or dynamic path). Use explicit literal paths under the workspace.")
			}
		}
	}

	// Ask for user approval per the session's approval policy before
	// executing. The callback applies AskForApproval internally (never /
	// on-failure auto-approve) and blocks until the user responds.
	// 执行前按会话审批策略请求用户批准；回调内部应用 AskForApproval
	// （never / on-failure 自动批准），并阻塞等待用户响应。
	if inv.ApprovalCb != nil &&
		!inv.ApprovalCb(tools.ApprovalRequest{
			CallID:   inv.CallID,
			ToolName: inv.ToolName,
			Command:  args.Command,
			Cwd:      cwd,
		}) {
		return nil, tools.NewRespondToModelError("user declined to run this command")
	}

	// Determine the shell and command to run.
	// 确定要运行的 shell 和命令。
	shell, cmdArgs := prepareCommand(args.Command)

	cmd := exec.CommandContext(ctx, shell, cmdArgs...)
	cmd.Dir = cwd

	// Set up environment.
	// 设置环境变量。
	cmd.Env = os.Environ()
	for k, v := range args.Env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, v))
	}

	// Capture output.
	// 捕获输出。
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err = cmd.Run()
	duration := time.Since(start).Milliseconds()

	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, tools.NewFatalError(fmt.Sprintf("failed to execute command: %v", err))
		}
	}

	// Truncate output if too large.
	// 如果输出太大则截断。
	// On Windows the legacy shell emits GBK-encoded text; convert to UTF-8
	// so the model and logs see proper Chinese characters instead of
	// mojibake. PowerShell output is forced to UTF-8 via a command prefix,
	// so this is a safety net for cmd.exe fallback and misbehaving tools.
	// Windows 上旧 shell 会输出 GBK 编码文本；转换为 UTF-8，避免模型与
	// 日志看到乱码。PowerShell 的输出已通过命令前缀强制为 UTF-8，
	// 此处是针对 cmd.exe 兜底路径与不规范工具的安全网。
	stdoutStr := truncateOutput(decodeShellOutput(stdout.Bytes()), 30000)
	stderrStr := truncateOutput(decodeShellOutput(stderr.Bytes()), 10000)

	return &tools.ExecOutput{
		Stdout:     stdoutStr,
		Stderr:     stderrStr,
		Exit:       exitCode,
		DurationMs: duration,
	}, nil
}

// decodeShellOutput converts shell output bytes to a UTF-8 string.
// decodeShellOutput 将 shell 输出字节转换为 UTF-8 字符串。
// On Windows, cmd.exe and Windows PowerShell 5.1 emit GBK (CP936) for the
// system locale when stdout is redirected; a plain string(b) cast produces
// mojibake for Chinese text. If the bytes are not valid UTF-8, try GBK
// decoding and fall back to the raw bytes on failure.
// 在 Windows 上，stdout 被重定向时 cmd.exe 与 Windows PowerShell 5.1 按
// 系统区域设置输出 GBK（CP936）；直接 string(b) 转换会让中文变乱码。
// 如果字节不是有效的 UTF-8，先尝试 GBK 解码，失败则回退为原始字节。
func decodeShellOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(decoded)
	}
	return string(b)
}

// platformInstructions returns OS-specific shell guidance appended to the
// system prompt so the model emits commands the host shell can actually run
// (e.g. without it, models often send Unix commands like "pwd" or "ls" that
// fail on Windows). Windows guidance mirrors codex: the model is steered to
// native PowerShell syntax instead of POSIX commands, because the execution
// shell on Windows is resolved to PowerShell first (cmd.exe only as last
// resort).
// platformInstructions 返回追加到系统提示词的操作系统专属 shell 指引，
// 让模型生成宿主 shell 真正能执行的命令（否则模型常发出 pwd/ls 等在
// Windows 上会失败的 Unix 命令）。Windows 指引与 codex 一致：引导模型
// 使用原生 PowerShell 语法而非 POSIX 命令，因为 Windows 上的执行 shell
// 优先解析为 PowerShell（cmd.exe 仅作最后兜底）。
func platformInstructions() string {
	if runtime.GOOS == "windows" {
		return `# Platform

You are running on Windows. The shell tool executes commands via PowerShell.
- Use PowerShell cmdlets and syntax: Get-ChildItem (ls/dir), Get-Content (cat/type), Remove-Item (rm/del), Copy-Item (cp/copy), Move-Item (mv/move), New-Item (mkdir/touch).
- Prefer -LiteralPath on file cmdlets when paths may contain special characters.
- The shell tool already runs inside PowerShell. Never wrap commands in powershell -Command, pwsh, or cmd /c — the nested invocation mangles quoting and $variables. Call cmdlets directly.
- $() subexpressions, pipes and backtick line continuation work; use double quotes for string interpolation, single quotes for literal strings.
- Start background/GUI processes with Start-Process -WindowStyle Hidden.
- Path separator is backslash (\).
- Tool-call arguments are parsed as JSON, so Windows paths need extra escaping: write every backslash as \\ and every inner double quote as \". Example: {"command": ["Get-Content -LiteralPath \"C:\\Users\\file.md\" -Raw"]}. Unescaped values make the JSON invalid and the call fails.`
	}
	return `# Platform

You are running on a Unix-like system. The shell tool executes commands via sh.`
}

// powershellUTF8Prefix forces UTF-8 output decoding for the PowerShell
// process. Windows PowerShell 5.1 emits native/cmdlet output in the system
// ANSI codepage (GBK on Chinese Windows) when stdout is redirected, producing
// mojibake; setting [Console]::OutputEncoding makes both cmdlet output and
// native command output UTF-8. Wrapped in try/catch because the setter
// throws "handle is invalid" in console-less hosts.
// powershellUTF8Prefix 强制 PowerShell 进程以 UTF-8 输出。stdout 被重定向时
// Windows PowerShell 5.1 按系统 ANSI 代码页（中文 Windows 为 GBK）输出
// 原生命令与 cmdlet 结果，导致中文乱码；设置 [Console]::OutputEncoding 后
// 二者均为 UTF-8。用 try/catch 包裹是因为在无控制台宿主中该属性 setter
// 会抛出 "handle is invalid"。
const powershellUTF8Prefix = `try{[Console]::OutputEncoding=[System.Text.Encoding]::UTF8}catch{}; `

// windowsShell resolves the Windows execution shell once per process:
// PowerShell 7 (pwsh) first, then Windows PowerShell 5.1, then cmd.exe as
// the last resort. This mirrors codex's shell resolution — Windows has no
// POSIX login shell, so the modern shell is preferred and cmd.exe is only
// a fallback. An empty result means "use cmd.exe".
// windowsShell 每进程解析一次 Windows 执行 shell：优先 PowerShell 7（pwsh），
// 其次 Windows PowerShell 5.1，最后以 cmd.exe 兜底。这与 codex 的 shell
// 解析一致——Windows 没有 POSIX 登录 shell，因此优先现代 shell，
// cmd.exe 仅作回退。结果为空表示"使用 cmd.exe"。
var windowsShell = sync.OnceValue(func() string {
	if path, err := exec.LookPath("pwsh.exe"); err == nil {
		return path
	}
	// pwsh not on PATH: check the standard PowerShell 7 install locations.
	// PATH 上没有 pwsh：检查标准 PowerShell 7 安装位置。
	for _, p := range []string{
		`C:\Program Files\PowerShell\7\pwsh.exe`,
		`C:\Program Files\PowerShell\6\pwsh.exe`,
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if path, err := exec.LookPath("powershell.exe"); err == nil {
		return path
	}
	const systemPowerShell = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	if _, err := os.Stat(systemPowerShell); err == nil {
		return systemPowerShell
	}
	return ""
})

// stripNestedPowerShell removes a redundant "powershell ... -Command <cmd>"
// wrapper emitted by the model. The shell tool already executes via
// PowerShell, so keeping the wrapper would make the outer PowerShell parse the
// inner command line as a double-quoted string and expand its $variables
// against the outer (empty) scope before the nested powershell.exe even
// starts — e.g. `Where-Object { $_.FullName }` degrades to `{ .FullName }`
// and `foreach($i ...)` to `foreach( in )`.
// stripNestedPowerShell 移除模型多余的 "powershell ... -Command <cmd>" 包装。
// shell 工具本身已在 PowerShell 中执行，保留包装会让外层 PowerShell 把内层
// 命令行当双引号字符串解析，并在内层 powershell.exe 启动前就按外层（空）
// 作用域展开其 $ 变量——例如 `Where-Object { $_.FullName }` 会退化为
// `{ .FullName }`，`foreach($i ...)` 会退化为 `foreach( in )`。
func stripNestedPowerShell(command []string) []string {
	if len(command) < 2 {
		return command
	}
	prog := strings.ToLower(command[0])
	if idx := strings.LastIndexAny(prog, `/\`); idx >= 0 {
		prog = prog[idx+1:]
	}
	prog = strings.TrimSuffix(prog, ".exe")
	if prog != "powershell" && prog != "pwsh" {
		return command
	}
	for i := 1; i < len(command); i++ {
		flag := strings.ToLower(command[i])
		if flag == "-command" || flag == "-c" {
			if i+1 < len(command) {
				return command[i+1:]
			}
			return command
		}
		if !strings.HasPrefix(flag, "-") {
			// Unexpected positional argument; leave the command untouched.
			// 出现非预期的位置参数；保持原样不动。
			return command
		}
	}
	return command
}

// encodePowerShellCommand encodes a script for -EncodedCommand: Base64 of
// UTF-16LE, which is what PowerShell expects. Encoding bypasses the native
// command line parser entirely, so quotes, $variables and non-ASCII text
// arrive at PowerShell verbatim with a single parse.
// encodePowerShellCommand 将脚本编码为 -EncodedCommand 形式：PowerShell 要求
// 的 UTF-16LE Base64。编码方式完全绕过原生命令行解析器，引号、$ 变量和
// 非 ASCII 文本原样到达 PowerShell，只经一次解析。
func encodePowerShellCommand(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, len(units)*2)
	for i, u := range units {
		b[i*2] = byte(u)
		b[i*2+1] = byte(u >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// prepareCommand converts the command array into a shell invocation.
// prepareCommand 将命令数组转换为 shell 调用。
// On Windows it uses PowerShell -EncodedCommand (resolved by windowsShell,
// cmd.exe /c only as last resort); on Unix it uses sh -c.
// Windows 上使用 PowerShell -EncodedCommand（由 windowsShell 解析，仅作最后
// 兜底时用 cmd.exe /c）；Unix 上使用 sh -c。
func prepareCommand(command []string) (string, []string) {
	if runtime.GOOS == "windows" {
		if ps := windowsShell(); ps != "" {
			script := powershellUTF8Prefix + joinPowerShellCommand(command)
			return ps, []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShellCommand(script)}
		}
		return "cmd.exe", []string{"/c", joinCommand(command)}
	}
	return "sh", []string{"-c", joinCommand(command)}
}

// joinPowerShellCommand joins a command array into a single script string.
// Parts containing spaces or quotes are wrapped in single quotes — PowerShell
// literal strings — with embedded single quotes doubled. Unlike Go's %q this
// survives PowerShell's own parsing (no \" escapes) and keeps $variables literal.
// joinPowerShellCommand 将命令数组拼接为单个脚本字符串。包含空格或引号的
// 部分用单引号包裹（PowerShell 字面量字符串），内嵌单引号翻倍。与 Go 的 %q
// 不同，这种形式能经受 PowerShell 自身的解析（无 \" 转义）且保持 $ 变量字面量。
func joinPowerShellCommand(command []string) string {
	if len(command) == 1 {
		return command[0]
	}
	parts := make([]string, len(command))
	for i, part := range command {
		if containsSpace(part) || strings.ContainsAny(part, `"'`) {
			parts[i] = "'" + strings.ReplaceAll(part, "'", "''") + "'"
		} else {
			parts[i] = part
		}
	}
	return strings.Join(parts, " ")
}

// joinCommand joins a command array into a single shell command string.
// joinCommand 将命令数组连接为单个 shell 命令字符串。
func joinCommand(command []string) string {
	if len(command) == 1 {
		return command[0]
	}
	result := ""
	for i, part := range command {
		if i > 0 {
			result += " "
		}
		// Quote parts that contain spaces.
		// 引用包含空格的部分。
		if containsSpace(part) {
			result += fmt.Sprintf("%q", part)
		} else {
			result += part
		}
	}
	return result
}

func containsSpace(s string) bool {
	for _, c := range s {
		if c == ' ' || c == '\t' {
			return true
		}
	}
	return false
}

// truncateOutput truncates the output string to maxLen characters,
// truncateOutput 将输出字符串截断为 maxLen 个字符，
// keeping the beginning and end.
func truncateOutput(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	half := maxLen / 2
	return s[:half] + "\n... [truncated] ...\n" + s[len(s)-half:]
}

// writeCommands is the set of command names that write to or modify the
// filesystem. It is used by analyzeCommand to enforce the read-only sandbox
// policy. Names are lowercase program basenames (path, drive letter, and
// .exe/.cmd/.bat suffixes stripped).
// writeCommands 是已知会写入或修改文件系统的命令名称集合。
// analyzeCommand 用它强制执行只读沙箱策略。名称为小写的程序 basename
// （去除路径、盘符和 .exe/.cmd/.bat 后缀）。
var writeCommands = map[string]bool{
	// POSIX write/mutate commands.
	"rm":       true,
	"rmdir":    true,
	"mkdir":    true,
	"touch":    true,
	"cp":       true,
	"mv":       true,
	"ln":       true,
	"chmod":    true,
	"chown":    true,
	"chattr":   true,
	"truncate": true,
	"dd":       true,
	"tee":      true,
	"install":  true,
	"mkfifo":   true,
	"mknod":    true,
	// Windows write/mutate commands.
	"del":      true,
	"rd":       true,
	"md":       true,
	"copy":     true,
	"move":     true,
	"replace":  true,
	"xcopy":    true,
	"robocopy": true,
	"attrib":   true,
	"icacls":   true,
	"fsutil":   true,
	"format":   true,
	"diskpart": true,
	// Registry / environment mutations leave the workspace by definition.
	// 注册表/环境变量修改天然在工作区之外。
	"reg":     true,
	"regedit": true,
	"setx":    true,
	// PowerShell cmdlets that write.
	"set-content":       true,
	"out-file":          true,
	"add-content":       true,
	"clear-content":     true,
	"remove-item":       true,
	"new-item":          true,
	"copy-item":         true,
	"move-item":         true,
	"rename-item":       true,
	"export-csv":        true,
	"export-clixml":     true,
	"export-formatdata": true,
	"set-acl":           true,
}

// networkCommands is the set of command names whose primary purpose is
// network access. It is a best-effort heuristic: dedicated tools are caught,
// but generic programs (git, go, npm...) that also use the network are not.
// networkCommands 是主要用途为网络访问的命令名称集合。这是尽力而为的
// 启发式：专用工具会被拦截，但同样会联网的通用程序（git、go、npm...）不会。
var networkCommands = map[string]bool{
	"curl":               true,
	"wget":               true,
	"iwr":                true,
	"irm":                true,
	"invoke-webrequest":  true,
	"invoke-restmethod":  true,
	"start-bitstransfer": true,
	"bitsadmin":          true,
	"ftp":                true,
	"tftp":               true,
	"scp":                true,
	"sftp":               true,
	"ssh":                true,
	"plink":              true,
	"pscp":               true,
	"nc":                 true,
	"ncat":               true,
	"netcat":             true,
	"telnet":             true,
}

// networkMarkers are substrings that indicate network access anywhere in a
// token (e.g. `(New-Object System.Net.WebClient).DownloadFile(...)`).
// networkMarkers 是标记 token 中存在网络访问的子串
// （如 `(New-Object System.Net.WebClient).DownloadFile(...)`）。
var networkMarkers = []string{
	"webclient",
	"downloadfile",
	"downloadstring",
	"uploadfile",
	"uploadstring",
	"httpwebrequest",
	"system.net.sockets",
}

// dynamicExecCommands run their arguments as code, so no static analysis can
// vouch for them. They are treated as writes (fail closed).
// dynamicExecCommands 会把参数当代码执行，静态分析无法为它们背书。
// 按写命令处理（fail closed）。
var dynamicExecCommands = map[string]bool{
	"iex":               true,
	"invoke-expression": true,
}

// commandAnalysis is the sandbox-relevant summary of a shell command.
// commandAnalysis 是 shell 命令中与沙箱相关的分析摘要。
type commandAnalysis struct {
	// writes is true when the command likely writes to the filesystem or
	// executes dynamic code.
	// 命令可能写入文件系统或执行动态代码时为 true。
	writes bool

	// network is true when the command likely performs network access.
	// 命令可能进行网络访问时为 true。
	network bool

	// targets lists path-like write targets extracted from write statements.
	// targets 列出从写语句中提取的类路径写目标。
	targets []string

	// unresolved is true when a write was detected but its target cannot be
	// verified statically (variable or dynamic path).
	// 检测到写操作但无法静态验证其目标（变量或动态路径）时为 true。
	unresolved bool
}

// isWriteCommand reports whether the command likely writes to the filesystem.
// Kept as a thin wrapper for tests and callers that only need the boolean.
// isWriteCommand 返回命令是否可能写入文件系统。作为薄包装保留给只需要
// 布尔结果的测试和调用方。
func isWriteCommand(command []string) bool {
	return analyzeCommand(command).writes
}

// analyzeCommand splits the (possibly single-string, multi-statement) command
// into statements at ; | || && & and newlines — quote-aware — and inspects
// every statement, not just the first token. This closes the bypass where a
// script like `$dir = ...; New-Item ...` slipped through because its first
// token was a variable assignment.
//
// It is still a heuristic: obfuscated scripts (dynamic invocation via
// variables, encoded commands) can evade it. The OS-level sandbox (tier 2)
// is the real boundary; this layer only provides best-effort defense plus
// good UX via precise error messages.
//
// analyzeCommand 将（可能是单字符串多语句的）命令按 ; | || && & 和换行切成
// 语句段（引号感知），并检查每一段——而不只是第一个 token。这堵住了
// `$dir = ...; New-Item ...` 这类因首 token 是变量赋值而绕过检测的脚本。
//
// 它仍是启发式：混淆脚本（通过变量动态调用、编码命令）仍可能绕过。
// OS 级沙箱（第 2 档）才是真正的边界；本层只提供尽力而为的防御，
// 以及通过精确错误信息带来的良好体验。
func analyzeCommand(command []string) commandAnalysis {
	var a commandAnalysis
	if len(command) == 0 {
		return a
	}

	tokens := splitScriptTokens(strings.Join(command, " "))
	isSep := func(t string) bool {
		return t == ";" || t == "|" || t == "||" || t == "&&" || t == "&"
	}

	for i := 0; i < len(tokens); {
		if isSep(tokens[i]) {
			i++
			continue
		}
		// Collect the statement slice up to the next separator.
		// 收集到下一个分隔符为止的语句片段。
		start := i
		for i < len(tokens) && !isSep(tokens[i]) {
			i++
		}
		stmt := tokens[start:i]
		a.merge(analyzeStatement(stmt))
	}
	return a
}

// analyzeStatement inspects one statement of a script.
// analyzeStatement 检查脚本中的一条语句。
func analyzeStatement(stmt []string) commandAnalysis {
	var a commandAnalysis

	prog := programName(stmt[0])
	if writeCommands[prog] {
		a.writes = true
	}
	if networkCommands[prog] {
		a.network = true
	}
	if dynamicExecCommands[prog] {
		a.writes = true
		a.unresolved = true
	}

	// Scan the remaining tokens for redirections, path-like write targets,
	// and network markers. In statements that use -Flag parameters, bare
	// words may be flag values or content (e.g. `Set-Content -Path x 'data'`),
	// so only path-like tokens are collected there; purely positional
	// statements (`del file.txt`) may collect bare words as targets.
	// 扫描其余 token，查找重定向、类路径写目标和网络标记。使用 -Flag 参数的
	// 语句中，裸词可能是参数值或内容（如 `Set-Content -Path x 'data'`），
	// 因此这类语句只收集类路径 token；纯位置参数语句（`del file.txt`）
	// 可以把裸词作为目标收集。
	hasFlags := false
	for _, tok := range stmt[1:] {
		if strings.HasPrefix(tok, "-") {
			hasFlags = true
			break
		}
	}
	redirectTargetPending := false
	for _, tok := range stmt[1:] {
		switch tok {
		case ">", ">>":
			a.writes = true
			redirectTargetPending = true
			continue
		}
		if redirectTargetPending {
			redirectTargetPending = false
			// The token right after > is the redirect target, even if it
			// does not look like a classic path.
			// > 后面的 token 就是重定向目标，即使它不像典型路径。
			a.targets = append(a.targets, stripQuotes(tok))
			continue
		}
		if strings.HasPrefix(tok, "-") {
			// Flags and named parameters are never targets.
			// 标志和命名参数不会是写目标。
			continue
		}
		if isPathLike(tok) {
			clean := stripQuotes(tok)
			if strings.ContainsAny(clean, "$(") {
				// Variable or subexpression target: cannot verify statically.
				// 变量或子表达式目标：无法静态验证。
				if a.writes {
					a.unresolved = true
				}
			} else if a.writes {
				a.targets = append(a.targets, clean)
			}
			continue
		}
		// Quoted non-path tokens ('data', 'some text') are content values,
		// never write targets.
		// 带引号的非类路径 token（'data'、'some text'）是内容值，
		// 不会是写目标。
		if tok != stripQuotes(tok) {
			continue
		}
		// Bare word (no separators) in a purely positional write statement is
		// a path relative to the command cwd — resolvable, so collect it.
		// 纯位置参数写语句中的裸词（无分隔符）是相对命令 cwd 的路径——
		// 可解析，收集。
		if a.writes && !hasFlags && !strings.HasPrefix(tok, "/") {
			a.targets = append(a.targets, tok)
		}
	}

	// Network marker scan (e.g. DownloadFile inside a script).
	// 网络标记扫描（如脚本内嵌的 DownloadFile）。
	for _, tok := range stmt {
		lower := strings.ToLower(stripQuotes(tok))
		for _, marker := range networkMarkers {
			if strings.Contains(lower, marker) {
				a.network = true
			}
		}
	}

	if a.writes && len(a.targets) == 0 && !a.unresolved {
		// A write whose target we could not extract (e.g. `reg add HKCU\...`
		// where the key is not path-like, or a bare `New-Item` with only
		// flags) must fail closed.
		// 无法提取目标的写操作（如 reg add HKCU\... 的键不是类路径，
		// 或只有标志的裸 New-Item）必须 fail closed。
		a.unresolved = true
	}
	return a
}

// merge folds another analysis into this one.
// merge 将另一个分析结果合并进当前结果。
func (a *commandAnalysis) merge(other commandAnalysis) {
	a.writes = a.writes || other.writes
	a.network = a.network || other.network
	a.unresolved = a.unresolved || other.unresolved
	a.targets = append(a.targets, other.targets...)
}

// splitScriptTokens splits a joined command string into tokens. Statement
// separators (; | || && & and newlines) become their own tokens. Splitting is
// quote-aware: quoted segments survive verbatim. Redirection > and >> also
// become standalone tokens.
// splitScriptTokens 将拼接后的命令字符串切分为 token。语句分隔符
// （; | || && & 和换行）成为独立 token。切分是引号感知的：引号内的内容
// 原样保留。重定向 > 和 >> 也成为独立 token。
func splitScriptTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	inSingle, inDouble := false, false

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\'' && !inDouble:
			inSingle = !inSingle
			cur.WriteByte(ch)
		case ch == '"' && !inSingle:
			inDouble = !inDouble
			cur.WriteByte(ch)
		case inSingle || inDouble:
			cur.WriteByte(ch)
		case ch == ';' || ch == '\n' || ch == '\r':
			flush()
			tokens = append(tokens, ";")
		case ch == '|':
			flush()
			if i+1 < len(s) && s[i+1] == '|' {
				tokens = append(tokens, "||")
				i++
			} else {
				tokens = append(tokens, "|")
			}
		case ch == '&':
			flush()
			if i+1 < len(s) && s[i+1] == '&' {
				tokens = append(tokens, "&&")
				i++
			} else {
				tokens = append(tokens, "&")
			}
		case ch == '>':
			flush()
			if i+1 < len(s) && s[i+1] == '>' {
				tokens = append(tokens, ">>")
				i++
			} else {
				tokens = append(tokens, ">")
			}
		case ch == ' ' || ch == '\t':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return tokens
}

// programName normalizes a token into a lowercase program basename used for
// blacklist lookups: quotes, path prefixes, drive letters, and common Windows
// executable suffixes are stripped.
// programName 将 token 规范化为用于黑名单查找的小写程序 basename：
// 去除引号、路径前缀、盘符和常见 Windows 可执行文件后缀。
func programName(tok string) string {
	p := strings.ToLower(stripQuotes(tok))
	if idx := strings.LastIndexAny(p, `/\`); idx >= 0 {
		p = p[idx+1:]
	}
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		p = strings.TrimSuffix(p, suffix)
	}
	return p
}

// stripQuotes removes a single layer of surrounding single or double quotes.
// stripQuotes 去除一层包裹的单引号或双引号。
func stripQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// isPathLike reports whether a token looks like a filesystem path worth
// resolving: absolute Windows paths (backslash or drive letter), ~ paths,
// ./ ../ paths, or slash paths (cmd-style flags like /f /s are excluded).
// isPathLike 判断 token 是否像值得解析的文件系统路径：绝对 Windows 路径
// （反斜杠或盘符）、~ 路径、./ ../ 路径或斜杠路径
// （排除 /f /s 等 cmd 风格标志）。
func isPathLike(tok string) bool {
	t := stripQuotes(tok)
	if t == "" {
		return false
	}
	if strings.Contains(t, `\`) {
		return true
	}
	if len(t) >= 2 && t[1] == ':' && isDriveLetter(t[0]) {
		return true
	}
	if strings.HasPrefix(t, "~") {
		return true
	}
	if strings.HasPrefix(t, "./") || strings.HasPrefix(t, "../") {
		return true
	}
	if strings.Contains(t, "/") {
		// cmd.exe style flags: /f, /s, /q — short and separator-free.
		// cmd.exe 风格标志：/f、/s、/q——短且不含分隔符。
		if strings.HasPrefix(t, "/") && len(t) <= 3 && !strings.Contains(t[1:], "/") {
			return false
		}
		return true
	}
	return false
}

func isDriveLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// resolveWriteTarget resolves a write target against the command cwd: ~
// expands to the user home, relative paths join the cwd, and the result is
// cleaned. The returned path preserves its original case.
// resolveWriteTarget 相对命令 cwd 解析写目标：~ 展开为用户主目录，相对路径
// 拼接 cwd，并清理结果。返回的路径保留原始大小写。
func resolveWriteTarget(target, cwd string) string {
	t := stripQuotes(target)
	if t == "~" || strings.HasPrefix(t, `~\`) || strings.HasPrefix(t, `~/`) {
		if home, err := os.UserHomeDir(); err == nil {
			t = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(t, "~"), `\`))
		}
	}
	if !filepath.IsAbs(t) && !strings.HasPrefix(t, `\`) {
		t = filepath.Join(cwd, t)
	}
	return filepath.Clean(t)
}

// pathWithinRoots reports whether path is inside (or equal to) one of the
// roots. Comparison is case-insensitive and separator-boundary aware, so
// D:\Users1 is correctly rejected for root D:\Users.
// pathWithinRoots 判断 path 是否位于某个 root 之内（或相等）。比较大小写
// 不敏感且带分隔符边界，因此 D:\Users1 不会被 D:\Users 误判为可写。
func pathWithinRoots(path string, roots []string) bool {
	p := normalizeRootPath(path)
	if p == "" {
		return false
	}
	for _, root := range roots {
		r := normalizeRootPath(root)
		if r == "" {
			continue
		}
		if p == r || strings.HasPrefix(p, r+`\`) || strings.HasPrefix(p, r+`/`) {
			return true
		}
	}
	return false
}

// normalizeRootPath cleans and lowercases a path for comparison.
// normalizeRootPath 清理并小写化路径以便比较。
func normalizeRootPath(p string) string {
	if p == "" {
		return ""
	}
	if volume := filepath.VolumeName(p); volume != "" && len(p) == len(volume) {
		// Bare drive like "D:" — keep as-is (cleaned).
		// 裸盘符如 "D:"——原样保留（已清理）。
		return strings.ToLower(filepath.Clean(p))
	}
	return strings.ToLower(filepath.Clean(p))
}
