#!/usr/bin/env bash
# 发布自检：验证 scripts/release.sh 的打包产物，以及 .github/workflows/release.yml
# 的静态契约。不 push、不打 tag、不创建真实 Release、不联网、不需要 sudo。
#
#   bash scripts/release-selftest.sh
#
# 由 scripts/verify.sh 作为一条 gate 调用；也可单独跑。产物写进 mktemp 隔离目录，
# 不会污染仓库的 dist/。环境变量：
#   FNVM_GOPATH  覆盖 Go 缓存目录（默认 ../.gopath）
#   KEEP_E2E=1   失败或主动保留时打印现场目录
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

export GOPATH="${FNVM_GOPATH:-$REPO_ROOT/../.gopath}"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$GOPATH/build"
export GOFLAGS="${GOFLAGS:--mod=mod}"
mkdir -p "$GOPATH" "$GOMODCACHE" "$GOCACHE"

VERSION="v0.0.0-selftest"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/fnvm-release.XXXXXX")"
DIST="$WORK/dist"
FAILED=0
CHECKS=0

cleanup() {
	if [ "$FAILED" -ne 0 ] || [ "${KEEP_E2E:-0}" = "1" ]; then
		printf '\n保留现场: %s\n' "$WORK"
		return
	fi
	rm -rf "$WORK"
}
trap cleanup EXIT

ok() {
	CHECKS=$((CHECKS + 1))
	printf '  ok   %s\n' "$1"
}

fail() {
	FAILED=1
	printf '  FAIL %s\n' "$1" >&2
	exit 1
}

require_file() {
	[ -f "$1" ] || fail "缺少 $1"
}

# sha256sum 在 macOS 上可能不存在，用 shasum 兜底。
sha256_check() {
	local dir="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		(cd "$dir" && sha256sum -c checksums.txt)
	elif command -v shasum >/dev/null 2>&1; then
		(cd "$dir" && shasum -a 256 -c checksums.txt)
	else
		fail "既没有 sha256sum 也没有 shasum，无法校验 checksums.txt"
	fi
}

printf '== 发布自检 ==\n'
require_file scripts/release.sh
require_file scripts/check-release-tag.sh
require_file .github/workflows/release.yml
require_file docs/release.md
require_file LICENSE
require_file README.md

# --- 1) 本地打包：两个架构的 tar.gz + checksums ---------------------------
printf '\n-- bash scripts/release.sh %s（全架构）--\n' "$VERSION"
if ! FNVM_DIST="$DIST" bash scripts/release.sh "$VERSION" >"$WORK/release-all.log" 2>&1; then
	tail -n 30 "$WORK/release-all.log" >&2
	fail "release.sh 执行失败"
fi

for arch in amd64 arm64; do
	pkg="$DIST/fnvm_${VERSION}_linux_${arch}.tar.gz"
	[ -f "$pkg" ] || fail "缺少产物 $pkg"
	ok "产物存在: ${pkg#"$DIST/"}"
done
[ -f "$DIST/checksums.txt" ] || fail "缺少 $DIST/checksums.txt"
ok "产物存在: checksums.txt"

# 包内只允许 fnvm / README.md / LICENSE，且二进制保留可执行位。
for arch in amd64 arm64; do
	pkg="$DIST/fnvm_${VERSION}_linux_${arch}.tar.gz"
	names="$(tar -tzf "$pkg" | sed 's|^\./||' | sort)"
	want="$(printf 'LICENSE\nREADME.md\nfnvm\n')"
	if [ "$names" != "$want" ]; then
		printf '实际包内文件:\n%s\n' "$names" >&2
		fail "$arch 包内容应恰好是 fnvm/README.md/LICENSE"
	fi
	case "$(tar -tvzf "$pkg" | awk '$NF=="fnvm"{print $1}')" in
	-*x*) ok "$arch 包内 fnvm 保留可执行位" ;;
	*) fail "$arch 包内 fnvm 缺少可执行位" ;;
	esac
	# 注意：包内清单必须精确等于 fnvm/README.md/LICENSE 的断言在上面已经覆盖
	# 「不得夹带 out/、.gopath、testdata、dist」——再加一条位于它之后的路径
	# 检查是不可达的死代码（LZFW-219 第 6 条），已删除。
done

printf '\n-- checksums.txt --\n'
cat "$DIST/checksums.txt"
sha256_check "$DIST" >"$WORK/sha-check.log" 2>&1 || {
	tail -n 10 "$WORK/sha-check.log" >&2
	fail "checksums.txt 校验失败"
}
ok "sha256sum -c checksums.txt 通过（$(wc -l <"$DIST/checksums.txt" | tr -d ' ') 项）"

# --- 2) 交叉编译目标、静态链接、版本注入 ----------------------------------
printf '\n-- 二进制元数据 --\n'
for arch in amd64 arm64; do
	extract="$WORK/extract-$arch"
	mkdir -p "$extract"
	tar -xzf "$DIST/fnvm_${VERSION}_linux_${arch}.tar.gz" -C "$extract"
	bin="$extract/fnvm"
	meta="$WORK/meta-$arch.txt"
	go version -m "$bin" >"$meta" 2>&1 || fail "go version -m 无法读取 $arch 二进制"
	for want in "GOOS=linux" "GOARCH=$arch" "CGO_ENABLED=0"; do
		grep -q "$want" "$meta" || {
			cat "$meta" >&2
			fail "$arch 二进制缺少构建信息 $want"
		}
	done
	ok "$arch 二进制目标 GOOS=linux GOARCH=$arch、CGO_ENABLED=0"
	grep -a -q "$VERSION" "$bin" || fail "$arch 二进制未注入版本号 $VERSION"
	ok "$arch 二进制已注入版本号 $VERSION"
	if command -v file >/dev/null 2>&1; then
		if file -b "$bin" | grep -q 'statically linked'; then
			ok "$arch 二进制静态链接（file: statically linked）"
		else
			fail "$arch 二进制不是静态链接: $(file -b "$bin")"
		fi
	fi
done

# --- 3) 幂等：重复执行覆盖 dist/，不残留旧文件 ----------------------------
printf '\n-- 幂等（重复执行）--\n'
touch "$DIST/stale-from-previous-run.txt"
if ! FNVM_DIST="$DIST" bash scripts/release.sh "$VERSION" >"$WORK/release-again.log" 2>&1; then
	tail -n 30 "$WORK/release-again.log" >&2
	fail "release.sh 第二次执行失败"
fi
[ ! -e "$DIST/stale-from-previous-run.txt" ] || fail "重复执行后仍残留旧版本文件"
count="$(find "$DIST" -maxdepth 1 -type f | wc -l | tr -d ' ')"
[ "$count" = "3" ] || fail "重复执行后 dist/ 应只有 3 个文件，实际 $count"
ok "重复执行覆盖 dist/，不残留旧文件（3 个产物）"

# --- 4) 单架构模式（CI matrix 用）与非法参数 ------------------------------
printf '\n-- 单架构模式 --\n'
if ! FNVM_DIST="$WORK/dist-arm64" bash scripts/release.sh "$VERSION" --arch arm64 >"$WORK/release-arm64.log" 2>&1; then
	tail -n 30 "$WORK/release-arm64.log" >&2
	fail "release.sh --arch arm64 执行失败"
fi
[ -f "$WORK/dist-arm64/fnvm_${VERSION}_linux_arm64.tar.gz" ] || fail "单架构模式缺少 arm64 包"
[ ! -f "$WORK/dist-arm64/fnvm_${VERSION}_linux_amd64.tar.gz" ] || fail "单架构模式不应产出 amd64 包"
[ "$(wc -l <"$WORK/dist-arm64/checksums.txt" | tr -d ' ')" = "1" ] || fail "单架构模式 checksums.txt 应只有 1 行"
sha256_check "$WORK/dist-arm64" >/dev/null 2>&1 || fail "单架构模式 checksums.txt 校验失败"
ok "release.sh --arch arm64 只产出 arm64 包与单行校验和"

if FNVM_DIST="$WORK/dist-bad" bash scripts/release.sh "$VERSION" --arch mips >"$WORK/release-bad.log" 2>&1; then
	fail "非法 --arch 应非零退出"
fi
ok "非法 --arch 非零退出"

# --- 5) tag 防护：不存在的版本号必须失败且不创建 tag ---------------------
# 这条锁定 workflow_dispatch 误造 tag 的回归（LZFW-219 第 1 条）：publish 在
# 调用 `gh release create --verify-tag` 之前先跑 scripts/check-release-tag.sh。
printf '\n-- publish tag 防护 --\n'
TAG_REPO="$WORK/tagrepo"
mkdir -p "$TAG_REPO"
(
	cd "$TAG_REPO"
	git init -q
	git config user.email selftest@example.com
	git config user.name selftest
	printf 'x\n' >x
	git add x
	git commit -qm init
	git tag "v0.0.0-selftest"
)
if ! (cd "$TAG_REPO" && bash "$REPO_ROOT/scripts/check-release-tag.sh" "v0.0.0-selftest" >"$WORK/tag-guard-ok.log" 2>&1); then
	cat "$WORK/tag-guard-ok.log" >&2
	fail "已存在的 tag 应校验通过"
fi
ok "已存在的 tag 校验通过"

tags_before="$(cd "$TAG_REPO" && git tag -l | wc -l | tr -d ' ')"
if (cd "$TAG_REPO" && bash "$REPO_ROOT/scripts/check-release-tag.sh" "v9.9.9-nonexistent" >"$WORK/tag-guard-fail.log" 2>&1); then
	fail "不存在的版本号必须非零退出（否则会凭空创建 tag）"
fi
grep -q "没有对应的 git tag" "$WORK/tag-guard-fail.log" || {
	cat "$WORK/tag-guard-fail.log" >&2
	fail "失败信息应说明版本号没有对应 tag"
}
tags_after="$(cd "$TAG_REPO" && git tag -l | wc -l | tr -d ' ')"
[ "$tags_before" = "$tags_after" ] || fail "校验不存在的版本号时不应创建任何 tag（$tags_before -> $tags_after）"
ok "不存在的版本号失败退出，且没有创建任何 tag"

# --- 6) workflow 静态校验（actionlint 或降级路径）------------------------
printf '\n-- workflow 静态校验 --\n'
bash scripts/check-release-workflow.sh || fail "workflow 静态校验失败"
ok "workflow 静态校验通过"

printf '\nPASS: %d 项发布自检全部通过\n' "$CHECKS"
