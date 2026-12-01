#!/usr/bin/env bash
# End-to-end test for the fnvm write path.
#
# Builds the real binary and runs the whole list → plan → apply → verify →
# rollback chain against a fake root (mktemp -d) with a fake virsh injected
# through PATH. It never touches the real /etc/libvirt, never calls the real
# virsh and never uses sudo.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# Go caches must live in the workspace: ~/go is not writable in this sandbox.
export GOPATH="${FNVM_GOPATH:-$REPO_ROOT/../.gopath}"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$GOPATH/build"
export GOFLAGS="${GOFLAGS:--mod=mod}"

if ! command -v go >/dev/null 2>&1; then
	printf 'SKIP: 未找到 go，跳过 CLI E2E（安装 Go 1.24+ 后重跑：bash scripts/e2e-cli.sh）\n'
	exit 0
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/fnvm-e2e.XXXXXX")"
ROOT="$WORK/root"
QEMU="$ROOT/etc/libvirt/qemu"
NET_CONF="$ROOT/etc/libvirt/qemu/networks"
CFG="$WORK/cfg"
BIN="$WORK/fnvm"
PATH="$WORK/bin:$PATH"
export PATH

PASS=0
FAIL=0
FAILED=0

cleanup() {
	if [ "${KEEP_E2E:-0}" = "1" ] || [ "$FAILED" -eq 1 ]; then
		printf '\n保留现场: %s（stdout: %s/out.txt, stderr: %s/err.txt）\n' "$WORK" "$WORK" "$WORK"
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
	FAIL=$((FAIL + 1))
	FAILED=1
	printf '\n  FAIL %s\n' "$1" >&2
	if [ -f "$WORK/out.txt" ]; then
		printf -- '--- stdout ---\n' >&2
		cat "$WORK/out.txt" >&2
		printf -- '--- stderr ---\n' >&2
		cat "$WORK/err.txt" >&2
	fi
	exit 1
}

sha() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

mtime() {
	if stat -f %m "$1" >/dev/null 2>&1; then
		stat -f %m "$1"
	else
		stat -c %Y "$1"
	fi
}

backup_count() {
	local dir="$QEMU/fnvm-backups"
	if [ ! -d "$dir" ]; then
		echo 0
		return
	fi
	find "$dir" -maxdepth 1 -name '*.xml' -type f | wc -l | tr -d ' '
}

# expect_exit <code> <cmd...>: runs with /dev/null stdin so TTY checks are
# deterministic, capturing output for later assertions.
expect_exit() {
	local want="$1"
	shift
	set +e
	"$@" </dev/null >"$WORK/out.txt" 2>"$WORK/err.txt"
	local got=$?
	set -e
	if [ "$got" -ne "$want" ]; then
		fail "期望退出码 $want，实际 $got: $*"
	fi
	ok "$* => exit $got"
}

assert_contains() {
	local file="$1" want="$2" label="$3"
	if ! grep -Fq -- "$want" "$file"; then
		fail "$label 缺少 \"$want\""
	fi
}

assert_not_contains() {
	local file="$1" unwanted="$2" label="$3"
	if grep -Fq -- "$unwanted" "$file"; then
		fail "$label 不应包含 \"$unwanted\""
	fi
}

write_fake_virsh() {
	mkdir -p "$WORK/bin"
	cat >"$WORK/bin/virsh" <<'VIRSH'
#!/bin/sh
set +e
WORK="$(cd "$(dirname "$0")/.." && pwd)"
CFG="$WORK/cfg"
printf '%s\n' "$*" >> "$WORK/virsh.log"
bump() {
	cfile="$CFG/.count-$1"
	n=0
	[ -f "$cfile" ] && n=$(cat "$cfile")
	n=$((n + 1))
	printf '%s' "$n" > "$cfile"
	echo "$n"
}
limit() {
	[ -f "$CFG/$1" ] && cat "$CFG/$1" || echo 0
}
case "$1" in
net-list)
	if [ -f "$CFG/netlist_after" ] && [ -f "$CFG/net-defined" ]; then
		cat "$CFG/netlist_after"
	else
		cat "$CFG/netlist"
	fi
	;;
domstate)
	cat "$CFG/domstate"
	;;
net-define)
	touch "$CFG/net-defined"
	;;
define)
	n=$(bump define)
	if [ "$n" -le "$(limit define_fail)" ]; then
		exit 1
	fi
	;;
net-start)
	n=$(bump net-start)
	if [ "$n" -le "$(limit netstart_fail)" ]; then
		exit 1
	fi
	;;
net-autostart)
	;;
*)
	;;
esac
exit 0
VIRSH
	chmod +x "$WORK/bin/virsh"
}

reset_env() {
	rm -rf "$ROOT" "$CFG" "$WORK/virsh.log"
	mkdir -p "$QEMU" "$CFG" "$WORK/bin"
	cat >"$QEMU/vm-ovs.xml" <<'XML'
<domain type='kvm'>
  <name>vm-ovs</name>
  <uuid>11111111-1111-1111-1111-111111111111</uuid>
  <title>Windows 11 LTSC</title>
  <devices>
    <interface type='bridge'>
      <mac address='ba:c6:8a:28:bb:f4'/>
      <source bridge='enp9s0-ovs'/>
      <virtualport type='openvswitch'>
        <parameters interfaceid='5f7d0f7c-0000-4000-8000-000000000001'/>
      </virtualport>
      <model type='virtio'/>
      <address type='pci' domain='0x0000' bus='0x01' slot='0x00' function='0x0'/>
    </interface>
  </devices>
</domain>
XML
	cp "$QEMU/vm-ovs.xml" "$WORK/orig.xml"
	printf 'shut off\n' >"$CFG/domstate"
	printf '0\n' >"$CFG/define_fail"
	printf '0\n' >"$CFG/netstart_fail"
	cat >"$CFG/netlist" <<'NETLIST'
 Name      State    Autostart   Persistent
--------------------------------------------------
 default   active   yes         yes
NETLIST
	rm -f "$CFG/netlist_after" "$CFG/net-defined"
}

assert_rewritten() {
	local file="$1"
	assert_contains "$file" "<interface type='network'>" "写回后的 XML"
	assert_contains "$file" "<source network='default'/>" "写回后的 XML"
	assert_contains "$file" "<mac address='ba:c6:8a:28:bb:f4'/>" "写回后的 XML"
	assert_not_contains "$file" "virtualport" "写回后的 XML"
	assert_not_contains "$file" "enp9s0-ovs" "写回后的 XML"
}

printf '== 构建 ==\n'
go build -o "$BIN" ./cmd/fnvm
ok "go build ./cmd/fnvm"

write_fake_virsh

# ---------------------------------------------------------------------------
printf '\n== 只读：list / plan ==\n'
reset_env
expect_exit 0 "$BIN" list --root "$ROOT" --no-virsh
assert_contains "$WORK/out.txt" "vm-ovs" "list"
assert_contains "$WORK/out.txt" "Windows 11 LTSC" "list"
assert_contains "$WORK/out.txt" "bridge" "list"

expect_exit 0 "$BIN" plan vm-ovs --root "$ROOT" --no-virsh
assert_contains "$WORK/out.txt" "--- a/vm-ovs.xml" "plan"
assert_contains "$WORK/out.txt" "<source network='default'/>" "plan"
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "plan 不应修改文件"
fi
ok "plan 只读"

# ---------------------------------------------------------------------------
printf '\n== apply（--no-virsh）：写回 + 备份 + 幂等 + rollback ==\n'
reset_env
expect_exit 0 "$BIN" apply vm-ovs --root "$ROOT" --no-virsh --yes
assert_rewritten "$QEMU/vm-ovs.xml"
ok "apply 后 XML 为 interface type='network' + source network='default'，无 virtualport"

load_backups() {
	shopt -s nullglob
	BACKUPS=("$QEMU"/fnvm-backups/*.xml)
	shopt -u nullglob
}
load_backups
if [ "${#BACKUPS[@]}" -ne 1 ]; then
	fail "应有且只有 1 个备份，实际 ${#BACKUPS[@]}"
fi
BACKUP="${BACKUPS[0]}"
if ! cmp -s "$BACKUP" "$WORK/orig.xml"; then
	fail "备份内容必须与原文件逐字节一致"
fi
if ! printf '%s' "$BACKUP" | grep -Eq 'vm-ovs\.[0-9]{8}T[0-9]{6}Z\.xml$'; then
	fail "备份文件名格式不符: $BACKUP"
fi
ok "备份存在、逐字节等于改动前、命名符合 <domain>.<UTC>.xml"

SHA_AFTER_APPLY="$(sha "$QEMU/vm-ovs.xml")"
MTIME_AFTER_APPLY="$(mtime "$QEMU/vm-ovs.xml")"
COUNT_AFTER_APPLY="$(backup_count)"
printf '0\n' >"$CFG/define_fail"
expect_exit 0 "$BIN" apply vm-ovs --root "$ROOT" --no-virsh --yes --json
assert_contains "$WORK/out.txt" '"changed": false' "第二次 apply"
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$SHA_AFTER_APPLY" ]; then
	fail "幂等 apply 不应改变文件内容"
fi
if [ "$(mtime "$QEMU/vm-ovs.xml")" != "$MTIME_AFTER_APPLY" ]; then
	fail "幂等 apply 不应改变文件 mtime"
fi
if [ "$(backup_count)" != "$COUNT_AFTER_APPLY" ]; then
	fail "幂等 apply 不应新增备份"
fi
ok "第二次 apply 无副作用（内容/mtime/备份数不变，changed=false）"

expect_exit 0 "$BIN" rollback vm-ovs --root "$ROOT" --no-virsh
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "rollback 后应与原始文件 sha256 一致"
fi
ok "rollback 后与原始文件 sha256 一致"

# ---------------------------------------------------------------------------
printf '\n== apply（假 virsh 经 PATH 注入）：调用顺序 ==\n'
reset_env
cat >"$CFG/netlist" <<'NETLIST'
 Name      State    Autostart   Persistent
--------------------------------------------------
 default   inactive  no          yes
NETLIST
expect_exit 0 "$BIN" apply vm-ovs --root "$ROOT" --yes
assert_rewritten "$QEMU/vm-ovs.xml"
DEFINE_LINE="$(awk -v pat="define $QEMU/vm-ovs.xml" 'index($0, pat) { print NR; exit 0 }' "$WORK/virsh.log")"
START_LINE="$(awk -v pat="net-start default" 'index($0, pat) { print NR; exit 0 }' "$WORK/virsh.log")"
if [ -z "$DEFINE_LINE" ] || [ -z "$START_LINE" ] || [ "$DEFINE_LINE" -ge "$START_LINE" ]; then
	fail "virsh 调用顺序应为 define 先于 net-start（define=$DEFINE_LINE start=$START_LINE）"
fi
if ! grep -Fq 'net-autostart default' "$WORK/virsh.log"; then
	fail "应调用 net-autostart default"
fi
ok "define → net-start → net-autostart，参数被完整记录"

expect_exit 0 "$BIN" rollback vm-ovs --root "$ROOT"
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "带 virsh 的 rollback 后应与原始文件一致"
fi
LAST_DEFINE="$(awk -v pat="define $QEMU/vm-ovs.xml" 'index($0, pat) { n = NR } END { print n }' "$WORK/virsh.log")"
if [ -z "$LAST_DEFINE" ]; then
	fail "rollback 应调用 virsh define"
fi
ok "rollback 走原子写 + sha256 校验 + virsh define"

# ---------------------------------------------------------------------------
printf '\n== net ensure ==\n'
reset_env
cat >"$CFG/netlist" <<'NETLIST'
 Name      State    Autostart   Persistent
--------------------------------------------------
 default   inactive  no          yes
NETLIST
expect_exit 0 "$BIN" net ensure --root "$ROOT"
if ! grep -Fq 'net-start default' "$WORK/virsh.log" || ! grep -Fq 'net-autostart default' "$WORK/virsh.log"; then
	fail "net ensure 应 net-start + net-autostart"
fi
ok "inactive → net-start + net-autostart"

reset_env
expect_exit 0 "$BIN" net ensure --root "$ROOT" --json
assert_contains "$WORK/out.txt" '"changed": false' "net ensure 已就绪"
ok "已就绪 → 跳过（changed=false）"

# ---------------------------------------------------------------------------
printf '\n== 退出码 3：前置条件拒绝 ==\n'
reset_env
expect_exit 3 "$BIN" apply vm-ovs --root "$ROOT" --no-virsh
assert_contains "$WORK/err.txt" "--yes" "非 TTY 拒绝"
ok "非 TTY 且未加 --yes → exit 3"

reset_env
printf 'running\n' >"$CFG/domstate"
expect_exit 3 "$BIN" apply vm-ovs --root "$ROOT" --yes
ok "VM running 未加 --force → exit 3"

reset_env
printf 'running\n' >"$CFG/domstate"
expect_exit 0 "$BIN" apply vm-ovs --root "$ROOT" --yes --force
assert_contains "$WORK/out.txt" "下次启动生效" "运行中 --force"
ok "VM running + --force → exit 0 且提示下次启动生效"

reset_env
printf ' Name      State    Autostart   Persistent\n--------------------------------------------------\n' >"$CFG/netlist"
expect_exit 3 "$BIN" apply vm-ovs --root "$ROOT" --yes
assert_contains "$WORK/err.txt" "--create-default-network" "default 未定义"
ok "default 未定义且未加 --create-default-network → exit 3"

# 无权限写入：libvirt 目录真实不可写（EACCES）。以 root 运行时 chmod 555 不生效，
# 该断言跳过，单元测试 TestApplyBackupPermissionDenied 仍覆盖同一契约。
if [ "$(id -u)" -eq 0 ]; then
	printf '  SKIP 以 root 运行：chmod 555 不会产生 EACCES\n'
else
	reset_env
	PERM_ROOT="$WORK/permroot"
	mkdir -p "$PERM_ROOT/etc/libvirt/qemu"
	cp "$QEMU/vm-ovs.xml" "$PERM_ROOT/etc/libvirt/qemu/vm-ovs.xml"
	chmod 644 "$PERM_ROOT/etc/libvirt/qemu/vm-ovs.xml"
	chmod 555 "$PERM_ROOT/etc/libvirt/qemu"
	expect_exit 3 "$BIN" apply vm-ovs --root "$PERM_ROOT" --no-virsh --yes
	assert_contains "$WORK/err.txt" "sudo fnvm apply vm-ovs" "无权限提示"
	if [ "$(sha "$PERM_ROOT/etc/libvirt/qemu/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
		fail "无权限时不应改动原文件"
	fi
	if [ -d "$PERM_ROOT/etc/libvirt/qemu/fnvm-backups" ]; then
		fail "无权限时不应创建备份目录"
	fi
	chmod 755 "$PERM_ROOT/etc/libvirt/qemu"
	ok "libvirt 目录不可写 → exit 3 + sudo 提示，且未写盘"
fi

# ---------------------------------------------------------------------------
printf '\n== --create-default-network ==\n'
reset_env
printf ' Name      State    Autostart   Persistent\n--------------------------------------------------\n' >"$CFG/netlist"
printf ' Name      State    Autostart   Persistent\n--------------------------------------------------\n default   inactive  no          yes\n' >"$CFG/netlist_after"
expect_exit 0 "$BIN" apply vm-ovs --root "$ROOT" --yes --create-default-network
if [ ! -f "$NET_CONF/default.xml" ]; then
	fail "应写入 $NET_CONF/default.xml"
fi
assert_contains "$NET_CONF/default.xml" "<forward mode='nat'/>" "标准 NAT 定义"
assert_contains "$NET_CONF/default.xml" "192.168.122.1" "标准 NAT 定义"
for want in "net-define $NET_CONF/default.xml" "net-start default" "net-autostart default"; do
	if ! grep -Fq -- "$want" "$WORK/virsh.log"; then
		fail "缺少 virsh 调用: $want"
	fi
done
ok "写入标准 NAT 定义并 net-define → net-start → net-autostart"

# ---------------------------------------------------------------------------
printf '\n== 退出码 4：状态冲突 ==\n'
reset_env
expect_exit 4 "$BIN" apply vm-ovs --root "$ROOT" --no-virsh --yes --expect-sha256 0000000000000000000000000000000000000000000000000000000000000000
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "状态冲突时不应覆盖文件"
fi
ok "--expect-sha256 不匹配 → exit 4，且不写盘"

# ---------------------------------------------------------------------------
printf '\n== 退出码 2：无备份可回滚 ==\n'
reset_env
expect_exit 2 "$BIN" rollback vm-ovs --root "$ROOT" --no-virsh
assert_contains "$WORK/err.txt" "备份" "无备份提示"
ok "无备份 → exit 2"

# ---------------------------------------------------------------------------
printf '\n== 退出码 1：define 失败自动回滚 ==\n'
reset_env
printf '1\n' >"$CFG/define_fail"
expect_exit 1 "$BIN" apply vm-ovs --root "$ROOT" --yes
assert_contains "$WORK/err.txt" "已自动回滚" "define 失败回滚"
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "define 失败后应恢复原 XML"
fi
DEFINES="$(awk -v pat="define $QEMU/vm-ovs.xml" 'index($0, pat) { n++ } END { print n + 0 }' "$WORK/virsh.log")"
if [ "$DEFINES" -ne 2 ]; then
	fail "define 应被调用 2 次（失败 + 回滚），实际 $DEFINES"
fi
ok "define 失败 → exit 1，自动回滚文件 + virsh define 回退，共 2 次 define"

# ---------------------------------------------------------------------------
printf '\n== 退出码 1：net-ensure 失败自动回滚 ==\n'
reset_env
cat >"$CFG/netlist" <<'NETLIST'
 Name      State    Autostart   Persistent
--------------------------------------------------
 default   inactive  no          yes
NETLIST
printf '1\n' >"$CFG/netstart_fail"
expect_exit 1 "$BIN" apply vm-ovs --root "$ROOT" --yes
assert_contains "$WORK/err.txt" "自动回滚" "net-ensure 失败回滚"
if [ "$(sha "$QEMU/vm-ovs.xml")" != "$(sha "$WORK/orig.xml")" ]; then
	fail "net-ensure 失败后应恢复原 XML"
fi
ok "net-start 失败 → exit 1，自动回滚文件 + virsh define 回退"

# ---------------------------------------------------------------------------
printf '\n== 帮助文本 / 版本 / README 一致性 ==\n'
expect_exit 0 "$BIN" --help
for flag in --root --libvirt-dir --virsh --no-virsh --json --no-color --quiet --verbose; do
	assert_contains "$WORK/out.txt" "$flag" "根帮助"
done
assert_contains "$WORK/out.txt" "version" "根帮助的命令列表"

expect_exit 0 "$BIN" plan --help
assert_contains "$WORK/out.txt" "--mac" "plan 帮助"

expect_exit 0 "$BIN" apply --help
for flag in --mac --dry-run --yes --force --backup-dir --create-default-network --expect-sha256; do
	assert_contains "$WORK/out.txt" "$flag" "apply 帮助"
done

expect_exit 0 "$BIN" rollback --help
for flag in --backup --dry-run; do
	assert_contains "$WORK/out.txt" "$flag" "rollback 帮助"
done

expect_exit 0 "$BIN" net ensure --help
assert_contains "$WORK/out.txt" "--create-default-network" "net ensure 帮助"

# README 的命令表必须覆盖帮助里出现的每一个 flag。
for flag in --root --libvirt-dir --virsh --no-virsh --json --no-color --quiet --verbose \
	--mac --dry-run --yes --force --backup-dir --create-default-network --expect-sha256 --backup; do
	assert_contains "README.md" "$flag" "README"
done
assert_contains "README.md" "fnvm version" "README"

expect_exit 0 "$BIN" version
assert_contains "$WORK/out.txt" "fnvm " "version 输出"
ok "根/子命令帮助含全部 flag 且与 README 命令表一致；fnvm version 正常"

# ---------------------------------------------------------------------------
printf '\n== 汇总 ==\n'
printf 'PASS: %d 项断言全部通过\n' "$PASS"
if [ "$FAIL" -ne 0 ]; then
	exit 1
fi
