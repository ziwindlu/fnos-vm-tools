#!/usr/bin/env bash
# 静态校验 .github/workflows/release.yml（本地无 CI 可跑）。
#
# 两道检查都跑：
#   1. actionlint（若已安装）——workflow 语法与表达式；
#   2. YAML 解析 + 关键字段断言（ruby/psych）——触发条件、最小权限、
#      matrix、tag 防护、上传/下载、Release 幂等、无自定义 secret。
#
# 断言步骤不能因为装了 actionlint 就被跳过（actionlint 不检查本项目的发布
# 契约）；缺 ruby+psych 时明确失败，绝不静默通过。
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
	printf 'actionlint: PASS\n'
else
	printf '降级：未找到 actionlint，跳过语法检查；仍会执行 YAML 解析 + 关键字段断言（不是静默通过）。\n'
fi

if ! command -v ruby >/dev/null 2>&1 || ! ruby -ryaml -e '' >/dev/null 2>&1; then
	printf 'FAIL: 环境里没有可用的 ruby+psych YAML 解析器，无法校验发布契约。\n' >&2
	printf '      请安装 ruby（或 actionlint + ruby，两者都会跑；契约断言必须执行）。\n' >&2
	exit 1
fi

ruby "$REPO_ROOT/scripts/check-release-workflow.rb" "$WF"
printf 'workflow 校验: PASS（YAML 解析 + 关键字段断言）\n'
