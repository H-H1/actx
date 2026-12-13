#!/usr/bin/env bash
# 抓取 Git 状态并追加到 HANDOFF.md 的"工作区状态"之外，供人工/智能体参考
set -euo pipefail

OUT="HANDOFF.snapshot.md"
{
  echo "## Git 快照 $(date '+%Y-%m-%d %H:%M')"
  echo
  echo "- 分支：$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo '非 Git 仓库')"
  echo "- HEAD：$(git rev-parse --short HEAD 2>/dev/null || echo '-')"
  echo
  echo "### 修改未提交"
  git status --porcelain 2>/dev/null || true
} > "$OUT"

echo "已写入 $OUT，请把关键内容合并进 HANDOFF.md 的『工作区状态』一节。"