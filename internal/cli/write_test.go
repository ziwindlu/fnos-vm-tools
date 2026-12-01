package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ziwindlu/fnos-vm-tools/internal/testenv"
)

const cliOvsXML = `<domain type='kvm'>
  <name>vm-ovs</name>
  <title>Windows 11 LTSC</title>
  <devices>
    <interface type='bridge'>
      <mac address='ba:c6:8a:28:bb:f4'/>
      <source bridge='enp9s0-ovs'/>
      <virtualport type='openvswitch'>
        <parameters interfaceid='5f7d0f7c-0000-4000-8000-000000000001'/>
      </virtualport>
      <model type='virtio'/>
    </interface>
  </devices>
</domain>
`

const cliDefaultXML = `<domain type='kvm'>
  <name>vm-ovs</name>
  <devices>
    <interface type='network'>
      <mac address='ba:c6:8a:28:bb:f4'/>
      <source network='default'/>
      <model type='virtio'/>
    </interface>
  </devices>
</domain>
`

func applyRoot(t *testing.T) *testenv.Root {
	t.Helper()
	root := testenv.NewRoot(t)
	root.AddVM(t, "vm-ovs", cliOvsXML, 0o600)
	return root
}

func TestApplyNoVirsh(t *testing.T) {
	root := applyRoot(t)
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "已切换为 network=default") {
		t.Errorf("输出应说明已切换:\n%s", stdout)
	}
	got := string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml"))
	if !strings.Contains(got, "<source network='default'/>") || strings.Contains(got, "virtualport") {
		t.Errorf("XML 未正确改写:\n%s", got)
	}
	if !root.Exists("etc/libvirt/qemu/fnvm-backups") {
		t.Error("应创建备份目录")
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	root := applyRoot(t)
	if code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes"); code != 0 {
		t.Fatalf("第一次 apply exit = %d, stderr = %s", code, stderr)
	}
	before := string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml"))
	entries, err := os.ReadDir(root.Path("etc/libvirt/qemu/fnvm-backups"))
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes")
	if code != 0 {
		t.Fatalf("第二次 apply exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "无需变更") {
		t.Errorf("第二次 apply 应提示无需变更:\n%s", stdout)
	}
	after := string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml"))
	if before != after {
		t.Error("第二次 apply 不应改变文件内容")
	}
	entries2, err := os.ReadDir(root.Path("etc/libvirt/qemu/fnvm-backups"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries2) != len(entries) {
		t.Errorf("第二次 apply 不应新增备份: %d -> %d", len(entries), len(entries2))
	}
}

func TestApplyDryRun(t *testing.T) {
	root := applyRoot(t)
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "--- a/vm-ovs.xml") {
		t.Errorf("dry-run 应输出 diff:\n%s", stdout)
	}
	if strings.Contains(stdout, "结果: 已切换为 network=default") {
		t.Errorf("dry-run 未写盘，不应声称已切换:\n%s", stdout)
	}
	if !strings.Contains(stdout, "结果: dry-run") {
		t.Errorf("dry-run 的结果行应说明未写盘:\n%s", stdout)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != cliOvsXML {
		t.Error("dry-run 不应修改文件")
	}
	if root.Exists("etc/libvirt/qemu/fnvm-backups") {
		t.Error("dry-run 不应创建备份目录")
	}
}

func TestApplyRequiresYesWhenNotTTY(t *testing.T) {
	root := applyRoot(t)
	code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh")
	if code != 3 {
		t.Fatalf("exit = %d, want 3; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "--yes") {
		t.Errorf("应提示加 --yes:\n%s", stderr)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != cliOvsXML {
		t.Error("拒绝执行时不应写盘")
	}
}

func TestApplyWithFakeVirsh(t *testing.T) {
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{})
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	log := strings.Join(script.Log(t), "\n")
	if !strings.Contains(log, "define "+root.Path("etc/libvirt/qemu/vm-ovs.xml")) {
		t.Errorf("假 virsh 未收到 define:\n%s", log)
	}
	if !strings.Contains(log, "net-list --all") {
		t.Errorf("假 virsh 未收到 net-list:\n%s", log)
	}
	if !strings.Contains(stdout, "已切换") {
		t.Errorf("输出异常:\n%s", stdout)
	}
}

func TestApplyDefineFailureRollsBack(t *testing.T) {
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{
		FailOnceCommands: map[string]int{"define": 1},
	})
	code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes")
	if code != 1 {
		t.Fatalf("exit = %d, want 1; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "已自动回滚") {
		t.Errorf("错误应说明已自动回滚:\n%s", stderr)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != cliOvsXML {
		t.Error("define 失败后应恢复原 XML")
	}
}

func TestApplyMissingNetworkRefused(t *testing.T) {
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{NetList: testenv.NetListHeader})
	code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes")
	if code != 3 {
		t.Fatalf("exit = %d, want 3; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "--create-default-network") {
		t.Errorf("应提示 --create-default-network:\n%s", stderr)
	}
}

func TestApplyCreateDefaultNetwork(t *testing.T) {
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{
		NetList:            testenv.NetListHeader,
		NetListAfterDefine: testenv.NetListOutput(true, false, false),
	})
	code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes", "--create-default-network")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	netPath := "etc/libvirt/qemu/networks/default.xml"
	if !root.Exists(netPath) {
		t.Fatalf("应写入 %s", netPath)
	}
	if got := string(root.ReadFile(t, netPath)); !strings.Contains(got, "<forward mode='nat'/>") {
		t.Errorf("标准 NAT 定义异常:\n%s", got)
	}
	log := strings.Join(script.Log(t), "\n")
	for _, want := range []string{"net-define", "net-start default", "net-autostart default"} {
		if !strings.Contains(log, want) {
			t.Errorf("缺少 virsh 调用 %q:\n%s", want, log)
		}
	}
}

func TestApplyConflictExit4(t *testing.T) {
	root := applyRoot(t)
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes",
		"--expect-sha256", strings.Repeat("0", 64), "--json")
	if code != 4 {
		t.Fatalf("exit = %d, want 4; stderr = %s", code, stderr)
	}
	var out struct {
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
		Result struct {
			Steps []map[string]any `json:"steps"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("失败场景 --json 仍必须是合法 JSON: %v\n%s", err, stdout)
	}
	if out.Error.Code != 4 {
		t.Errorf("JSON error.code = %d，期望 4: %+v", out.Error.Code, out)
	}
	if len(out.Result.Steps) == 0 {
		t.Errorf("JSON result 应保留 steps: %+v", out)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != cliOvsXML {
		t.Error("冲突时不应覆盖文件")
	}
}

func TestApplyRunningNeedsForce(t *testing.T) {
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{DomState: "running"})
	code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes")
	if code != 3 {
		t.Fatalf("exit = %d, want 3; stderr = %s", code, stderr)
	}
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes", "--force")
	if code != 0 {
		t.Fatalf("--force exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "下次启动生效") {
		t.Errorf("--force 应提示下次启动生效:\n%s", stdout)
	}
}

func TestRollbackRestores(t *testing.T) {
	root := applyRoot(t)
	if code, _, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes"); code != 0 {
		t.Fatalf("apply exit = %d, stderr = %s", code, stderr)
	}
	code, stdout, stderr := run(t, "rollback", "vm-ovs", "--root", root.Dir, "--no-virsh")
	if code != 0 {
		t.Fatalf("rollback exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "已从备份恢复") {
		t.Errorf("输出异常:\n%s", stdout)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != cliOvsXML {
		t.Error("rollback 后应与原始 XML 一致")
	}
}

func TestRollbackNoBackupExit2(t *testing.T) {
	root := applyRoot(t)
	code, _, stderr := run(t, "rollback", "vm-ovs", "--root", root.Dir, "--no-virsh")
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "备份") {
		t.Errorf("应提示没有备份:\n%s", stderr)
	}
}

func TestRollbackDryRun(t *testing.T) {
	root := applyRoot(t)
	if code, _, _ := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes"); code != 0 {
		t.Fatal("apply 失败")
	}
	changed := string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml"))
	code, stdout, stderr := run(t, "rollback", "vm-ovs", "--root", root.Dir, "--no-virsh", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "dry-run") {
		t.Errorf("应提示 dry-run:\n%s", stdout)
	}
	if string(root.ReadFile(t, "etc/libvirt/qemu/vm-ovs.xml")) != changed {
		t.Error("dry-run rollback 不应写盘")
	}
}

func TestNetEnsureReady(t *testing.T) {
	root := testenv.NewRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{})
	code, stdout, stderr := run(t, "net", "ensure", "--root", root.Dir, "--virsh", script.Path)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "已就绪") {
		t.Errorf("应提示已就绪:\n%s", stdout)
	}
}

func TestNetEnsureInactive(t *testing.T) {
	root := testenv.NewRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{
		NetList: testenv.NetListOutput(true, false, false),
	})
	code, stdout, stderr := run(t, "net", "ensure", "--root", root.Dir, "--virsh", script.Path)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "default 网络已启用") {
		t.Errorf("输出异常:\n%s", stdout)
	}
	log := strings.Join(script.Log(t), "\n")
	if !strings.Contains(log, "net-start default") || !strings.Contains(log, "net-autostart default") {
		t.Errorf("应 net-start + net-autostart:\n%s", log)
	}
}

func TestNetEnsureMissingExit3(t *testing.T) {
	root := testenv.NewRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{NetList: testenv.NetListHeader})
	code, _, stderr := run(t, "net", "ensure", "--root", root.Dir, "--virsh", script.Path)
	if code != 3 {
		t.Fatalf("exit = %d, want 3; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, filepath.Join("networks", "default.xml")) {
		t.Errorf("错误应包含网络定义路径:\n%s", stderr)
	}
}
