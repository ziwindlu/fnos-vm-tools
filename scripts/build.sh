#!/usr/bin/env bash
# Cross-compile the single fnvm binary into out/.
#
#   bash scripts/build.sh                # linux/amd64 + linux/arm64（发布目标）
#   bash scripts/build.sh --all          # 追加 darwin/arm64（本地验证）
#   bash scripts/build.sh --version v1.2.3 --commit <sha>
#
# Product names are stable so the release pipeline (ticket 5) can package them
# directly: out/fnvm-<goos>-<goarch>. No tar/zip work happens here.
#
# CGO is disabled (static binary, fnOS/Debian has no glibc-version surprises) and
# the version/commit are injected through -X main.version / -X main.commit.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

export GOPATH="${FNVM_GOPATH:-$REPO_ROOT/../.gopath}"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$GOPATH/build"
export GOFLAGS="${GOFLAGS:--mod=mod}"
export CGO_ENABLED=0
mkdir -p "$GOPATH" "$GOMODCACHE" "$GOCACHE"

if ! command -v go >/dev/null 2>&1; then
	printf 'FAIL: 未找到 go。请安装 Go 1.24+ 并确保在 PATH 中。\n' >&2
	exit 1
fi

VERSION="${FNVM_VERSION:-$(git describe --tags --always --dirty 2>/dev/null || printf 'dev')}"
COMMIT="${FNVM_COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || printf 'unknown')}"
ALL=0

usage() {
	sed -n '2,14p' "$0"
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--all) ALL=1 ;;
	--version)
		[ "$#" -ge 2 ] || {
			printf 'FAIL: --version 需要一个值\n' >&2
			exit 1
		}
		VERSION="$2"
		shift
		;;
	--commit)
		[ "$#" -ge 2 ] || {
			printf 'FAIL: --commit 需要一个值\n' >&2
			exit 1
		}
		COMMIT="$2"
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		printf 'FAIL: 未知参数 %q（可用: --all --version <ver> --commit <sha>）\n' "$1" >&2
		exit 1
		;;
	esac
	shift
done

TARGETS=("linux/amd64" "linux/arm64")
if [ "$ALL" = 1 ]; then
	TARGETS+=("darwin/arm64")
fi

printf '== fnvm 构建 ==\n'
printf '版本: %s  commit: %s  CGO: %s\n' "$VERSION" "$COMMIT" "$CGO_ENABLED"

OUT_DIR="$REPO_ROOT/out"
rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

for target in "${TARGETS[@]}"; do
	GOOS="${target%/*}"
	GOARCH="${target#*/}"
	out="$OUT_DIR/fnvm-$GOOS-$GOARCH"
	printf '  构建 %s/%s → %s\n' "$GOOS" "$GOARCH" "${out#"$REPO_ROOT/"}"
	GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath \
		-ldflags "-s -w -X main.version=$VERSION -X main.commit=$COMMIT" \
		-o "$out" ./cmd/fnvm
done

printf '\n产物:\n'
for target in "${TARGETS[@]}"; do
	GOOS="${target%/*}"
	GOARCH="${target#*/}"
	out="$OUT_DIR/fnvm-$GOOS-$GOARCH"
	size="$(wc -c <"$out" | tr -d ' ')"
	printf '  %-28s %8s bytes\n' "${out#"$REPO_ROOT/"}" "$size"
done
if [ "$ALL" = 1 ]; then
	printf '\n本地验证: ./out/fnvm-darwin-arm64 --help >/dev/null && echo HELP_OK\n'
fi
printf 'BUILD OK\n'
