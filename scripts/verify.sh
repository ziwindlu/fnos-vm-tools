#!/usr/bin/env bash
# One-command acceptance run for fnvm.
#
# Runs, in order:
#   gofmt -l . (must be empty) → go vet ./... → go build ./... →
#   go test ./... -count=1 → scripts/e2e-cli.sh → scripts/e2e-tui.sh
#
# Every failing step stops the run with a non-zero exit code and prints the tail
# of that step's log plus the log path. Missing optional dependencies (tmux) are
# reported as SKIP — never as a silent pass — so the summary always says what
# really ran.
#
# The Go module/build caches live inside the workspace (../.gopath) because this
# sandbox cannot write ~/go; a fresh clone works with an empty cache as long as
# the module proxy is reachable. Override with FNVM_GOPATH.
set -euo pipefail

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

printf '\n== 汇总 ==\n'
for line in "${RESULTS[@]}"; do
	printf '%s\n' "$line"
done
printf '\nPASS: %d 项' "$PASS"
if [ "$SKIP" -gt 0 ]; then
	printf '，SKIP: %d 项（已在上方列出原因，不计为通过）' "$SKIP"
fi
printf '\n'
printf 'ALL PASS\n'
