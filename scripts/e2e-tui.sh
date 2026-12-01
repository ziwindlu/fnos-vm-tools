#!/usr/bin/env bash
# End-to-end test for the fnvm TUI in a real terminal (tmux).
#
# Builds the real binary, drives it in a detached tmux session against a fake
# root (mktemp -d) plus a fake virsh injected through PATH, and asserts what the
# terminal actually shows. It never touches the real /etc/libvirt, never calls
# the real virsh and never uses sudo.
#
# tmux missing -> prints SKIP and exits 0 (the automated teatest suite still
# covers the same screens without a TTY).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# Go caches must live in the workspace: ~/go is not writable in this sandbox.
export GOPATH="${FNVM_GOPATH:-$REPO_ROOT/../.gopath}"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$GOPATH/build"
export GOFLAGS="${GOFLAGS:--mod=mod}"

if ! command -v go >/dev/null 2>&1; then
	printf 'SKIP: 未找到 go，跳过真终端 E2E（安装 Go 1.24+ 后重跑：bash scripts/e2e-tui.sh）\n'
	exit 0
fi

if ! command -v tmux >/dev/null 2>&1; then
	printf 'SKIP: 未安装 tmux，跳过真终端 E2E（自动测试见 go test ./internal/tui/...）\n'
	exit 0
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/fnvm-tui.XXXXXX")"
ROOT="$WORK/root"
QEMU="$ROOT/etc/libvirt/qemu"
READONLY_ROOT="$WORK/readonly-root"
READONLY_QEMU="$READONLY_ROOT/etc/libvirt/qemu"
CANCEL_ROOT="$WORK/cancel-root"
CANCEL_QEMU="$CANCEL_ROOT/etc/libvirt/qemu"
BIN="$WORK/fnvm"
SESSION="fnvm-tui-$$"
PASS=0

# A tmux binary that exists but cannot start a server (for example when the
# caller runs under a process sandbox that denies fork) is an environment
# limitation, not a TUI failure: report SKIP instead of a false negative.
PROBE="${SESSION}-probe"
if ! tmux new-session -d -s "$PROBE" true 2>"$WORK/tmux-probe.err"; then
	printf 'SKIP: tmux 无法创建会话（%s），跳过真终端 E2E\n' "$(tr '\n' ' ' <"$WORK/tmux-probe.err")"
	tmux kill-session -t "$PROBE" >/dev/null 2>&1 || true
	exit 0
fi
tmux kill-session -t "$PROBE" >/dev/null 2>&1 || true

FAILED=0

cleanup() {
	tmux kill-session -t "$SESSION" >/dev/null 2>&1 || true
	if [ "${KEEP_E2E:-0}" = "1" ] || [ "$FAILED" -eq 1 ]; then
		printf '\n保留现场: %s（终端快照: %s/pane.txt）\n' "$WORK" "$WORK"
		return
	fi
	rm -rf "$WORK"
}
trap cleanup EXIT

ok() {
	PASS=$((PASS + 1))
	printf '  ok   %s\n' "$1"
}

fail() {
	FAILED=1
	printf '\n  FAIL %s\n' "$1" >&2
	if [ -f "$WORK/pane.txt" ]; then
		printf -- '--- tmux pane ---\n' >&2
		cat "$WORK/pane.txt" >&2
	fi
	exit 1
}

capture() {
	# -p prints the visible pane; -J joins wrapped lines so assertions on long
	# paths do not depend on the terminal width.
	tmux capture-pane -p -J -t "$SESSION" >"$WORK/pane.txt" 2>/dev/null || true
}

# wait_for <needle> [tries] waits until the visible pane contains needle.
wait_for() {
	local needle="$1" tries="${2:-75}" i
	for i in $(seq 1 "$tries"); do
		capture
		if grep -qF -- "$needle" "$WORK/pane.txt"; then
			return 0
		fi
		sleep 0.2
	done
	fail "等待界面出现 \"$needle\" 超时"
}

# wait_for_absent <needle> [tries] waits until the visible pane no longer
# contains needle (used for negative assertions such as "still not on the
# confirm page").
wait_for_absent() {
	local needle="$1" tries="${2:-25}" i
	for i in $(seq 1 "$tries"); do
		capture
		if ! tmux has-session -t "$SESSION" >/dev/null 2>&1; then
			return 0
		fi
		if ! grep -qF -- "$needle" "$WORK/pane.txt"; then
			return 0
		fi
		sleep 0.2
	done
	fail "界面仍然包含 \"$needle\""
}

send() {
	tmux send-keys -t "$SESSION" "$@"
	sleep 0.4
}

file_sha() {
	if command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		sha256sum "$1" | awk '{print $1}'
	fi
}

# select_vm_ovs filters the list down to vm-ovs and opens its plan page.
select_vm_ovs() {
	send -l "/"
	send -l "vm-ovs"
	send Enter
	wait_for "筛选: vm-ovs"
	send Enter
	wait_for "动作:"
}

start_session() {
	local cmd="$1"
	tmux kill-session -t "$SESSION" >/dev/null 2>&1 || true
	tmux new-session -d -s "$SESSION" -x 110 -y 34 "$cmd"
	sleep 0.3
}

# --- fixture --------------------------------------------------------------

mkdir -p "$QEMU" "$WORK/bin"
cp "$REPO_ROOT"/testdata/fakeroot/etc/libvirt/qemu/*.xml "$QEMU/"

cat >"$WORK/bin/virsh" <<'VIRSH'
#!/bin/sh
printf '%s\n' "$*" >> "$FNVM_VIRSH_LOG"
case "$1" in
net-list)
	cat <<'NETLIST'
 Name      State    Autostart   Persistent
--------------------------------------------------
 default   active   yes         yes
NETLIST
	;;
domstate)
	printf 'shut off\n'
	;;
esac
exit 0
VIRSH
chmod +x "$WORK/bin/virsh"
export FNVM_VIRSH_LOG="$WORK/virsh.log"
export PATH="$WORK/bin:$PATH"
: >"$FNVM_VIRSH_LOG"
rm -rf "$READONLY_ROOT" "$CANCEL_ROOT"
mkdir -p "$READONLY_QEMU" "$CANCEL_QEMU"
cp "$REPO_ROOT"/testdata/fakeroot/etc/libvirt/qemu/*.xml "$CANCEL_QEMU/"
mkdir -p "$READONLY_QEMU"
cp "$REPO_ROOT"/testdata/fakeroot/etc/libvirt/qemu/*.xml "$READONLY_QEMU/"
chmod 0444 "$READONLY_QEMU/vm-ovs.xml"

printf '构建 fnvm ...\n'
go build -o "$BIN" ./cmd/fnvm

SESSION_ENV="PATH=$WORK/bin:$PATH FNVM_VIRSH_LOG=$WORK/virsh.log"

# --- 非 TTY：明确报错并退出 2 --------------------------------------------
set +e
"$BIN" tui </dev/null >"$WORK/nontty.out" 2>"$WORK/nontty.err"
code=$?
set -e
[ "$code" -eq 2 ] || fail "非 TTY 调用 fnvm tui exit=$code，期望 2"
grep -qF "TTY" "$WORK/nontty.err" || fail "非 TTY 报错未说明 TTY"
ok "非 TTY 调用 fnvm tui → exit 2 + 可读提示"

set +e
"$BIN" </dev/null >"$WORK/bare.out" 2>"$WORK/bare.err"
code=$?
set -e
[ "$code" -eq 2 ] || fail "非 TTY 无参数调用 fnvm exit=$code，期望 2"
grep -qF "fnvm" "$WORK/bare.out" || fail "非 TTY 无参数调用未打印帮助"
ok "非 TTY 无参数调用 fnvm → 帮助 + exit 2"

# --- 无参数 + TTY 自动进入 TUI -------------------------------------------
printf '真终端：无参数 fnvm 自动进入 TUI ...\n'
start_session "env $SESSION_ENV $BIN --root $ROOT"
wait_for "↑↓/jk 选择"
wait_for "Windows 11 LTSC"
ok "无参数 + TTY：自动进入 TUI 列表页"
send q
wait_for_absent "↑↓/jk 选择"

# --- 主流程：列表 → 计划 → 确认 → 执行 → 结果 ---------------------------
printf '真终端：完整 NAT 切换流程 ...\n'
start_session "env $SESSION_ENV $BIN tui --root $ROOT"
wait_for "标题"
wait_for "域名称"
wait_for "Windows 11 LTSC"
wait_for "当前网卡类型"
ok "列表页：标题/域名称/状态/当前网卡类型 列名与本机 VM"

select_vm_ovs
wait_for "bridge → network=default"
wait_for "--- a/vm-ovs.xml"
ok "计划页：原因摘要 + 统一 diff + 动作清单"

send Enter
wait_for "y 执行"
wait_for "目标文件:"
wait_for "将写入的备份:"
ok "确认页：目标文件 / 备份路径 / y-n 键位"

send y
wait_for "结果:"
wait_for "已切换为 network=default"
wait_for "fnvm rollback vm-ovs --backup"
ok "执行 → 结果页：变更摘要与可复制的回滚命令"

grep -q "network='default'" "$QEMU/vm-ovs.xml" || fail "vm-ovs.xml 未写入 network='default'"
grep -q "type='network'" "$QEMU/vm-ovs.xml" || fail "vm-ovs.xml 未改写为 interface type='network'"
if grep -q "virtualport" "$QEMU/vm-ovs.xml"; then
	fail "vm-ovs.xml 仍残留 OVS virtualport"
fi
ls "$QEMU"/fnvm-backups/vm-ovs.*.xml >/dev/null 2>&1 || fail "未生成备份文件"
grep -q "define $QEMU/vm-ovs.xml" "$FNVM_VIRSH_LOG" || fail "假 virsh 未收到 define 调用"
ok "磁盘与 virsh：XML 已切换、OVS 块已移除、备份落盘、define 被调用"

# --- 同一假根：TUI 与 CLI 两套入口结果一致（sha256 可对齐）----------------
printf '真终端：CLI 与 TUI 结果对齐 ...\n'
tmux kill-session -t "$SESSION" >/dev/null 2>&1 || true
tui_sha="$(file_sha "$QEMU/vm-ovs.xml")"
"$BIN" rollback vm-ovs --root "$ROOT" --no-virsh </dev/null >"$WORK/cli-rollback.out" 2>&1 ||
	fail "同一假根上 CLI rollback 失败: $(cat "$WORK/cli-rollback.out")"
rollback_sha="$(file_sha "$QEMU/vm-ovs.xml")"
[ "$rollback_sha" != "$tui_sha" ] || fail "rollback 未把 XML 恢复到原始内容"
"$BIN" apply vm-ovs --root "$ROOT" --no-virsh --yes </dev/null >"$WORK/cli-apply.out" 2>&1 ||
	fail "同一假根上 CLI apply 失败: $(cat "$WORK/cli-apply.out")"
cli_sha="$(file_sha "$QEMU/vm-ovs.xml")"
[ "$cli_sha" = "$tui_sha" ] || fail "CLI apply 与 TUI apply 写出的 XML sha256 不一致: $cli_sha vs $tui_sha"
ok "同一假根：TUI apply 与 CLI apply 的 XML sha256 一致，rollback 恢复原文件"

# --- 取消路径 n：不写盘 --------------------------------------------------
printf '真终端：取消路径 ...\n'
before_sha="$(shasum -a 256 "$CANCEL_QEMU/vm-ovs.xml" 2>/dev/null || sha256sum "$CANCEL_QEMU/vm-ovs.xml")"
start_session "env $SESSION_ENV $BIN tui --root $CANCEL_ROOT"
wait_for "↑↓/jk 选择"
select_vm_ovs
send Enter
wait_for "y 执行"
send n
wait_for "enter 继续"
wait_for_absent "y 执行"
after_sha="$(shasum -a 256 "$CANCEL_QEMU/vm-ovs.xml" 2>/dev/null || sha256sum "$CANCEL_QEMU/vm-ovs.xml")"
[ "$before_sha" = "$after_sha" ] || fail "取消路径改动了 vm-ovs.xml"
[ ! -d "$CANCEL_QEMU/fnvm-backups" ] || fail "取消路径创建了备份目录"
ok "确认页 n → 回到计划页，未写盘、未备份"
send q
wait_for_absent "enter 继续"

# --- 非 root / 不可写：计划页只读降级 ------------------------------------
if [ "$(id -u)" -eq 0 ]; then
	printf '  SKIP 当前以 root 运行，chmod 0444 仍可写，跳过不可写降级断言\n'
else
	printf '真终端：不可写降级 ...\n'
	start_session "env $SESSION_ENV $BIN tui --root $READONLY_ROOT"
	wait_for "↑↓/jk 选择"
	select_vm_ovs
	wait_for "需要 sudo"
	wait_for "sudo fnvm apply vm-ovs"
	readonly_before="$(shasum -a 256 "$READONLY_QEMU/vm-ovs.xml" 2>/dev/null || sha256sum "$READONLY_QEMU/vm-ovs.xml")"
	send Enter # 必须被拦下，不进入确认页
	wait_for "需要 root 权限"
	wait_for_absent "y 执行"
	readonly_after="$(shasum -a 256 "$READONLY_QEMU/vm-ovs.xml" 2>/dev/null || sha256sum "$READONLY_QEMU/vm-ovs.xml")"
	[ "$readonly_before" = "$readonly_after" ] || fail "不可写降级仍改动了文件"
	[ ! -d "$READONLY_QEMU/fnvm-backups" ] || fail "不可写降级仍创建了备份"
	ok "不可写：计划页显示需要 sudo，enter 被拦下，未发起写操作"
	send q
	wait_for_absent "需要 sudo"
fi

tmux kill-session -t "$SESSION" >/dev/null 2>&1 || true
printf '\nPASS: %d 项断言全部通过\n' "$PASS"
