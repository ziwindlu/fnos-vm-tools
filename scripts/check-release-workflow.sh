#!/usr/bin/env bash
# 静态校验 .github/workflows/release.yml（本地无 CI 可跑）。
#
# 优先用 actionlint；没有 actionlint 时**明确降级**为 YAML 解析 + 关键字段断言
# （ruby + psych）。两边都不可用时以非零退出并说明，绝不静默通过。
#
#   bash scripts/check-release-workflow.sh [workflow.yml]
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WF="${1:-$REPO_ROOT/.github/workflows/release.yml}"

if [ ! -f "$WF" ]; then
	printf 'FAIL: 找不到 workflow 文件 %s\n' "$WF" >&2
	exit 1
fi

if command -v actionlint >/dev/null 2>&1; then
	printf '校验器: actionlint（%s）\n' "$(actionlint --version 2>/dev/null | head -n 1 || printf 'version unknown')"
	actionlint "$WF"
	printf 'workflow 校验: PASS（actionlint）\n'
	exit 0
fi

printf '降级：未找到 actionlint，改用 YAML 解析 + 关键字段断言（解析器 ruby/psych），不是静默通过。\n'
if ! command -v ruby >/dev/null 2>&1 || ! ruby -ryaml -e '' >/dev/null 2>&1; then
	printf 'FAIL: 环境里既没有 actionlint，也没有可用的 ruby+psych YAML 解析器。\n' >&2
	printf '      请安装 actionlint（推荐）或 ruby 后重跑；本检查不会静默通过。\n' >&2
	exit 1
fi

ruby "$REPO_ROOT/scripts/check-release-workflow.rb" "$WF"
printf 'workflow 校验: PASS（降级路径：YAML 解析 + 关键字段断言）\n'
