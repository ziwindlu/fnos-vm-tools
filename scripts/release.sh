#!/usr/bin/env bash
# fnvm 发布打包 —— 本地与 CI 共用的唯一打包实现。
#
#   bash scripts/release.sh                       # 版本 = git describe --tags --always --dirty
#   bash scripts/release.sh v0.1.0                # 指定版本（两个架构）
#   bash scripts/release.sh v0.1.0 --arch arm64   # 单架构（CI matrix 用）
#
# 产物（默认 dist/，可用 FNVM_DIST 覆盖）：
#   fnvm_<ver>_linux_amd64.tar.gz
#   fnvm_<ver>_linux_arm64.tar.gz
#   checksums.txt                                # sha256sum -c / shasum -a 256 -c 兼容
#
# 包内只有 fnvm / README.md / LICENSE，二进制保留可执行位。编译复用
# scripts/build.sh（CGO_ENABLED=0、-trimpath、-X main.version/main.commit），
# 这里只做「调用 build.sh + 打包 + 校验和」，不重复实现编译。
#
# 幂等：每次先清空 dist/（或 FNVM_DIST），重复执行不会残留旧版本文件；任何一步
# 失败都以非零退出。不 push、不打 tag、不创建 Release、不需要 sudo。
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

VERSION=""
ARCH="all"
DIST="${FNVM_DIST:-$REPO_ROOT/dist}"

usage() {
	sed -n '2,18p' "$0"
}

fail() {
	printf 'FAIL: %s\n' "$1" >&2
	exit 1
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	-h | --help)
		usage
		exit 0
		;;
	--arch)
		[ "$#" -ge 2 ] || fail "--arch 需要一个值（amd64|arm64|all）"
		ARCH="$2"
		shift
		;;
	--arch=*)
		ARCH="${1#*=}"
		;;
	-*)
		fail "未知参数 $1（可用: [版本号] [--arch amd64|arm64|all]）"
		;;
	*)
		[ -z "$VERSION" ] || fail "多余的参数 $1（版本号只能给一个）"
		VERSION="$1"
		;;
	esac
	shift
done

case "$ARCH" in
amd64 | arm64 | all) ;;
*) fail "--arch 只支持 amd64|arm64|all，实际 $ARCH" ;;
esac

if [ -z "$VERSION" ]; then
	VERSION="$(git describe --tags --always --dirty 2>/dev/null || printf 'dev')"
fi
case "$VERSION" in
"") fail "版本号不能为空" ;;
*/* | *" "*) fail "版本号不能包含空白或斜杠: $VERSION" ;;
esac

if ! command -v go >/dev/null 2>&1; then
	fail "未找到 go。请安装 Go 1.24+ 并确保在 PATH 中。"
fi
if ! command -v tar >/dev/null 2>&1; then
	fail "未找到 tar，无法打包。"
fi

COMMIT="$(git rev-parse --short HEAD 2>/dev/null || printf 'unknown')"

if [ "$ARCH" = "all" ]; then
	ARCHS=("amd64" "arm64")
else
	ARCHS=("$ARCH")
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/fnvm-release.XXXXXX")"
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT

printf '== fnvm 发布打包 ==\n'
printf '版本: %s  commit: %s  架构: %s\n' "$VERSION" "$COMMIT" "$ARCH"

# 编译复用 build.sh：产物是 out/fnvm-linux-<arch>（本脚本不再重复编译逻辑）。
if ! bash scripts/build.sh --version "$VERSION" --commit "$COMMIT" >"$WORK/build.log" 2>&1; then
	tail -n 30 "$WORK/build.log" >&2
	fail "scripts/build.sh 失败"
fi

# 幂等：先清空产物目录，绝不残留旧版本文件。
rm -rf "$DIST"
mkdir -p "$DIST"

for arch in "${ARCHS[@]}"; do
	src="$REPO_ROOT/out/fnvm-linux-$arch"
	[ -f "$src" ] || fail "缺少编译产物 $src"
	stage="$WORK/stage-$arch"
	mkdir -p "$stage"
	cp "$src" "$stage/fnvm"
	cp "$REPO_ROOT/README.md" "$stage/README.md"
	cp "$REPO_ROOT/LICENSE" "$stage/LICENSE"
	# 保留可执行位（cp 会继承；显式 chmod 防止 umask 意外）。
	chmod 0755 "$stage/fnvm"
	tar -czf "$DIST/fnvm_${VERSION}_linux_${arch}.tar.gz" -C "$stage" fnvm README.md LICENSE
	printf '  打包 %s\n' "dist/fnvm_${VERSION}_linux_${arch}.tar.gz"
done

# checksums.txt 必须能直接喂给 sha256sum -c / shasum -a 256 -c。
(
	cd "$DIST"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum fnvm_*.tar.gz >checksums.txt
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 fnvm_*.tar.gz >checksums.txt
	else
		printf 'FAIL: 既没有 sha256sum 也没有 shasum，无法生成校验和\n' >&2
		exit 1
	fi
)

printf '\n产物:\n'
for file in "$DIST"/*.tar.gz; do
	printf '  %-48s %8s bytes\n' "${file#"$DIST/"}" "$(wc -c <"$file" | tr -d ' ')"
done
printf '  %-48s %8s bytes\n' "checksums.txt" "$(wc -c <"$DIST/checksums.txt" | tr -d ' ')"
printf '\n校验: (cd %s && sha256sum -c checksums.txt)\n' "$DIST"
printf 'RELEASE OK\n'
