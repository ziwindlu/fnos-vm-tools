package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func fakeroot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../testdata/fakeroot")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// run 通过真实的 cobra 参数解析执行一次命令，返回退出码与输出。
func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = RunWithIO(&Options{}, args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestListTable(t *testing.T) {
	code, stdout, stderr := run(t, "list", "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	for _, want := range []string{"标题", "域名称", "状态", "当前网卡类型", "来源", "vm-ovs", "Windows 11 LTSC", "unknown", "bridge", "enp9s0-ovs"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("list 输出缺少 %q:\n%s", want, stdout)
		}
	}
}

// TestListHeaderUsesSpecColumnName 锁定票 5 的收尾对齐：CLI 表头必须用规格与
// TUI 一致的「当前网卡类型」，不能退回旧的「网卡类型」。
func TestListHeaderUsesSpecColumnName(t *testing.T) {
	code, stdout, stderr := run(t, "list", "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	header := strings.SplitN(stdout, "\n", 2)[0]
	if !strings.Contains(header, "当前网卡类型") {
		t.Errorf("list 表头应包含规格列名「当前网卡类型」，实际: %q", header)
	}
	if regexp.MustCompile(`(^|\s)网卡类型(\s|$)`).MatchString(header) {
		t.Errorf("list 表头不应再出现孤立的旧列名「网卡类型」，实际: %q", header)
	}
}

func TestListJSON(t *testing.T) {
	code, stdout, stderr := run(t, "list", "--root", fakeroot(t), "--no-virsh", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var vms []map[string]any
	if err := json.Unmarshal([]byte(stdout), &vms); err != nil {
		t.Fatalf("--json 不是合法 JSON: %v\n%s", err, stdout)
	}
	if len(vms) != 6 {
		t.Fatalf("got %d VMs, want 6", len(vms))
	}
	for _, key := range []string{"name", "title", "uuid", "state", "file", "interfaces"} {
		if _, ok := vms[0][key]; !ok {
			t.Errorf("JSON 缺少稳定字段 %q: %+v", key, vms[0])
		}
	}
	if vms[0]["state"] != "unknown" {
		t.Errorf("state = %v, want unknown", vms[0]["state"])
	}
	ifaces, ok := vms[0]["interfaces"].([]any)
	if !ok || len(ifaces) == 0 {
		t.Fatalf("interfaces 字段异常: %+v", vms[0]["interfaces"])
	}
}

func TestPlanBridge(t *testing.T) {
	code, stdout, stderr := run(t, "plan", "vm-ovs", "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	for _, want := range []string{
		"bridge → network=default",
		"virtualport",
		"--- a/vm-ovs.xml",
		"+++ b/vm-ovs.xml",
		"<interface type='network'>",
		"<source network='default'/>",
		"备份",
		"rewrite",
		"virsh define",
		"net-start",
		"net-autostart",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("plan 输出缺少 %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "+      <source bridge='enp9s0-ovs'/>") {
		t.Errorf("diff 不应把 bridge source 保留为新增行:\n%s", stdout)
	}
}

func TestPlanAlreadyDefault(t *testing.T) {
	code, stdout, stderr := run(t, "plan", "vm-default", "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "无需变更") {
		t.Errorf("应提示无需变更:\n%s", stdout)
	}
	if strings.Contains(stdout, "--- a/") {
		t.Errorf("无需变更时不应有 diff:\n%s", stdout)
	}
}

func TestPlanUnsupportedType(t *testing.T) {
	code, _, stderr := run(t, "plan", "vm-direct", "--root", fakeroot(t), "--no-virsh")
	if code != 3 {
		t.Fatalf("exit = %d, want 3", code)
	}
	if !strings.Contains(stderr, "direct") {
		t.Errorf("错误信息应说明网卡类型:\n%s", stderr)
	}
}

func TestPlanVMMissing(t *testing.T) {
	code, _, stderr := run(t, "plan", "no-such-vm", "--root", fakeroot(t), "--no-virsh")
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr, "no-such-vm") {
		t.Errorf("错误信息应包含查询名:\n%s", stderr)
	}
}

func TestPlanAmbiguousTitle(t *testing.T) {
	code, _, stderr := run(t, "plan", "Windows 11 LTSC", "--root", fakeroot(t), "--no-virsh")
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr, "vm-ovs") || !strings.Contains(stderr, "vm-dup-title") {
		t.Errorf("歧义错误应列出候选:\n%s", stderr)
	}
}

func TestPlanMultiNIC(t *testing.T) {
	code, _, stderr := run(t, "plan", "vm-multi", "--root", fakeroot(t), "--no-virsh")
	if code != 3 {
		t.Fatalf("exit = %d, want 3", code)
	}
	for _, mac := range []string{"52:54:00:00:00:01", "52:54:00:00:00:02"} {
		if !strings.Contains(stderr, mac) {
			t.Errorf("多网卡拒绝信息应列出 MAC %s:\n%s", mac, stderr)
		}
	}
}

func TestPlanMultiNICWithMAC(t *testing.T) {
	code, stdout, stderr := run(t, "plan", "vm-multi", "--root", fakeroot(t), "--no-virsh", "--mac", "52:54:00:00:00:02")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "br1") {
		t.Errorf("应改写选中的 br1 网卡:\n%s", stdout)
	}
	for _, line := range strings.Split(stdout, "\n") {
		if (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")) && strings.Contains(line, "br0") {
			t.Errorf("未选中的 br0 不应出现在 diff 的变更行中:\n%s", stdout)
		}
	}
}

func TestPlanJSON(t *testing.T) {
	code, stdout, stderr := run(t, "plan", "vm-ovs", "--root", fakeroot(t), "--no-virsh", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("--json 不是合法 JSON: %v\n%s", err, stdout)
	}
	if out["changed"] != true {
		t.Errorf("changed = %v, want true", out["changed"])
	}
	vm, ok := out["vm"].(map[string]any)
	if !ok {
		t.Fatalf("vm 字段异常: %+v", out["vm"])
	}
	if vm["name"] != "vm-ovs" {
		t.Errorf("vm.name = %v", vm["name"])
	}
	steps, ok := out["steps"].([]any)
	if !ok || len(steps) != 5 {
		t.Fatalf("steps 应为 5 条动作: %+v", out["steps"])
	}
	diff, _ := out["diff"].(string)
	if !strings.HasPrefix(diff, "--- a/vm-ovs.xml") {
		t.Errorf("diff 头异常: %q", diff)
	}
}

func TestUnknownCommandExitCode(t *testing.T) {
	code, _, _ := run(t, "frobnicate")
	if code != 2 {
		t.Errorf("未知子命令 exit = %d, want 2", code)
	}
}

func TestUnknownFlagExitCode(t *testing.T) {
	code, _, _ := run(t, "list", "--no-such-flag")
	if code != 2 {
		t.Errorf("未知 flag exit = %d, want 2", code)
	}
}

func TestPlanRejectsUnsupportedTypes(t *testing.T) {
	for _, kind := range []string{"user", "ethernet", "hostdev"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "etc", "libvirt", "qemu")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			xml := fmt.Sprintf("<domain type='kvm'><name>vm-%s</name><devices><interface type='%s'><mac address='52:54:00:00:00:01'/></interface></devices></domain>", kind, kind)
			if err := os.WriteFile(filepath.Join(dir, "vm-"+kind+".xml"), []byte(xml), 0o600); err != nil {
				t.Fatal(err)
			}
			code, _, stderr := run(t, "plan", "vm-"+kind, "--root", root, "--no-virsh")
			if code != 3 {
				t.Fatalf("exit = %d, want 3; stderr=%s", code, stderr)
			}
			if !strings.Contains(stderr, kind) {
				t.Errorf("错误信息应包含网卡类型 %q:\n%s", kind, stderr)
			}
		})
	}
}

func TestExplicitLibvirtDir(t *testing.T) {
	dir, err := filepath.Abs("../../testdata/fakeroot/etc/libvirt/qemu")
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run(t, "list", "--libvirt-dir", dir, "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "vm-ovs") {
		t.Errorf("--libvirt-dir 未生效:\n%s", stdout)
	}
}

func TestPlanIsReadOnly(t *testing.T) {
	root := fakeroot(t)
	path := filepath.Join(root, "etc/libvirt/qemu/vm-ovs.xml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	infoBefore, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr := run(t, "plan", "vm-ovs", "--root", root, "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("plan 不应修改 XML 文件")
	}
	infoAfter, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !infoBefore.ModTime().Equal(infoAfter.ModTime()) {
		t.Error("plan 不应改变文件 mtime")
	}
	if _, err := os.Stat(filepath.Join(root, "etc/libvirt/qemu/fnvm-backups")); !os.IsNotExist(err) {
		t.Error("plan 不应创建备份目录")
	}
}

func TestPlanNoopJSON(t *testing.T) {
	code, stdout, stderr := run(t, "plan", "vm-default", "--root", fakeroot(t), "--no-virsh", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("--json 不是合法 JSON: %v", err)
	}
	if out["changed"] != false {
		t.Errorf("changed = %v, want false", out["changed"])
	}
	if out["diff"] != "" {
		t.Errorf("no-op diff 应为空, got %v", out["diff"])
	}
}

func TestVersionCommand(t *testing.T) {
	code, stdout, stderr := run(t, "version")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	for _, want := range []string{"fnvm ", "commit:", "go: "} {
		if !strings.Contains(stdout, want) {
			t.Errorf("version 输出缺少 %q:\n%s", want, stdout)
		}
	}
}

func TestVersionCommandJSON(t *testing.T) {
	code, stdout, stderr := run(t, "version", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("version --json 不是合法 JSON: %v\n%s", err, stdout)
	}
	for _, key := range []string{"version", "commit", "go"} {
		if out[key] == "" {
			t.Errorf("version JSON 缺少 %q: %+v", key, out)
		}
	}
}

func TestJSONErrorOnUsageFailure(t *testing.T) {
	code, stdout, _ := run(t, "plan", "no-such-vm", "--root", fakeroot(t), "--no-virsh", "--json")
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	var envelope struct {
		Error struct {
			Code    int    `json:"code"`
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("失败场景 --json 必须是合法 JSON: %v\n%s", err, stdout)
	}
	if envelope.Error.Code != 2 || envelope.Error.Kind != "usage" {
		t.Errorf("错误码/类型 = %+v，期望 code=2 kind=usage", envelope.Error)
	}
	if !strings.Contains(envelope.Error.Message, "no-such-vm") {
		t.Errorf("错误信息应包含 VM 名称: %+v", envelope.Error)
	}
}

func TestJSONErrorOnRuntimeFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-root")
	code, stdout, _ := run(t, "list", "--root", missing, "--json")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	var envelope struct {
		Error struct {
			Code int    `json:"code"`
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("失败场景 --json 必须是合法 JSON: %v\n%s", err, stdout)
	}
	if envelope.Error.Code != 1 || envelope.Error.Kind != "runtime" {
		t.Errorf("错误码/类型 = %+v，期望 code=1 kind=runtime", envelope.Error)
	}
}
