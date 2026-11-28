package skills

import (
	"strings"
	"testing"
)

// TestSkillsPromptEmpty verifies that an empty skill list yields an empty
// prompt section so callers can skip it.
// TestSkillsPromptEmpty 验证空技能列表返回空段落，调用方可跳过。
func TestSkillsPromptEmpty(t *testing.T) {
	if got := SkillsPrompt(nil); got != "" {
		t.Errorf("SkillsPrompt(nil) = %q, want empty", got)
	}
}

// TestSkillsPromptCatalog verifies the rendered catalog contains the
// wrapping tags, each skill's name/description/absolute path, and the
// progressive-disclosure guidance.
// TestSkillsPromptCatalog 验证渲染结果包含包裹标签、每个技能的
// 名称/描述/绝对路径，以及渐进式披露指引。
func TestSkillsPromptCatalog(t *testing.T) {
	skills := []Skill{
		{
			Name:        "code-review",
			Description: "Review code changes.\nSecond line.",
			Path:        `C:\Users\1\.ACTX\skills\code-review\SKILL.md`,
			Dir:         `C:\Users\1\.ACTX\skills\code-review`,
		},
		{
			Name:        "deploy",
			Description: "Deploy the app.",
			Path:        `C:\Users\1\.ACTX\skills\deploy\SKILL.md`,
			Dir:         `C:\Users\1\.ACTX\skills\deploy`,
		},
	}

	got := SkillsPrompt(skills)

	for _, want := range []string{
		"<skills_instructions>",
		"</skills_instructions>",
		"- code-review: Review code changes. Second line. (file: C:\\Users\\1\\.ACTX\\skills\\code-review\\SKILL.md)",
		"- deploy: Deploy the app. (file: C:\\Users\\1\\.ACTX\\skills\\deploy\\SKILL.md)",
		"SKILL.md",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("SkillsPrompt() missing %q\n got: %s", want, got)
		}
	}
	// Descriptions must be flattened to a single line.
	// 描述必须压成单行。
	if strings.Contains(got, "\nSecond line") {
		t.Errorf("description newline not flattened:\n%s", got)
	}
}
