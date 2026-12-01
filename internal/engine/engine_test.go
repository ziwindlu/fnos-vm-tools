package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/testenv"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
)

const libvirtDir = "/fake/etc/libvirt/qemu"

var (
	vmPath     = filepath.Join(libvirtDir, "vm-ovs.xml")
	backupDir  = filepath.Join(libvirtDir, "fnvm-backups")
	networkXML = filepath.Join(libvirtDir, "networks", "default.xml")
)

const ovsXML = `<domain type='kvm'>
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

const defaultXML = `<domain type='kvm'>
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

const directXML = `<domain type='kvm'>
  <name>vm-ovs</name>
  <devices>
    <interface type='direct'>
      <mac address='52:54:00:11:22:33'/>
      <source dev='enp1s0' mode='bridge'/>
    </interface>
  </devices>
</domain>
`

const multiXML = `<domain type='kvm'>
  <name>vm-ovs</name>
  <devices>
    <interface type='bridge'>
      <mac address='52:54:00:00:00:01'/>
      <source bridge='br0'/>
    </interface>
    <interface type='bridge'>
      <mac address='52:54:00:00:00:02'/>
      <source bridge='br1'/>
    </interface>
  </devices>
</domain>
`

func fixedNow() time.Time {
	return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
}

func newEngine(fsys engine.FS, runner virsh.Runner) *engine.Engine {
	return &engine.Engine{
		FS:         fsys,
		Runner:     runner,
		LibvirtDir: libvirtDir,
		Now:        fixedNow,
	}
}

func seededFS(t *testing.T, xml string) *testenv.MemFS {
	t.Helper()
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(xml), 0o600)
	return fsys
}

func readyRunner() *testenv.FakeRunner {
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(true, true, true))
	return runner
}

func stepOf(t *testing.T, steps []engine.Step, name string) engine.Step {
	t.Helper()
	for _, step := range steps {
		if step.Name == name {
			return step
		}
	}
	t.Fatalf("缺少步骤 %q（现有 %+v）", name, steps)
	return engine.Step{}
}

func wantStep(t *testing.T, steps []engine.Step, name string, status engine.StepStatus) {
	t.Helper()
	if got := stepOf(t, steps, name).Status; got != status {
		t.Errorf("步骤 %s 状态 = %q, want %q", name, got, status)
	}
}

func applied(t *testing.T, fsys *testenv.MemFS) string {
	t.Helper()
	data, ok := fsys.Data(vmPath)
	if !ok {
		t.Fatal("目标 XML 不存在")
	}
	return string(data)
}

func TestApplyStepOrder(t *testing.T) {
	e := newEngine(seededFS(t, ovsXML), readyRunner())
	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	want := []string{engine.StepPrecheck, engine.StepBackup, engine.StepRewrite, engine.StepDefine, engine.StepNetEnsure, engine.StepVerify}
	if len(result.Steps) != len(want) {
		t.Fatalf("steps = %+v, want %d", result.Steps, len(want))
	}
	for i, name := range want {
		if result.Steps[i].Name != name {
			t.Errorf("steps[%d] = %q, want %q", i, result.Steps[i].Name, name)
		}
	}
}

func TestApplyHappyPath(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	if !result.Changed {
		t.Error("changed 应为 true")
	}
	if result.Diff == "" {
		t.Error("应有 diff")
	}
	got := applied(t, fsys)
	for _, want := range []string{"<interface type='network'>", "<source network='default'/>", "ba:c6:8a:28:bb:f4", "<model type='virtio'/>"} {
		if !strings.Contains(got, want) {
			t.Errorf("写回后的 XML 缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "virtualport") || strings.Contains(got, "enp9s0-ovs") {
		t.Errorf("应移除 virtualport 与 bridge source:\n%s", got)
	}

	if result.Backup == "" {
		t.Fatal("应创建备份")
	}
	backup, ok := fsys.Data(result.Backup)
	if !ok {
		t.Fatalf("备份 %s 不存在", result.Backup)
	}
	if string(backup) != ovsXML {
		t.Error("备份内容必须与原文件逐字节一致")
	}
	if mode, _ := fsys.Mode(result.Backup); mode != 0o600 {
		t.Errorf("备份权限 = %04o, want 0600", mode)
	}
	if !regexp.MustCompile(`^vm-ovs\.\d{8}T\d{6}Z\.xml$`).MatchString(filepath.Base(result.Backup)) {
		t.Errorf("备份文件名格式错误: %s", filepath.Base(result.Backup))
	}
	if !strings.HasPrefix(result.Backup, backupDir+"/") {
		t.Errorf("备份应在默认目录 %s: %s", backupDir, result.Backup)
	}

	wantStep(t, result.Steps, engine.StepPrecheck, engine.StatusOK)
	wantStep(t, result.Steps, engine.StepBackup, engine.StatusOK)
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusOK)
	wantStep(t, result.Steps, engine.StepDefine, engine.StatusOK)
	wantStep(t, result.Steps, engine.StepNetEnsure, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepVerify, engine.StatusOK)

	if !runner.Has("define " + vmPath) {
		t.Errorf("应调用 virsh define %s，实际调用 %v", vmPath, runner.Joined())
	}
}

func TestApplyIdempotent(t *testing.T) {
	fsys := seededFS(t, defaultXML)
	runner := readyRunner()
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	if result.Changed {
		t.Error("已是 network=default 且网络就绪时应 changed=false")
	}
	if result.Backup != "" {
		t.Errorf("幂等 no-op 不应创建备份: %s", result.Backup)
	}
	if fsys.HasCall("write") || fsys.HasCall("rename") {
		t.Errorf("幂等 no-op 不应写盘: %v", fsys.Calls)
	}
	if runner.Has("define") {
		t.Errorf("幂等 no-op 不应调用 virsh define: %v", runner.Joined())
	}
	if data := applied(t, fsys); data != defaultXML {
		t.Error("幂等 no-op 后文件必须保持不变")
	}
	wantStep(t, result.Steps, engine.StepBackup, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepNetEnsure, engine.StatusSkipped)
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run 失败: %v", err)
	}
	if !result.Changed || result.Diff == "" {
		t.Error("dry-run 应报告 changed 与 diff")
	}
	if fsys.HasCall("write") || fsys.HasCall("rename") || fsys.HasCall("mkdir") {
		t.Errorf("dry-run 不应写盘: %v", fsys.Calls)
	}
	if len(runner.Calls) != 0 {
		t.Errorf("dry-run 不应调用 virsh: %v", runner.Joined())
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("dry-run 不应修改文件")
	}
	for _, step := range result.Steps {
		if step.Status == engine.StatusOK && step.Name != engine.StepPrecheck {
			t.Errorf("dry-run 步骤 %s 应为 pending/skipped，实际 %q", step.Name, step.Status)
		}
	}
}

func TestApplyMissingNetworkWithoutFlag(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(false, false, false))
	e := newEngine(fsys, runner)

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}
	if !strings.Contains(err.Error(), networkXML) || !strings.Contains(err.Error(), "--create-default-network") {
		t.Errorf("错误信息应包含网络路径与修复提示: %v", err)
	}
	if fsys.HasCall("write") || fsys.HasCall("rename") {
		t.Errorf("前置条件失败不应写盘: %v", fsys.Calls)
	}
}

func TestApplyCreateDefaultNetwork(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(false, false, false))
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{CreateDefaultNetwork: true})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	netXML, ok := fsys.Data(networkXML)
	if !ok {
		t.Fatalf("应写入 %s", networkXML)
	}
	for _, want := range []string{
		"<name>default</name>",
		"<forward mode='nat'/>",
		"<bridge name='virbr0'",
		"<ip address='192.168.122.1' netmask='255.255.255.0'>",
		"<range start='192.168.122.2' end='192.168.122.254'/>",
	} {
		if !strings.Contains(string(netXML), want) {
			t.Errorf("标准 NAT 定义缺少 %q:\n%s", want, netXML)
		}
	}
	joined := strings.Join(runner.Joined(), "\n")
	for _, want := range []string{
		"net-define " + networkXML,
		"net-start default",
		"net-autostart default",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 virsh 调用 %q:\n%s", want, joined)
		}
	}
	if !result.Network.Defined || !result.Network.Active || !result.Network.Autostart {
		t.Errorf("最终网络状态 = %+v", result.Network)
	}
}

func TestApplyInactiveNetwork(t *testing.T) {
	fsys := seededFS(t, defaultXML)
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(true, false, false))
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	joined := strings.Join(runner.Joined(), "\n")
	if !strings.Contains(joined, "net-start default") || !strings.Contains(joined, "net-autostart default") {
		t.Errorf("应 net-start + net-autostart:\n%s", joined)
	}
	if result.Changed {
		t.Error("XML 未变时 changed 应为 false")
	}
	if !result.Network.Ready() {
		t.Errorf("最终网络应就绪: %+v", result.Network)
	}
}

func TestApplyAutostartNo(t *testing.T) {
	fsys := seededFS(t, defaultXML)
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(true, true, false))
	e := newEngine(fsys, runner)

	if _, err := e.Apply("vm-ovs", engine.ApplyOptions{}); err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	joined := strings.Join(runner.Joined(), "\n")
	if strings.Contains(joined, "net-start default") {
		t.Errorf("active 网络不应 net-start:\n%s", joined)
	}
	if !strings.Contains(joined, "net-autostart default") {
		t.Errorf("应 net-autostart:\n%s", joined)
	}
}

func TestApplyDefineFailureAutoRollback(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	runner.FailTimes["define "+vmPath] = 1
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err == nil {
		t.Fatal("define 失败应返回错误")
	}
	if !result.RolledBack {
		t.Error("应标记已自动回滚")
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("define 失败后应恢复原 XML")
	}
	define := stepOf(t, result.Steps, engine.StepDefine)
	if define.Status != engine.StatusFail {
		t.Errorf("define 状态 = %q, want fail", define.Status)
	}
	if !strings.Contains(define.Detail, "已自动回滚") {
		t.Errorf("失败步骤应说明已自动回滚: %s", define.Detail)
	}
	defines := 0
	for _, call := range runner.Joined() {
		if call == "define "+vmPath {
			defines++
		}
	}
	if defines != 2 {
		t.Errorf("define 应被调用 2 次（失败 + 回滚），实际 %d: %v", defines, runner.Joined())
	}
	if hasTemp(fsys) {
		t.Error("不应留下临时文件")
	}
}

func TestApplyNetEnsureFailureAutoRollback(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(true, false, true))
	runner.FailTimes["net-start default"] = 1
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err == nil {
		t.Fatal("net-ensure 失败应返回错误")
	}
	if !result.RolledBack {
		t.Error("net-ensure 失败后应自动回滚")
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("net-ensure 失败后应恢复原 XML")
	}
	netStep := stepOf(t, result.Steps, engine.StepNetEnsure)
	if netStep.Status != engine.StatusFail {
		t.Errorf("net-ensure 状态 = %q, want fail", netStep.Status)
	}
	if !strings.Contains(netStep.Detail, "已自动回滚") {
		t.Errorf("应说明已自动回滚: %s", netStep.Detail)
	}
}

func TestApplyAtomicRenameFailure(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	fsys.Fail = func(op, path string) error {
		if op == "rename" {
			return testenv.ErrFake
		}
		return nil
	}
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err == nil {
		t.Fatal("rename 失败应返回错误")
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("原子写失败时原文件必须保持旧内容")
	}
	if hasTemp(fsys) {
		t.Errorf("原子写失败不应留下半截临时文件: %v", fsys.Files())
	}
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusFail)
}

func TestApplyConflictExpectedSHA(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	e := newEngine(fsys, readyRunner())

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{ExpectSHA256: strings.Repeat("0", 64)})
	if !errors.Is(err, engine.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("冲突时不应覆盖文件")
	}
}

func TestApplyConflictDuringBackupWindow(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	// The external edit lands exactly while this run writes its backup. The
	// conflict re-read must therefore happen *after* the backup (right before
	// the atomic write), not before it: otherwise an edit made during the
	// backup window is clobbered without a conflict.
	fsys.Fail = func(op, path string) error {
		if op == "write" && strings.HasPrefix(path, backupDir+"/") {
			fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
		}
		return nil
	}
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if data := applied(t, fsys); data != defaultXML {
		t.Error("冲突时不应覆盖外部改动")
	}
	for _, file := range fsys.Files() {
		if strings.HasPrefix(file, backupDir+"/") {
			t.Errorf("冲突（exit 4）时不应留下会成为「最新备份」的旧版本备份: %s", file)
		}
	}
	if result.Backup != "" {
		t.Errorf("冲突时 result.Backup 应为空，实际 %q", result.Backup)
	}
	wantStep(t, result.Steps, engine.StepBackup, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusFail)
}

func TestApplyConflictBackupRemoveFailureIsReported(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	// Two faults at once: the external edit lands during the backup write (so
	// the conflict path runs), and deleting this run's backup fails. The error
	// must not be swallowed: a leftover backup would become the "latest backup"
	// that a plain `fnvm rollback` restores over the externally edited file.
	fsys.Fail = func(op, path string) error {
		if op == "write" && strings.HasPrefix(path, backupDir+"/") {
			fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
		}
		if op == "remove" && strings.HasPrefix(path, backupDir+"/") {
			return testenv.ErrFake
		}
		return nil
	}
	e := newEngine(fsys, readyRunner())

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if data := applied(t, fsys); data != defaultXML {
		t.Error("冲突时不应覆盖外部改动")
	}
	joined := strings.Join(result.Warnings, "\n")
	if !strings.Contains(joined, "删除本次备份失败") {
		t.Errorf("删除备份失败必须写入 warnings，实际: %v", result.Warnings)
	}
	if result.Backup == "" {
		t.Error("备份删除失败时 result.Backup 应保留路径，供用户人工处理")
	}
	if !strings.Contains(joined, result.Backup) {
		t.Errorf("warning 应指出残留备份路径 %q，实际: %v", result.Backup, result.Warnings)
	}
	wantStep(t, result.Steps, engine.StepBackup, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusFail)
}

func TestApplyBackupDirOverride(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	custom := filepath.Join(libvirtDir, "custom-backups")
	e := newEngine(fsys, readyRunner())

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{BackupDir: custom})
	if err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	if !strings.HasPrefix(result.Backup, custom+"/") {
		t.Errorf("--backup-dir 未生效: %s", result.Backup)
	}
}

func TestApplyRunningNeedsForce(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	runner.SetOutput("domstate vm-ovs", "running")
	e := newEngine(fsys, runner)

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{Force: true})
	if err != nil {
		t.Fatalf("--force 应允许执行: %v", err)
	}
	found := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "下次启动生效") {
			found = true
		}
	}
	if !found {
		t.Errorf("--force 应提示下次启动生效: %v", result.Warnings)
	}
}

func TestApplyUnsupportedInterface(t *testing.T) {
	e := newEngine(seededFS(t, directXML), readyRunner())
	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}
	if !strings.Contains(err.Error(), "direct") {
		t.Errorf("错误应说明网卡类型: %v", err)
	}
}

func TestApplyMultiNIC(t *testing.T) {
	fsys := seededFS(t, multiXML)
	e := newEngine(fsys, readyRunner())

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("多网卡未给 --mac 应拒绝: %v", err)
	}

	if _, err := e.Apply("vm-ovs", engine.ApplyOptions{Mac: "52:54:00:00:00:02"}); err != nil {
		t.Fatalf("给 --mac 后应成功: %v", err)
	}
	got := applied(t, fsys)
	if !strings.Contains(got, "<source network='default'/>") {
		t.Errorf("应改写选中的网卡:\n%s", got)
	}
	if !strings.Contains(got, "<source bridge='br0'/>") {
		t.Errorf("未选中的 br0 应保持 bridge:\n%s", got)
	}
	if strings.Contains(got, "source bridge='br1'") {
		t.Errorf("选中的 br1 应被移除:\n%s", got)
	}
}

func TestApplyRunningWithoutForce(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	runner.SetOutput("domstate vm-ovs", "running")
	e := newEngine(fsys, runner)

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}
}

func TestApplyNoVirsh(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	e := newEngine(fsys, nil)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("--no-virsh Apply 失败: %v", err)
	}
	wantStep(t, result.Steps, engine.StepDefine, engine.StatusSkipped)
	wantStep(t, result.Steps, engine.StepNetEnsure, engine.StatusSkipped)
	if !strings.Contains(strings.Join(result.Warnings, "\n"), "--no-virsh") {
		t.Errorf("应警告跳过 virsh: %v", result.Warnings)
	}
	if !strings.Contains(applied(t, fsys), "<source network='default'/>") {
		t.Error("仍应原子写回 XML")
	}
}

func TestApplyPermissionDenied(t *testing.T) {
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(ovsXML), 0o400)
	e := newEngine(fsys, readyRunner())

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}
}

// TestApplyBackupPermissionDenied locks the exit-code 3 contract for an
// unwritable libvirt directory: the mode-bit check passes (the XML itself is
// 0600) but the real write path gets EACCES when it creates the backup
// directory. That must surface as a precondition with the sudo command the user
// needs (spec decision A5), not as a generic runtime error (exit code 1).
func TestApplyBackupPermissionDenied(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	fsys.Fail = func(op, path string) error {
		if op == "mkdir" && path == backupDir {
			return &fs.PathError{Op: "mkdir", Path: path, Err: fs.ErrPermission}
		}
		return nil
	}
	e := newEngine(fsys, readyRunner())

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("备份目录不可写应映射为 ErrPrecondition（exit 3），实际: %v", err)
	}
	if !strings.Contains(err.Error(), "sudo fnvm apply vm-ovs") {
		t.Errorf("错误应给出 sudo 命令提示: %v", err)
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("无权限时不应改动原文件")
	}
	wantStep(t, result.Steps, engine.StepBackup, engine.StatusFail)
}

// TestApplyRewritePermissionDenied is the same contract one step later: the
// backup succeeded, but the atomic temp file in the libvirt directory cannot be
// written.
func TestApplyRewritePermissionDenied(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	fsys.Fail = func(op, path string) error {
		if op == "write" && strings.Contains(path, ".fnvm-tmp") {
			return &fs.PathError{Op: "write", Path: path, Err: fs.ErrPermission}
		}
		return nil
	}
	e := newEngine(fsys, readyRunner())

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("目标目录不可写应映射为 ErrPrecondition（exit 3），实际: %v", err)
	}
	if !strings.Contains(err.Error(), "sudo fnvm apply vm-ovs") {
		t.Errorf("错误应给出 sudo 命令提示: %v", err)
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("无权限时不应留下半截文件")
	}
	wantStep(t, result.Steps, engine.StepRewrite, engine.StatusFail)
}

// TestApplyNonPermissionErrorStaysRuntime protects the other side of the
// mapping: only permission failures become preconditions. A genuine IO failure
// (here: ENOTDIR/ENOENT while creating the backup directory) must keep exit
// code 1.
func TestApplyNonPermissionErrorStaysRuntime(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	fsys.Fail = func(op, path string) error {
		if op == "mkdir" && path == backupDir {
			return &fs.PathError{Op: "mkdir", Path: path, Err: fs.ErrNotExist}
		}
		return nil
	}
	e := newEngine(fsys, readyRunner())

	_, err := e.Apply("vm-ovs", engine.ApplyOptions{})
	if err == nil {
		t.Fatal("应返回错误")
	}
	if errors.Is(err, engine.ErrPrecondition) {
		t.Errorf("非权限 IO 错误不应被吞成前置条件（exit 3）: %v", err)
	}
}

func TestPlanReadOnly(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	e := newEngine(fsys, runner)

	plan, err := e.Plan("vm-ovs", engine.PlanOptions{})
	if err != nil {
		t.Fatalf("Plan 失败: %v", err)
	}
	if !plan.Changed || plan.Diff == "" {
		t.Error("Plan 应报告变更与 diff")
	}
	if fsys.HasCall("write") || fsys.HasCall("rename") || fsys.HasCall("mkdir") {
		t.Errorf("Plan 不应写盘: %v", fsys.Calls)
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("Plan 不应修改文件")
	}
}

func TestEnsureNetworkMissingWithoutFlag(t *testing.T) {
	fsys := testenv.NewMemFS()
	runner := testenv.NewFakeRunner()
	runner.SetOutput("net-list --all", testenv.NetListOutput(false, false, false))
	e := &engine.Engine{FS: fsys, Runner: runner, LibvirtDir: libvirtDir}

	_, err := e.EnsureNetwork(engine.NetworkOptions{})
	if !errors.Is(err, engine.ErrPrecondition) {
		t.Fatalf("err = %v, want ErrPrecondition", err)
	}
	if !strings.Contains(err.Error(), "net-define") {
		t.Errorf("错误应给出修复命令: %v", err)
	}
}

func TestRollbackRestoresOriginal(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	e := newEngine(fsys, runner)

	if _, err := e.Apply("vm-ovs", engine.ApplyOptions{}); err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	if applied(t, fsys) == ovsXML {
		t.Fatal("前提：apply 后文件应已改写")
	}

	result, err := e.Rollback("vm-ovs", engine.RollbackOptions{})
	if err != nil {
		t.Fatalf("Rollback 失败: %v", err)
	}
	if !result.Changed {
		t.Error("rollback 应报告 changed")
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("rollback 后应与原始 XML 逐字节一致")
	}
	if result.SHA256 != sha(ovsXML) {
		t.Errorf("sha256 = %s, want %s", result.SHA256, sha(ovsXML))
	}
	if !runner.Has("define " + vmPath) {
		t.Error("rollback 后应 virsh define")
	}
}

func TestRollbackSpecifiedBackup(t *testing.T) {
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
	oldBackup := filepath.Join(backupDir, "vm-ovs.20260101T000000Z.xml")
	fsys.SeedFile(oldBackup, []byte(ovsXML), 0o600)
	e := newEngine(fsys, nil)

	if _, err := e.Rollback("vm-ovs", engine.RollbackOptions{Backup: oldBackup}); err != nil {
		t.Fatalf("Rollback 失败: %v", err)
	}
	if data := applied(t, fsys); data != ovsXML {
		t.Error("应恢复到指定备份")
	}
}

func TestRollbackNoBackup(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	e := newEngine(fsys, nil)

	_, err := e.Rollback("vm-ovs", engine.RollbackOptions{})
	if !errors.Is(err, engine.ErrNoBackup) {
		t.Fatalf("err = %v, want ErrNoBackup", err)
	}
}

func TestRollbackDryRun(t *testing.T) {
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
	backup := filepath.Join(backupDir, "vm-ovs.20260101T000000Z.xml")
	fsys.SeedFile(backup, []byte(ovsXML), 0o600)
	e := newEngine(fsys, readyRunner())

	if _, err := e.Rollback("vm-ovs", engine.RollbackOptions{DryRun: true}); err != nil {
		t.Fatalf("dry-run Rollback 失败: %v", err)
	}
	if data := applied(t, fsys); data != defaultXML {
		t.Error("dry-run rollback 不应写盘")
	}
}

func TestRollbackSHAVerifyFailure(t *testing.T) {
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
	backup := filepath.Join(backupDir, "vm-ovs.20260101T000000Z.xml")
	fsys.SeedFile(backup, []byte(ovsXML), 0o600)
	fsys.CorruptWrites = true
	e := newEngine(fsys, nil)

	_, err := e.Rollback("vm-ovs", engine.RollbackOptions{})
	if !errors.Is(err, engine.ErrVerify) {
		t.Fatalf("err = %v, want ErrVerify", err)
	}
}

func TestLatestBackupPicksNewest(t *testing.T) {
	fsys := testenv.NewMemFS()
	fsys.SeedFile(vmPath, []byte(defaultXML), 0o600)
	older := filepath.Join(backupDir, "vm-ovs.20260101T000000Z.xml")
	newer := filepath.Join(backupDir, "vm-ovs.20260202T000000Z.xml")
	fsys.SeedFile(older, []byte(ovsXML), 0o600)
	fsys.SeedFile(newer, []byte("<domain><name>vm-ovs</name></domain>"), 0o600)
	e := newEngine(fsys, nil)

	result, err := e.Rollback("vm-ovs", engine.RollbackOptions{})
	if err != nil {
		t.Fatalf("Rollback 失败: %v", err)
	}
	if result.Backup != newer {
		t.Errorf("应选最新备份 %s, got %s", newer, result.Backup)
	}
}

func hasTemp(fsys *testenv.MemFS) bool {
	for _, path := range fsys.Files() {
		if strings.Contains(path, ".fnvm-tmp") {
			return true
		}
	}
	return false
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestApplyDryRunAlwaysExitsZero(t *testing.T) {
	fsys := seededFS(t, ovsXML)
	runner := readyRunner()
	runner.SetOutput("domstate vm-ovs", "running")
	e := newEngine(fsys, runner)

	result, err := e.Apply("vm-ovs", engine.ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run 应总是成功: %v", err)
	}
	if !result.Changed {
		t.Error("dry-run 应报告计划中的变更")
	}
}
