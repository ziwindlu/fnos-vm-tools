#!/usr/bin/env bash
# One-command acceptance run for fnvm.
#
# Runs, in order:
#   gofmt -l . (must be empty) → go vet ./... → go build ./... →
#   跨平台编译 → go test ./... -count=1 → engine seam 检查 →
#   scripts/e2e-cli.sh → scripts/e2e-tui.sh → scripts/release-selftest.sh
#
# Every failing step stops the run with a non-zero exit code and prints the tail
# of that step's log plus the log path. Missing optional dependencies (tmux) are
# reported as SKIP — never as a silent pass:
#   - the tail line always carries the SKIP count;
#   - the exit code is 3 (INCOMPLETE) unless --allow-skip / FNVM_ALLOW_SKIP=1
#     explicitly accepts those skips. `ALL PASS` is only printed when nothing
#     was skipped, so a CI that looks at exit code or the tail cannot be fooled
#     by a missing tmux.
#
# Exit codes: 0 = every gate passed (or skips explicitly accepted),
#             1 = a gate failed, 3 = completed with skips that were not accepted.
#
# The Go module/build caches live inside the workspace (../.gopath) because this
# sandbox cannot write ~/go; a fresh clone works with an empty cache as long as
# the module proxy is reachable. Override with FNVM_GOPATH.
set -euo pipefail

ALLOW_SKIP="${FNVM_ALLOW_SKIP:-0}"
for arg in "$@"; do
	case "$arg" in
	--allow-skip) ALLOW_SKIP=1 ;;
	-h | --help)
		sed -n '2,22p' "$0"
		exit 0
		;;
	*)
		printf 'FAIL: 未知参数 %q（可用: --allow-skip）\n' "$arg" >&2
		exit 2
		;;
	esac
done

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

export GOPATH="${FNVM_GOPATH:-$REPO_ROOT/../.gopath}"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$GOPATH/build"
export GOFLAGS="${GOFLAGS:--mod=mod}"
mkdir -p "$GOPATH" "$GOMODCACHE" "$GOCACHE"

LOG_DIR="$(mktemp -d "${TMPDIR:-/tmp}/fnvm-verify.XXXXXX")"
FAILED=0
cleanup() {
	if [ "${KEEP_E2E:-0}" = "1" ] || [ "$FAILED" -eq 1 ]; then
		printf '保留现场: %s\n' "$LOG_DIR"
		return
	fi
	rm -rf "$LOG_DIR"
}
trap cleanup EXIT

PASS=0
SKIP=0
RESULTS=()

if ! command -v go >/dev/null 2>&1; then
	printf 'FAIL: 未找到 go。请安装 Go 1.24+ 并确保在 PATH 中。\n' >&2
	exit 1
fi

printf '== fnvm 一键验收 ==\n'
printf '仓库: %s\n' "$REPO_ROOT"
printf '缓存: %s\n\n' "$GOPATH"

# check_fmt prints the files that gofmt would change; empty output = pass.
check_fmt() {
	local offenders
	offenders="$(gofmt -l .)"
	if [ -n "$offenders" ]; then
		printf '%s\n' "$offenders"
		return 1
	fi
}

# check_cross compiles for the other supported platforms; a syscall-only
# assumption that breaks darwin/windows builds must fail this gate.
check_cross() {
	GOOS=darwin GOARCH=arm64 go build ./... || return 1
	GOOS=windows GOARCH=amd64 go build ./... || return 1
}

# check_engine_seams enforces spec §6: the engine must not call the os or exec
# packages directly (only realfs.go may, and it is the FS implementation).
check_engine_seams() {
	local offenders
	offenders="$(grep -rnE '(^|[^[:alnum:]_])(os|exec)\.' internal/engine | grep -v '/realfs.go:' || true)"
	if [ -n "$offenders" ]; then
		printf '%s\n' "$offenders"
		return 1
	fi
}

# step <label> <command...> captures output to its own log.
step() {
	local label="$1"
	shift
	local slug log code
	slug="$(printf '%s' "$label" | tr -c '[:alnum:]' '-')"
	log="$LOG_DIR/$slug.log"
	code=0
	set +e
	"$@" >"$log" 2>&1
	code=$?
	set -e
	if [ "$code" -ne 0 ]; then
		FAILED=1
		printf 'FAIL %s (exit %d)\n\n' "$label" "$code" >&2
		tail -n 40 "$log" >&2 || true
		printf '\n完整日志: %s\n' "$log" >&2
		printf '提示: KEEP_E2E=1 bash scripts/verify.sh 可保留日志目录。\n' >&2
		exit 1
	fi
	if grep -qE '^SKIP' "$log"; then
		SKIP=$((SKIP + 1))
		RESULTS+=("SKIP  $label — $(grep -m1 -E '^SKIP' "$log")")
		printf 'SKIP %s — %s\n' "$label" "$(grep -m1 -E '^SKIP' "$log")"
		return 0
	fi
	PASS=$((PASS + 1))
	RESULTS+=("PASS  $label")
	printf 'PASS %s\n' "$label"
}

step "gofmt -l . 为空" check_fmt
step "go vet ./..." go vet ./...
step "go build ./..." go build ./...
step "跨平台编译（darwin/arm64 + windows/amd64）" check_cross
step "go test ./... -count=1" go test ./... -count=1
step "engine 无直接 os/exec 调用" check_engine_seams
step "e2e-cli（假根 + 假 virsh 全链路）" bash scripts/e2e-cli.sh
step "e2e-tui（tmux 真终端）" bash scripts/e2e-tui.sh
step "发布自检（release.sh 产物 + workflow 静态校验）" bash scripts/release-selftest.sh

printf '\n== 汇总 ==\n'
for line in "${RESULTS[@]}"; do
	printf '%s\n' "$line"
done
printf '\nPASS: %d 项' "$PASS"
if [ "$SKIP" -gt 0 ]; then
	printf '，SKIP: %d 项（不计为通过）' "$SKIP"
fi
printf '\n'

# SKIP 既不计入 PASS，也不能让整体看起来是全绿：默认以退出码 3 结束，
# 只有显式 --allow-skip / FNVM_ALLOW_SKIP=1 才接受这些跳过项并退出 0。
if [ "$SKIP" -gt 0 ]; then
	if [ "$ALLOW_SKIP" != "1" ]; then
		printf '结果: INCOMPLETE — %d 项通过，%d 项 SKIP（SKIP 不计为通过；如确认可接受请加 --allow-skip）\n' "$PASS" "$SKIP"
		exit 3
	fi
	printf '结果: PASS — %d 项通过，%d 项 SKIP（已由 --allow-skip 接受，SKIP 不计入通过数）\n' "$PASS" "$SKIP"
	exit 0
fi
printf '结果: PASS — %d 项全部通过，0 项 SKIP\n' "$PASS"
printf 'ALL PASS\n'

