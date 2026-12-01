#!/usr/bin/env bash
# 发布前校验：版本号必须已经有对应的 git tag。
#
# 背景（LZFW-219 第 1 条）：workflow_dispatch 手动填一个不存在的版本号时，
# `gh release create` 会顺手在默认分支 HEAD 上**新建**一个 tag——这会发布一个
# 指向错误提交的版本。所以发布链路必须拒绝无 tag 的版本号，而不是补一个 tag。
#
# 由 .github/workflows/release.yml 的 publish job 调用；本地也可直接跑：
#   bash scripts/check-release-tag.sh v0.1.0
#
# 退出码：0 = tag 存在；1 = tag 不存在（不创建任何东西）；2 = 用法错误。
set -euo pipefail

VERSION="${1:-}"
if [ -z "$VERSION" ]; then
	printf '用法: %s <version>（例如 v0.1.0）\n' "$0" >&2
	exit 2
fi

# 允许传 v1.2.3 或 refs/tags/v1.2.3，统一成 refs/tags/<version>。
REF="$VERSION"
case "$REF" in
refs/tags/*) : ;;
*) REF="refs/tags/$REF" ;;
esac

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
	printf 'FAIL: 当前目录不是 git 工作区，无法校验 tag %s。\n' "$REF" >&2
	exit 1
fi

if git rev-parse --verify --quiet "$REF" >/dev/null; then
	printf 'tag 存在: %s（%s）\n' "$REF" "$(git rev-parse "$REF^{commit}")"
	exit 0
fi

printf 'FAIL: 版本号 %s 没有对应的 git tag（%s）。\n' "$VERSION" "$REF" >&2
printf '      workflow_dispatch 不会为不存在的版本号创建 tag；请先显式打 tag 并 push：\n' >&2
printf '        git tag %s && git push origin %s\n' "$VERSION" "$VERSION" >&2
printf '      或者改填一个已存在的版本号。\n' >&2
exit 1
