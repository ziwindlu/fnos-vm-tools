package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// --- seams ----------------------------------------------------------------

type fakeScanner struct {
	result vm.ScanResult
	err    error
	calls  int
}

func (f *fakeScanner) Scan() (vm.ScanResult, error) {
	f.calls++
	return f.result, f.err
}

type fakeApplier struct {
	plan     engine.Plan
	planErr  error
	result   engine.ApplyResult
	applyErr error

	planCalls  int
	applyCalls int
	lastQuery  string
	lastOpts   engine.ApplyOptions
	steps      []engine.Step
	stepsCh    chan engine.Step
}

func (f *fakeApplier) Plan(query string, opts engine.PlanOptions) (engine.Plan, error) {
	f.planCalls++
	f.lastQuery = query
	if f.planErr != nil {
		return engine.Plan{}, f.planErr
	}
	return f.plan, nil
}

func (f *fakeApplier) Apply(query string, opts engine.ApplyOptions) (engine.ApplyResult, error) {
	f.applyCalls++
	f.lastQuery = query
	f.lastOpts = opts
	if f.stepsCh != nil {
		for _, step := range f.steps {
			select {
			case f.stepsCh <- step:
			default:
			}
		}
	}
	if f.applyErr != nil {
		return f.result, f.applyErr
	}
	return f.result, nil
}

// --- fixtures -------------------------------------------------------------

func fixtureVMs() []vm.VM {
	return []vm.VM{
		{
			DomainName: "vm-default",
			Title:      "Ubuntu 24.04",
			State:      "shut off",
			FilePath:   "/fake/etc/libvirt/qemu/vm-default.xml",
			Interfaces: []libvirtxml.Interface{{Type: "network", Source: "default", SourceKind: "network", MAC: "52:54:00:00:00:01"}},
		},
		{
			DomainName: "vm-ovs",
			Title:      "Windows 11 LTSC",
			State:      "shut off",
			FilePath:   "/fake/etc/libvirt/qemu/vm-ovs.xml",
			Interfaces: []libvirtxml.Interface{{Type: "bridge", Source: "enp9s0-ovs", MAC: "ba:c6:8a:28:bb:f4", VirtualPort: "openvswitch"}},
		},
		{
			DomainName: "vm-running",
			Title:      "Debian 12",
			State:      "running",
			FilePath:   "/fake/etc/libvirt/qemu/vm-running.xml",
			Interfaces: []libvirtxml.Interface{{Type: "bridge", Source: "br0", MAC: "52:54:00:00:00:03"}},
		},
	}
}

func fixturePlan() engine.Plan {
	return engine.Plan{
		VM:   engine.VMInfo{Name: "vm-ovs", Title: "Windows 11 LTSC", State: "shut off", File: "/fake/etc/libvirt/qemu/vm-ovs.xml"},
		Path: "/fake/etc/libvirt/qemu/vm-ovs.xml",
		Interface: libvirtxml.Interface{
			Type: "bridge", MAC: "ba:c6:8a:28:bb:f4", Source: "enp9s0-ovs", VirtualPort: "openvswitch",
		},
		Changed: true,
		Reason:  "bridge → network=default，将移除 OVS virtualport 与 bridge source",
		Diff:    "--- a/vm-ovs.xml\n+++ b/vm-ovs.xml\n@@ -1,4 +1,4 @@\n-  <interface type='bridge'>\n+  <interface type='network'>\n     <mac address='ba:c6:8a:28:bb:f4'/>\n-    <source bridge='enp9s0-ovs'/>\n+    <source network='default'/>\n",
		Backup:  "/fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml",
		SHA256:  "0123456789abcdef",
		Network: engine.NetworkStatus{Name: "default", Defined: true, Active: true, Autostart: true},
		Steps: []engine.Step{
			{Name: engine.StepPrecheck, Status: engine.StatusOK, Detail: "前置条件通过"},
			{Name: engine.StepBackup, Status: engine.StatusPending, Detail: "备份到 /fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml"},
			{Name: engine.StepRewrite, Status: engine.StatusPending, Detail: "原子写回 /fake/etc/libvirt/qemu/vm-ovs.xml"},
			{Name: engine.StepDefine, Status: engine.StatusPending, Detail: "virsh define /fake/etc/libvirt/qemu/vm-ovs.xml"},
			{Name: engine.StepNetEnsure, Status: engine.StatusPending, Detail: "default 网络已就绪"},
			{Name: engine.StepVerify, Status: engine.StatusPending, Detail: "校验写回后的 XML"},
		},
		Warnings: []string{},
	}
}

func fixtureResult() engine.ApplyResult {
	plan := fixturePlan()
	result := engine.ApplyResult{Plan: plan}
	result.Steps = []engine.Step{
		{Name: engine.StepPrecheck, Status: engine.StatusOK, Detail: "前置条件通过"},
		{Name: engine.StepBackup, Status: engine.StatusOK, Detail: "已备份到 " + plan.Backup},
		{Name: engine.StepRewrite, Status: engine.StatusOK, Detail: "已原子写回 " + plan.Path},
		{Name: engine.StepDefine, Status: engine.StatusOK, Detail: "virsh define " + plan.Path},
		{Name: engine.StepNetEnsure, Status: engine.StatusOK, Detail: "default 网络已就绪"},
		{Name: engine.StepVerify, Status: engine.StatusOK, Detail: "写回内容与计划一致，网卡已为 network=default"},
	}
	return result
}

// --- helpers --------------------------------------------------------------

type testSeams struct {
	scanner *fakeScanner
	applier *fakeApplier
	steps   chan engine.Step
}

func newTestModel(t *testing.T, probe func(string) bool) (Model, *testSeams) {
	t.Helper()
	seams := &testSeams{
		scanner: &fakeScanner{result: vm.ScanResult{VMs: fixtureVMs(), Warnings: []string{}}},
		applier: &fakeApplier{plan: fixturePlan(), result: fixtureResult()},
		steps:   make(chan engine.Step, 64),
	}
	model := New(Config{
		Scanner:    seams.scanner,
		Applier:    seams.applier,
		Dir:        "/fake/etc/libvirt/qemu",
		Steps:      seams.steps,
		WriteProbe: probe,
		NoColor:    true,
	})
	seams.applier.steps = fixtureResult().Steps
	seams.applier.stepsCh = seams.steps
	return model, seams
}

// run resolves one command (including batched commands) and feeds the resulting
// messages into the model.
func run(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return m, nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var last tea.Cmd
		for _, child := range batch {
			m, last = run(t, m, child)
		}
		return m, last
	}
	return send(t, m, msg)
}

func send(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	model, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回了非 Model 类型: %T", next)
	}
	return model, cmd
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func press(t *testing.T, m Model, keys ...string) (Model, tea.Cmd) {
	t.Helper()
	var last tea.Cmd
	for _, k := range keys {
		m, last = send(t, m, key(k))
	}
	return m, last
}

// scanned returns a model that has completed its first scan and is on the list
// screen.
func scanned(t *testing.T, probe func(string) bool) (Model, *testSeams) {
	t.Helper()
	model, seams := newTestModel(t, probe)
	model, _ = run(t, model, model.Init())
	if model.screen != ScreenList {
		t.Fatalf("首屏 = %v，期望列表页", model.screen)
	}
	return model, seams
}

func assertContains(t *testing.T, view string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(view, want) {
			t.Errorf("视图缺少 %q：\n%s", want, view)
		}
	}
}

func assertNotContains(t *testing.T, view string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if strings.Contains(view, want) {
			t.Errorf("视图不应包含 %q：\n%s", want, view)
		}
	}
}

// --- scanning -------------------------------------------------------------

func TestScanEntersList(t *testing.T) {
	model, seams := newTestModel(t, nil)
	cmd := model.Init()
	if cmd == nil {
		t.Fatal("Init 未返回扫描命令")
	}
	model, _ = run(t, model, cmd)
	if model.screen != ScreenList {
		t.Fatalf("screen = %v, 期望列表页", model.screen)
	}
	if seams.scanner.calls != 1 {
		t.Errorf("扫描次数 = %d，期望 1", seams.scanner.calls)
	}
	view := model.View()
	assertContains(t, view, "标题", "域名称", "状态", "当前网卡类型", "Windows 11 LTSC", "vm-ovs", "shut off", "bridge")
	assertContains(t, view, "扫描目录: /fake/etc/libvirt/qemu")
}

func TestScanErrorAllowsRetry(t *testing.T) {
	model, seams := newTestModel(t, nil)
	seams.scanner.err = errors.New("vm: 读取目录 /nope: no such file or directory")
	model, _ = run(t, model, model.Init())
	if model.screen != ScreenScanning {
		t.Fatalf("扫描失败后 screen = %v，期望留在扫描页", model.screen)
	}
	view := model.View()
	assertContains(t, view, "no such file or directory", "r 重试", "q 退出")

	// r retries the scan; the seam now answers successfully.
	seams.scanner.err = nil
	model, cmd := press(t, model, "r")
	if cmd == nil {
		t.Fatal("r 未返回重扫命令")
	}
	model, _ = run(t, model, cmd)
	if model.screen != ScreenList {
		t.Fatalf("重试后 screen = %v，期望列表页", model.screen)
	}
}

func TestEmptyDirectoryIsReadable(t *testing.T) {
	model, seams := newTestModel(t, nil)
	seams.scanner.result = vm.ScanResult{}
	model, _ = run(t, model, model.Init())
	view := model.View()
	assertContains(t, view, "未发现任何虚拟机", "r 重试", "q 退出")
}

func TestQuitFromScanError(t *testing.T) {
	model, seams := newTestModel(t, nil)
	seams.scanner.err = errors.New("boom")
	model, _ = run(t, model, model.Init())
	_, cmd := press(t, model, "q")
	if cmd == nil {
		t.Fatal("q 未返回退出命令")
	}
	if msg := cmd(); msg != tea.Quit() {
		t.Errorf("q 返回 %v，期望 tea.Quit", msg)
	}
}

// --- list screen ----------------------------------------------------------

func TestListNavigation(t *testing.T) {
	model, _ := scanned(t, nil)
	if model.cursor != 0 {
		t.Fatalf("初始 cursor = %d", model.cursor)
	}
	model, _ = press(t, model, "down")
	if model.cursor != 1 {
		t.Fatalf("down 后 cursor = %d，期望 1", model.cursor)
	}
	model, _ = press(t, model, "j")
	if model.cursor != 2 {
		t.Fatalf("j 后 cursor = %d，期望 2", model.cursor)
	}
	model, _ = press(t, model, "down")
	if model.cursor != 2 {
		t.Fatalf("末尾 down 后 cursor = %d，期望停在第 2 行", model.cursor)
	}
	model, _ = press(t, model, "up", "k", "k")
	if model.cursor != 0 {
		t.Fatalf("连续上移后 cursor = %d，期望 0", model.cursor)
	}
	view := model.View()
	assertContains(t, view, "▸ Ubuntu 24.04")
}

func TestListFilter(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = press(t, model, "/")
	model, _ = press(t, model, "u", "b", "u")
	view := model.View()
	assertContains(t, view, "过滤: ubu", "Ubuntu 24.04")
	assertNotContains(t, view, "Windows 11 LTSC")

	// Live filtering leaves one row, so navigation is clamped.
	model, _ = press(t, model, "down", "down")
	if model.cursor != 0 {
		t.Fatalf("过滤后 cursor = %d，期望 0", model.cursor)
	}

	// Enter keeps the filter and leaves input mode.
	model, _ = press(t, model, "enter")
	view = model.View()
	assertContains(t, view, "Ubuntu 24.04")
	assertNotContains(t, view, "过滤: ubu")

	// esc inside the filter clears it.
	model, _ = press(t, model, "/", "esc")
	view = model.View()
	assertContains(t, view, "Windows 11 LTSC", "Debian 12")
}

func TestEmptyFilterResultShowsHint(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = press(t, model, "/")
	model, _ = press(t, model, "z", "z", "z")
	view := model.View()
	assertContains(t, view, "没有匹配的虚拟机")
	// enter must not plan anything when the filtered list is empty.
	before := model.screen
	model, cmd := press(t, model, "enter")
	if model.screen != before {
		t.Fatalf("空过滤结果下 enter 改变了屏幕: %v", model.screen)
	}
	if cmd != nil {
		if msg := cmd(); msg != nil {
			t.Errorf("空过滤结果下 enter 产生了命令: %v", msg)
		}
	}
	assertContains(t, model.View(), "没有匹配的虚拟机")
}

func TestHelpOverlay(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = press(t, model, "?")
	view := model.View()
	assertContains(t, view, "帮助", "↑↓/jk", "enter", "过滤", "重扫", "退出")
	model, _ = press(t, model, "?")
	assertNotContains(t, model.View(), "PgUp/PgDn 计划页整页滚动差异", "非 root 或目标文件不可写时")
}

func TestRescan(t *testing.T) {
	model, seams := scanned(t, nil)
	model, cmd := press(t, model, "r")
	if model.screen != ScreenScanning {
		t.Fatalf("r 后 screen = %v，期望扫描页", model.screen)
	}
	model, _ = run(t, model, cmd)
	if model.screen != ScreenList {
		t.Fatalf("重扫后 screen = %v", model.screen)
	}
	if seams.scanner.calls != 2 {
		t.Errorf("扫描次数 = %d，期望 2", seams.scanner.calls)
	}
}

func TestQuitFromList(t *testing.T) {
	model, _ := scanned(t, nil)
	_, cmd := press(t, model, "q")
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("列表页 q 未退出")
	}
}

// --- plan screen ----------------------------------------------------------

func TestEnterPlan(t *testing.T) {
	model, seams := scanned(t, nil)
	model, cmd := press(t, model, "down", "enter") // 选中 vm-ovs
	if model.screen != ScreenPlan {
		t.Fatalf("enter 后 screen = %v，期望计划页", model.screen)
	}
	model, _ = run(t, model, cmd)
	if seams.applier.planCalls != 1 {
		t.Fatalf("Plan 调用次数 = %d", seams.applier.planCalls)
	}
	if seams.applier.lastQuery != "vm-ovs" {
		t.Errorf("Plan 查询 = %q，期望 vm-ovs", seams.applier.lastQuery)
	}
	view := model.View()
	assertContains(t, view, "计划: Windows 11 LTSC (vm-ovs)", "bridge → network=default", "--- a/vm-ovs.xml",
		"+++ b/vm-ovs.xml", "<source network='default'/>", "动作", "precheck")
}

func TestPlanErrorShowsReason(t *testing.T) {
	model, seams := scanned(t, nil)
	seams.applier.planErr = fmt.Errorf("%w: 虚拟机 vm-ovs 有多块网卡", engine.ErrPrecondition)
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	view := model.View()
	assertContains(t, view, "无法生成计划", "有多块网卡", "esc 返回")
	// esc returns to the list.
	model, _ = press(t, model, "esc")
	if model.screen != ScreenList {
		t.Fatalf("计划失败后 esc → %v，期望列表页", model.screen)
	}
}

func longDiff() string {
	var b strings.Builder
	b.WriteString("--- a/vm-ovs.xml\n+++ b/vm-ovs.xml\n")
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&b, "-line-%03d-old\n+line-%03d-new\n", i, i)
	}
	return b.String()
}

func planWithLongDiff(t *testing.T) (Model, *testSeams) {
	t.Helper()
	model, seams := scanned(t, nil)
	plan := fixturePlan()
	plan.Diff = longDiff()
	seams.applier.plan = plan
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	if model.screen != ScreenPlan {
		t.Fatalf("screen = %v，期望计划页", model.screen)
	}
	return model, seams
}

func TestDiffScrollsWithoutLosingContent(t *testing.T) {
	model, _ := planWithLongDiff(t)
	view := model.View()
	assertContains(t, view, "line-001-old", "差异 第 1-14 行 / 共 242 行")
	// The tail of the diff must be reachable.
	model, _ = press(t, model, "end")
	view = model.View()
	assertContains(t, view, "line-120-new", "共 242 行")
	model, _ = press(t, model, "home")
	assertContains(t, model.View(), "line-001-old")
	model, _ = press(t, model, "pgdown")
	assertNotContains(t, model.View(), "line-001-old")

	// Walking through every page must expose the whole diff.
	model, _ = press(t, model, "home")
	seen := model.View()
	for i := 0; i < 60; i++ {
		model, _ = press(t, model, "pgdown")
		seen += model.View()
	}
	for _, want := range []string{"line-001-old", "line-060-new", "line-120-new"} {
		if !strings.Contains(seen, want) {
			t.Errorf("滚动过程未出现 %q", want)
		}
	}
}

func TestPlanBackToDetailList(t *testing.T) {
	model, _ := scanned(t, nil)
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	model, _ = press(t, model, "esc")
	if model.screen != ScreenList {
		t.Fatalf("esc 后 screen = %v，期望列表页", model.screen)
	}
}

// --- confirm screen -------------------------------------------------------

func TestEnterConfirm(t *testing.T) {
	model, _ := planOn(t, nil)
	model, _ = press(t, model, "enter")
	if model.screen != ScreenConfirm {
		t.Fatalf("计划页 enter → %v，期望确认页", model.screen)
	}
	view := model.View()
	assertContains(t, view, "确认", "/fake/etc/libvirt/qemu/vm-ovs.xml",
		"/fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml", "y 执行", "n/esc 返回")
}

func TestConfirmCancel(t *testing.T) {
	model, _ := planOn(t, nil)
	model, _ = press(t, model, "enter", "n")
	if model.screen != ScreenPlan {
		t.Fatalf("n 后 screen = %v，期望计划页", model.screen)
	}
	model, _ = press(t, model, "enter", "esc")
	if model.screen != ScreenPlan {
		t.Fatalf("esc 后 screen = %v，期望计划页", model.screen)
	}
}

func TestConfirmApply(t *testing.T) {
	model, seams := planOn(t, nil)
	model, cmd := press(t, model, "enter", "y")
	if model.screen != ScreenExecuting {
		t.Fatalf("y 后 screen = %v，期望执行页", model.screen)
	}
	assertContains(t, model.View(), "执行中", "precheck")
	model, _ = run(t, model, cmd)
	if model.screen != ScreenResult {
		t.Fatalf("执行结束 screen = %v，期望结果页", model.screen)
	}
	if seams.applier.applyCalls != 1 {
		t.Fatalf("Apply 调用次数 = %d", seams.applier.applyCalls)
	}
	if !seams.applier.lastOpts.Force {
		t.Error("TUI 确认后应以 Force 执行（确认页即 --force 的交互确认）")
	}
	if seams.applier.lastOpts.ExpectSHA256 != fixturePlan().SHA256 {
		t.Errorf("Apply 未带上 plan 的 sha256: %q", seams.applier.lastOpts.ExpectSHA256)
	}
	view := model.View()
	assertContains(t, view, "结果: 已切换为 network=default", "备份: /fake/etc/libvirt/qemu/fnvm-backups/",
		"sudo fnvm rollback vm-ovs --backup /fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml",
		"r 重扫", "q 退出")
}

// planOn returns a model sitting on the plan screen for vm-ovs.
func planOn(t *testing.T, probe func(string) bool) (Model, *testSeams) {
	t.Helper()
	model, seams := scanned(t, probe)
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	if model.screen != ScreenPlan {
		t.Fatalf("screen = %v，期望计划页", model.screen)
	}
	return model, seams
}

// --- running VM warning ---------------------------------------------------

func TestConfirmShowsRunningWarning(t *testing.T) {
	model, seams := newTestModel(t, nil)
	plan := fixturePlan()
	plan.VM.State = "running"
	seams.applier.plan = plan
	model, _ = run(t, model, model.Init())
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	model, _ = press(t, model, "enter")
	view := model.View()
	assertContains(t, view, "运行中", "下次启动生效")
}

// --- no-op plan -----------------------------------------------------------

func TestNoChangePlanExplainsNoop(t *testing.T) {
	model, seams := newTestModel(t, nil)
	plan := fixturePlan()
	plan.Changed = false
	plan.Diff = ""
	plan.Backup = ""
	plan.Reason = "无需变更：网卡已是 network=default"
	seams.applier.plan = plan
	model, _ = run(t, model, model.Init())
	model, cmd := press(t, model, "enter") // 第一行 vm-default
	model, _ = run(t, model, cmd)
	view := model.View()
	assertContains(t, view, "无需变更", "network=default")
}

// --- execution progress ---------------------------------------------------

func TestExecutingIgnoresKeys(t *testing.T) {
	model, _ := planOn(t, nil)
	model, _ = press(t, model, "enter", "y")
	for _, k := range []string{"q", "esc", "ctrl+c", "enter", "n"} {
		next, cmd := send(t, model, key(k))
		if next.screen != ScreenExecuting {
			t.Fatalf("执行中按 %q 离开了执行页: %v", k, next.screen)
		}
		if cmd != nil {
			if msg := cmd(); msg == tea.Quit() {
				t.Fatalf("执行中按 %q 触发了退出", k)
			}
		}
		model = next
	}
	assertContains(t, model.View(), "执行中，请勿中断")
}

func TestStepProgressUpdatesView(t *testing.T) {
	model, _ := planOn(t, nil)
	model, _ = press(t, model, "enter", "y")
	model, _ = send(t, model, stepMsg{runID: model.runID, step: engine.Step{
		Name: engine.StepBackup, Status: engine.StatusRunning, Detail: "备份 /fake/etc/libvirt/qemu/vm-ovs.xml",
	}})
	view := model.View()
	assertContains(t, view, "backup", "running", "备份 /fake/etc/libvirt/qemu/vm-ovs.xml")
	if !strings.Contains(view, "pending") && !strings.Contains(view, "ok") {
		t.Errorf("执行页应同时展示其他步骤状态：\n%s", view)
	}
	model, _ = send(t, model, stepMsg{runID: model.runID, step: engine.Step{
		Name: engine.StepBackup, Status: engine.StatusOK, Detail: "已备份到 /fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml",
	}})
	assertContains(t, model.View(), "已备份到")
}

// --- stale async messages (regression 3-1 / 3-2) --------------------------

func stepStatus(model Model, name string) engine.StepStatus {
	for _, step := range model.steps {
		if step.Name == name {
			return step.Status
		}
	}
	return ""
}

func TestStalePlanDoneIsIgnored(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = press(t, model, "enter") // 选中第一行 vm-default，请求代次 1
	firstSeq := model.planSeq
	model, _ = press(t, model, "esc") // 计划未返回时退回列表
	model, _ = press(t, model, "down")
	model, _ = press(t, model, "enter") // 选中 vm-ovs，请求代次 2
	if model.planSeq == firstSeq {
		t.Fatalf("新的计划请求应生成新的代次（都是 %d）", firstSeq)
	}

	stale := engine.Plan{VM: engine.VMInfo{Name: "vm-default"}}
	model, _ = send(t, model, planDoneMsg{seq: firstSeq, plan: stale})
	if model.plan.VM.Name == "vm-default" {
		t.Fatal("过期的 planDoneMsg 覆盖了当前 VM 的计划（缺少代次判断）")
	}

	fresh := engine.Plan{VM: engine.VMInfo{Name: "vm-ovs"}}
	model, _ = send(t, model, planDoneMsg{seq: model.planSeq, plan: fresh})
	if model.plan.VM.Name != "vm-ovs" {
		t.Errorf("当前代次的计划未生效：%q", model.plan.VM.Name)
	}
}

func TestStaleStepFromPreviousRunIsIgnored(t *testing.T) {
	model, _ := planOn(t, nil)
	model, _ = press(t, model, "enter", "y")
	runID := model.runID
	if runID == 0 {
		t.Fatal("开始执行时应分配 run id")
	}

	// 上一轮 apply 残留的 step，不得落到这一轮执行页。
	model, _ = send(t, model, stepMsg{runID: runID - 1, step: engine.Step{
		Name: engine.StepBackup, Status: engine.StatusOK, Detail: "上一轮运行残留的备份",
	}})
	if got := stepStatus(model, engine.StepBackup); got != engine.StatusPending {
		t.Errorf("残留 stepMsg 改写了本轮步骤状态：%q（缺少 run id 判断）", got)
	}

	model, _ = send(t, model, stepMsg{runID: runID, step: engine.Step{
		Name: engine.StepBackup, Status: engine.StatusRunning, Detail: "备份中",
	}})
	if got := stepStatus(model, engine.StepBackup); got != engine.StatusRunning {
		t.Errorf("本轮 stepMsg 未生效：%q", got)
	}
}

func TestHelpDescribesGAndGOrder(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = press(t, model, "?")
	view := model.View()
	assertContains(t, view, "g 开头", "G 末尾")
	assertNotContains(t, view, "跳到底部/顶部")
}

func TestListHeaderUsesSpecColumnName(t *testing.T) {
	model, _ := scanned(t, nil)
	assertContains(t, model.View(), "当前网卡类型")
}

func TestApplyFailureShowsAutoRollback(t *testing.T) {
	model, seams := planOn(t, nil)
	result := fixtureResult()
	result.RolledBack = true
	result.Error = "步骤 define 失败: virsh: error: failed to define domain"
	seams.applier.result = result
	seams.applier.applyErr = errors.New("步骤 define 失败: virsh: error: failed to define domain")
	model, cmd := press(t, model, "enter", "y")
	model, _ = run(t, model, cmd)
	if model.screen != ScreenResult {
		t.Fatalf("screen = %v，期望结果页", model.screen)
	}
	view := model.View()
	assertContains(t, view, "结果: 失败", "已自动回滚", "备份: /fake/etc/libvirt/qemu/fnvm-backups/",
		"sudo fnvm rollback vm-ovs")
}

func TestNoopApplyResult(t *testing.T) {
	model, seams := planOn(t, nil)
	plan := fixturePlan()
	plan.Changed = false
	plan.Diff = ""
	plan.Backup = ""
	result := engine.ApplyResult{Plan: plan}
	result.Steps = []engine.Step{{Name: engine.StepPrecheck, Status: engine.StatusOK, Detail: "前置条件通过"}}
	seams.applier.plan = plan
	seams.applier.result = result
	model, cmd := press(t, model, "enter", "y")
	model, _ = run(t, model, cmd)
	assertContains(t, model.View(), "结果: 无需变更")
}

func TestResultRescan(t *testing.T) {
	model, _ := planOn(t, nil)
	model, cmd := press(t, model, "enter", "y")
	model, _ = run(t, model, cmd)
	model, cmd = press(t, model, "r")
	if model.screen != ScreenScanning {
		t.Fatalf("结果页 r → %v，期望扫描页", model.screen)
	}
	model, _ = run(t, model, cmd)
	if model.screen != ScreenList {
		t.Fatalf("重扫后 screen = %v", model.screen)
	}
}

// --- read-only degradation ------------------------------------------------

func TestNeedsRootBlocksConfirm(t *testing.T) {
	model, seams := planOn(t, func(string) bool { return false })
	view := model.View()
	assertContains(t, view, "需要 sudo", "sudo fnvm apply vm-ovs")

	model, cmd := press(t, model, "enter")
	if model.screen != ScreenPlan {
		t.Fatalf("不可写时 enter → %v，期望留在计划页", model.screen)
	}
	if cmd != nil {
		if msg := cmd(); msg != nil {
			t.Errorf("不可写时 enter 产生了命令: %v", msg)
		}
	}
	if seams.applier.applyCalls != 0 {
		t.Errorf("不可写时不应发起写操作，Apply 调用 %d 次", seams.applier.applyCalls)
	}
	assertContains(t, model.View(), "需要 root 权限")
}

func TestWritablePlanAllowsConfirm(t *testing.T) {
	model, _ := planOn(t, func(path string) bool {
		if path != "/fake/etc/libvirt/qemu/vm-ovs.xml" {
			t.Errorf("WriteProbe 收到异常路径 %q", path)
		}
		return true
	})
	assertNotContains(t, model.View(), "需要 sudo")
	model, _ = press(t, model, "enter")
	if model.screen != ScreenConfirm {
		t.Fatalf("可写时 enter → %v，期望确认页", model.screen)
	}
}

// --- layout ---------------------------------------------------------------

func TestSmallWindowFoldsColumns(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = send(t, model, tea.WindowSizeMsg{Width: 72, Height: 20})
	view := model.View()
	assertContains(t, view, "标题", "Windows 11 LTSC")
	assertNotContains(t, view, "域名称")
	// Restoring the size restores the full table.
	model, _ = send(t, model, tea.WindowSizeMsg{Width: 120, Height: 40})
	assertContains(t, model.View(), "域名称")
}

func TestTinyWindowDoesNotPanic(t *testing.T) {
	model, _ := scanned(t, nil)
	model, _ = send(t, model, tea.WindowSizeMsg{Width: 20, Height: 8})
	if strings.TrimSpace(model.View()) == "" {
		t.Fatal("极小窗口下列表页渲染为空")
	}
	model, cmd := press(t, model, "down", "enter")
	model, _ = run(t, model, cmd)
	model, _ = send(t, model, tea.WindowSizeMsg{Width: 20, Height: 8})
	if strings.TrimSpace(model.View()) == "" {
		t.Fatal("极小窗口下计划页渲染为空")
	}
}

func TestNoColorHasNoANSI(t *testing.T) {
	// Force a color-capable profile so the assertion is meaningful; the model
	// must still emit plain text when colors are disabled (--no-color/NO_COLOR).
	defer lipgloss.SetColorProfile(termenv.Ascii)
	lipgloss.SetColorProfile(termenv.TrueColor)

	model, _ := newTestModel(t, nil) // NoColor: true
	model, _ = run(t, model, model.Init())
	plain := model.View()
	if strings.Contains(plain, "\x1b[") {
		t.Errorf("--no-color 视图仍含 ANSI 转义：\n%q", plain)
	}

	base, _ := newTestModel(t, nil)
	base.cfg.NoColor = false
	colored := New(base.cfg)
	colored, _ = run(t, colored, colored.Init())
	if !strings.Contains(colored.View(), "\x1b[") {
		t.Error("启用颜色时视图应含 ANSI 转义，否则该测试无法证明 no-color 生效")
	}
}
