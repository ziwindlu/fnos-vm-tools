#!/usr/bin/env bash
# 脚本级测试：scripts/verify.sh 的 SKIP 语义（LZFW-219 第 2 条）。
#
# 直接驱动 scripts/lib/summary.sh（verify.sh 使用的同一份汇总逻辑），断言：
#   1. 没有 SKIP → exit 0，尾行是 ALL PASS
#   2. 有 SKIP 且未加 --allow-skip → exit 3，打印 INCOMPLETE，绝不打印 ALL PASS
#   3. 有 SKIP 且加 --allow-skip → exit 0，明确说明跳过项被接受，仍不打印 ALL PASS
#
# 删掉 exit 3 分支，或让 SKIP 场景也能打印 ALL PASS，这个测试必须变红。
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/summary.sh
. "$REPO_ROOT/scripts/lib/summary.sh"

CHECKS=0

ok() {
	CHECKS=$((CHECKS + 1))
	printf '  ok   %s\n' "$1"
}

fail() {
	printf '  FAIL %s\n' "$1" >&2
	exit 1
}

# run_summary 运行一次汇总，设置 $OUT（完整输出）与 $CODE（函数返回值）。
run_summary() {
	local code=0
	OUT="$(fnvm_report_summary "$@")" || code=$?
	CODE="$code"
}

expect_has() {
	case "$OUT" in
	*"$1"*) : ;;
	*) fail "输出应包含 $1；实际输出:\n$OUT" ;;
	esac
}

expect_lacks() {
	case "$OUT" in
	*"$1"*) fail "输出不应包含 $1；实际输出:\n$OUT" ;;
	*) : ;;
	esac
}

tail_line() {
	printf '%s\n' "$OUT" | tail -n 1
}

# --- 1) 全绿：exit 0 + ALL PASS -----------------------------------------
run_summary 9 0 0 "PASS  gofmt -l . 为空" "PASS  go vet ./..."
[ "$CODE" -eq 0 ] || fail "全绿时退出码应为 0，实际 $CODE"
[ "$(tail_line)" = "ALL PASS" ] || fail "全绿时尾行应为 ALL PASS，实际 $(tail_line)"
ok "无 SKIP → exit 0 且尾行 ALL PASS"

# --- 2) 有 SKIP 未接受：exit 3 + INCOMPLETE + 无 ALL PASS ----------------
run_summary 8 1 0 "PASS  gofmt -l . 为空" "SKIP  e2e-tui（tmux 真终端）"
[ "$CODE" -eq 3 ] || fail "有 SKIP 且未 --allow-skip 时退出码应为 3（INCOMPLETE），实际 $CODE"
expect_has "INCOMPLETE"
expect_has "SKIP: 1 项"
expect_lacks "ALL PASS"
ok "有 SKIP（未接受）→ exit 3、尾行 INCOMPLETE、不打印 ALL PASS"

# --- 3) 有 SKIP 已接受：exit 0 + 明确接受 + 无 ALL PASS -----------------
run_summary 8 1 1 "PASS  gofmt -l . 为空" "SKIP  e2e-tui（tmux 真终端）"
[ "$CODE" -eq 0 ] || fail "显式 --allow-skip 时退出码应为 0，实际 $CODE"
expect_has "已由 --allow-skip 接受"
expect_has "SKIP 不计入通过数"
expect_lacks "ALL PASS"
ok "有 SKIP（已接受）→ exit 0、明确标注接受、仍不打印 ALL PASS"

# 反向：SKIP 数量为 0 时 allow-skip 不得改变正常语义（仍打印 ALL PASS）。
run_summary 9 0 1 "PASS  gofmt -l . 为空"
[ "$CODE" -eq 0 ] || fail "无 SKIP 时 --allow-skip 不应改变退出码，实际 $CODE"
[ "$(tail_line)" = "ALL PASS" ] || fail "无 SKIP 时即使 --allow-skip 也应打印 ALL PASS"
ok "无 SKIP + --allow-skip 仍是普通全绿"

printf '\nPASS: %d 项 SKIP 语义断言通过\n' "$CHECKS"
