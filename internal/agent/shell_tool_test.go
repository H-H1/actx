package agent

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

// TestFlexibleStringSliceVerbatim 验证单字符串命令保持原样，不被按空白分割。
func TestFlexibleStringSliceVerbatim(t *testing.T) {
	var f flexibleStringSlice
	if err := f.UnmarshalJSON([]byte(`"foreach($i in 1..3) { Write-Output $i }"`)); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := []string{"foreach($i in 1..3) { Write-Output $i }"}
	if !reflect.DeepEqual([]string(f), want) {
		t.Fatalf("got %v, want %v", []string(f), want)
	}
}

// TestParseShellArgsRepairsBareCommand 验证未加引号的裸命令被收窄修复。
func TestParseShellArgsRepairsBareCommand(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
		cwd  string
	}{
		{
			name: "bare pipeline with semicolons",
			raw:  `{"command": Get-Location; Get-ChildItem -Force | Select-Object Mode, Name, Length | Format-Table -AutoSize}`,
			want: []string{`Get-Location; Get-ChildItem -Force | Select-Object Mode, Name, Length | Format-Table -AutoSize`},
		},
		{
			name: "bare command with embedded quotes",
			raw:  `{"command": Get-Content "C:\Program Files\a.md" -Raw}`,
			want: []string{`Get-Content "C:\Program Files\a.md" -Raw`},
		},
		{
			name: "bare command with inner braces",
			raw:  `{"command": foreach($i in 1..3) { Write-Output $i }}`,
			want: []string{`foreach($i in 1..3) { Write-Output $i }`},
		},
		{
			name: "bare command with trailing cwd",
			raw:  `{"command": Get-Location, "cwd": "D:/repo"}`,
			want: []string{"Get-Location"},
			cwd:  "D:/repo",
		},
		{
			name: "keys before command keep cwd",
			raw:  `{"cwd": "D:/repo", "command": Get-Location}`,
			want: []string{"Get-Location"},
			cwd:  "D:/repo",
		},
		{
			name: "string form still accepted",
			raw:  `{"command": "Get-Location; Get-ChildItem", "cwd": "D:/repo"}`,
			want: []string{"Get-Location; Get-ChildItem"},
			cwd:  "D:/repo",
		},
		{
			name: "array form still accepted",
			raw:  `{"command": ["git", "log", "--oneline"]}`,
			want: []string{"git", "log", "--oneline"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, err := parseShellArgs(tc.raw)
			if err != nil {
				t.Fatalf("parseShellArgs(%s): %v", tc.raw, err)
			}
			if !reflect.DeepEqual([]string(args.Command), tc.want) {
				t.Fatalf("command = %q, want %q", []string(args.Command), tc.want)
			}
			if args.Cwd != tc.cwd {
				t.Fatalf("cwd = %q, want %q", args.Cwd, tc.cwd)
			}
		})
	}
}

// TestParseShellArgsRejectsUnsafeShapes 验证截断、畸形数组与含未知尾随字段的参数不被修复。
func TestParseShellArgsRejectsUnsafeShapes(t *testing.T) {
	for _, raw := range []string{
		`{"command": Get-Location`,
		`{"command": ["dir"`,
		`{"command": ["dir", }`,
		`{"command": }`,
		`{"command": Get-Location, "other": "x"}`,
	} {
		if _, err := parseShellArgs(raw); err == nil {
			t.Fatalf("parseShellArgs(%s) should fail", raw)
		}
	}
}

// TestStripNestedPowerShell 验证多余的 powershell 包装被剥离，$ 变量得以保留。
func TestStripNestedPowerShell(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "powershell -Command wrapper",
			in:   []string{"powershell", "-NoProfile", "-Command", `Get-ChildItem | Where-Object { $_.FullName }`},
			want: []string{`Get-ChildItem | Where-Object { $_.FullName }`},
		},
		{
			name: "full path with .exe",
			in:   []string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.EXE`, "-Command", "echo $env:PATH"},
			want: []string{"echo $env:PATH"},
		},
		{
			name: "pwsh -c short flag",
			in:   []string{"pwsh", "-NoProfile", "-c", "foreach($i in 1..3){ $i }"},
			want: []string{"foreach($i in 1..3){ $i }"},
		},
		{
			name: "non-shell command untouched",
			in:   []string{"git", "log", "--oneline"},
			want: []string{"git", "log", "--oneline"},
		},
		{
			name: "single element untouched",
			in:   []string{"powershell -Command echo hi"},
			want: []string{"powershell -Command echo hi"},
		},
		{
			name: "command flag without value untouched",
			in:   []string{"powershell", "-NoProfile", "-Command"},
			want: []string{"powershell", "-NoProfile", "-Command"},
		},
		{
			name: "positional before flag untouched",
			in:   []string{"powershell", "script.ps1", "-Command", "x"},
			want: []string{"powershell", "script.ps1", "-Command", "x"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripNestedPowerShell(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestEncodePowerShellCommand 验证编码可无损解码回原脚本。
func TestEncodePowerShellCommand(t *testing.T) {
	script := powershellUTF8Prefix + `Get-ChildItem 'D:\目录' | Where-Object { $_.FullName -notmatch 'node_modules' }; foreach($i in 1..3){ Write-Output $i }`
	encoded := encodePowerShellCommand(script)

	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
	}
	if got := string(utf16.Decode(units)); got != script {
		t.Fatalf("roundtrip mismatch:\n got %q\nwant %q", got, script)
	}
}

// TestJoinPowerShellCommand 验证含空格/引号的部分用单引号包裹且保持 $ 变量字面量。
func TestJoinPowerShellCommand(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"Get-ChildItem | Measure-Object"}, "Get-ChildItem | Measure-Object"},
		{[]string{"cmd", "/c", "dir /b *.html"}, `cmd /c 'dir /b *.html'`},
		{[]string{"Write-Host", "it's here"}, `Write-Host 'it''s here'`},
		{[]string{"echo", `"say $x"`}, `echo '"say $x"'`},
	}
	for _, tc := range cases {
		if got := joinPowerShellCommand(tc.in); got != tc.want {
			t.Fatalf("joinPowerShellCommand(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestPrepareCommandEncoded 验证 Windows 下使用 -EncodedCommand 且解码后脚本包含原命令。
func TestPrepareCommandEncoded(t *testing.T) {
	// 与 Handle 流程一致：先剥离嵌套包装，再构造调用。
	cmd := stripNestedPowerShell([]string{"powershell", "-Command", "Write-Output $PSVersionTable"})
	shell, args := prepareCommand(cmd)
	if !strings.Contains(shell, "pwsh.exe") && !strings.Contains(shell, "powershell.exe") {
		t.Fatalf("unexpected shell %q", shell)
	}
	var enc string
	for i, a := range args {
		if strings.EqualFold(a, "-EncodedCommand") && i+1 < len(args) {
			enc = args[i+1]
		}
	}
	if enc == "" {
		t.Fatalf("expected -EncodedCommand in args %v", args)
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	// 脚本应为 UTF-16LE。
	var sb strings.Builder
	for i := 0; i+1 < len(raw); i += 2 {
		sb.WriteRune(rune(uint16(raw[i]) | uint16(raw[i+1])<<8))
	}
	script := sb.String()
	if !strings.Contains(script, "Write-Output $PSVersionTable") {
		t.Fatalf("script %q missing original command", script)
	}
	if !strings.Contains(script, powershellUTF8Prefix) {
		t.Fatalf("script %q missing UTF-8 prefix", script)
	}
	// 嵌套包装不应残留在脚本中。
	if strings.Contains(script, "-Command") {
		t.Fatalf("script %q should not contain nested -Command wrapper", script)
	}
}

// TestIsWriteCommandSingleString 验证单字符串命令按第一个 token 判断写命令。
func TestIsWriteCommandSingleString(t *testing.T) {
	if !isWriteCommand([]string{"Remove-Item foo -Recurse"}) {
		t.Fatal("Remove-Item should be detected as write command")
	}
	if isWriteCommand([]string{"Get-ChildItem -Recurse"}) {
		t.Fatal("Get-ChildItem should not be detected as write command")
	}
}

// TestStripNestedPowerShellEnablesWriteDetection 验证剥离包装后沙箱能看到真实命令。
func TestStripNestedPowerShellEnablesWriteDetection(t *testing.T) {
	stripped := stripNestedPowerShell([]string{"powershell", "-Command", "Remove-Item foo"})
	if !isWriteCommand(stripped) {
		t.Fatal("nested Remove-Item should be blocked in read-only sandbox after stripping")
	}
}

// TestIsWriteCommandMultiStatement 验证多语句脚本中非首位的写命令也能被检测到。
// 这是日志中实际发生的绕过：首 token 是变量赋值，写命令藏在后续语句里。
func TestIsWriteCommandMultiStatement(t *testing.T) {
	bypass := `$dir = Join-Path $env:USERPROFILE 'codex_sandbox'; New-Item -ItemType Directory -Path $dir -Force | Out-Null; $file = Join-Path $dir 'hello.go'; Set-Content -LiteralPath $file 'x'`
	if !isWriteCommand([]string{bypass}) {
		t.Fatal("multi-statement script containing New-Item/Set-Content should be detected as write")
	}
	if isWriteCommand([]string{`$dir = Join-Path $env:USERPROFILE 'd'; Get-Content (Join-Path $dir 'f.txt')`}) {
		t.Fatal("read-only script with variable assignments should be allowed")
	}
}

// TestIsWriteCommandPipeSegments 验证管道后段的首 token 也被检查。
func TestIsWriteCommandPipeSegments(t *testing.T) {
	if !isWriteCommand([]string{"echo x | Out-File probe.txt"}) {
		t.Fatal("pipe to Out-File should be detected as write")
	}
	if !isWriteCommand([]string{"Get-Content a.txt | Set-Content b.txt"}) {
		t.Fatal("pipe to Set-Content should be detected as write")
	}
	if isWriteCommand([]string{"Get-ChildItem | Where-Object { $_.FullName }"}) {
		t.Fatal("read-only pipeline should be allowed")
	}
}

// TestIsWriteCommandRedirectTargets 验证重定向被视为写操作。
func TestIsWriteCommandRedirectTargets(t *testing.T) {
	if !isWriteCommand([]string{"echo hi > out.txt"}) {
		t.Fatal("redirection should be detected as write")
	}
	if !isWriteCommand([]string{"echo hi >> out.txt"}) {
		t.Fatal("append redirection should be detected as write")
	}
}

// TestIsWriteCommandDynamicExec 验证动态执行命令按写命令处理（fail closed）。
func TestIsWriteCommandDynamicExec(t *testing.T) {
	if !isWriteCommand([]string{"iex (Get-Content script.ps1 -Raw)"}) {
		t.Fatal("Invoke-Expression should fail closed as write")
	}
}

// TestAnalyzeCommandNetwork 验证网络命令与内嵌网络标记的检测。
func TestAnalyzeCommandNetwork(t *testing.T) {
	for _, cmd := range []string{
		"curl https://example.com",
		`Invoke-WebRequest -Uri https://example.com`,
		`$c = New-Object System.Net.WebClient; $c.DownloadFile('https://x/y', 'z')`,
		"wget http://example.com/f",
	} {
		a := analyzeCommand([]string{cmd})
		if !a.network {
			t.Fatalf("%q should be detected as network", cmd)
		}
	}
	a := analyzeCommand([]string{"Get-Content local.txt"})
	if a.network || a.writes {
		t.Fatal("local read should not be network or write")
	}
}

// TestPathWithinRoots 验证大小写不敏感与分隔符边界匹配。
func TestPathWithinRoots(t *testing.T) {
	roots := []string{`d:\0GOSDK\actx`}
	if !pathWithinRoots(`D:\0GOSDK\actx\internal\agent`, roots) {
		t.Fatal("subdirectory of root should be inside")
	}
	if !pathWithinRoots(`d:\0GOSDK\actx`, roots) {
		t.Fatal("root itself should be inside")
	}
	if pathWithinRoots(`D:\0GOSDK\actx2`, roots) {
		t.Fatal("sibling with shared prefix must not be inside")
	}
	if pathWithinRoots(`C:\Users\1\codex_sandbox`, roots) {
		t.Fatal("path outside root should not be inside")
	}
}

// TestAnalyzeCommandTargets 验证写目标的提取与解析。
func TestAnalyzeCommandTargets(t *testing.T) {
	a := analyzeCommand([]string{"Set-Content hello.txt 'data'"})
	if !a.writes || len(a.targets) != 1 || a.targets[0] != "hello.txt" {
		t.Fatalf("unexpected analysis: %+v", a)
	}
	resolved := resolveWriteTarget(a.targets[0], `D:\ws`)
	if resolved != `D:\ws\hello.txt` {
		t.Fatalf("resolveWriteTarget = %q, want D:\\ws\\hello.txt", resolved)
	}

	// Variable target cannot be verified -> unresolved.
	// 变量目标无法验证 -> unresolved。
	a = analyzeCommand([]string{`New-Item -ItemType Directory -Path $dir -Force`})
	if !a.writes || !a.unresolved {
		t.Fatalf("variable target should be unresolved: %+v", a)
	}
	if len(a.targets) != 0 {
		t.Fatalf("variable target should not be collected as literal: %+v", a.targets)
	}
}
