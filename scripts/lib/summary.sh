#!/usr/bin/env bash
# Shared summary/exit-code logic for scripts/verify.sh.
#
# It lives in its own file so scripts/test-verify-skip.sh can exercise it
# directly: the "SKIP must never look green" rule is part of the acceptance
# contract (LZFW-219 item 2), so it needs a script-level test that goes red when
# the rule is deleted.
#
# fnvm_report_summary <pass> <skip> <allow_skip 0|1> [result line...]
#   prints the summary block and returns:
#     0 — nothing skipped, or skips explicitly accepted by --allow-skip
#     3 — skips present and not accepted (INCOMPLETE)
#   "ALL PASS" is printed only when nothing was skipped at all.

fnvm_report_summary() {
	local pass="$1" skip="$2" allow="$3"
	shift 3
	local line

	printf '\n== 汇总 ==\n'
	for line in "$@"; do
		printf '%s\n' "$line"
	done
	printf '\nPASS: %d 项' "$pass"
	if [ "$skip" -gt 0 ]; then
		printf '，SKIP: %d 项（不计为通过）' "$skip"
	fi
	printf '\n'

	if [ "$skip" -gt 0 ]; then
		if [ "$allow" != "1" ]; then
			printf '结果: INCOMPLETE — %d 项通过，%d 项 SKIP（SKIP 不计为通过；如确认可接受请加 --allow-skip）\n' "$pass" "$skip"
			return 3
		fi
		printf '结果: PASS — %d 项通过，%d 项 SKIP（已由 --allow-skip 接受，SKIP 不计入通过数）\n' "$pass" "$skip"
		return 0
	fi

	printf '结果: PASS — %d 项全部通过，0 项 SKIP\n' "$pass"
	printf 'ALL PASS\n'
	return 0
}
