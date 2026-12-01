package tui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"
)

// viewRecorder collects every rendered view. The test goroutine polls it while
// the bubbletea program goroutine renders, so it is mutex-guarded.
type viewRecorder struct {
	mu    sync.Mutex
	views []string
}

func (r *viewRecorder) add(view string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.views = append(r.views, view)
}

func (r *viewRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.views...)
}

// recordingModel wraps Model so the teatest run exposes one readable snapshot
// per rendered frame (the raw program output is a stream of ANSI frames).
type recordingModel struct {
	model    Model
	recorder *viewRecorder
}

func (r recordingModel) Init() tea.Cmd { return r.model.Init() }

func (r recordingModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := r.model.Update(msg)
	r.model = next.(Model)
	return r, cmd
}

func (r recordingModel) View() string {
	view := r.model.View()
	r.recorder.add(view)
	return view
}

func startTeatest(t *testing.T) (*teatest.TestModel, *viewRecorder, *testSeams) {
	t.Helper()
	model, seams := newTestModel(t, nil)
	recorder := &viewRecorder{}
	tm := teatest.NewTestModel(t, recordingModel{model: model, recorder: recorder},
		teatest.WithInitialTermSize(100, 32))
	t.Cleanup(func() { _ = tm.Quit() })
	return tm, recorder, seams
}

// waitForView returns the first view rendered at or after from that contains
// marker.
func waitForView(t *testing.T, recorder *viewRecorder, from int, marker string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		views := recorder.snapshot()
		for i := from; i < len(views); i++ {
			if strings.Contains(views[i], marker) {
				return views[i]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待视图 %q 超时（从第 %d 帧起）", marker, from)
	return ""
}

// lastViewWith returns the most recent recorded view containing marker.
func lastViewWith(recorder *viewRecorder, marker string) string {
	views := recorder.snapshot()
	for i := len(views) - 1; i >= 0; i-- {
		if strings.Contains(views[i], marker) {
			return views[i]
		}
	}
	return ""
}

// compareGolden compares got with testdata/<name>.golden. UPDATE_GOLDEN=1
// rewrites the file; without it the comparison is strict, and a missing golden
// file fails with a clear message instead of comparing against "".
func compareGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("创建 testdata 目录: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("写入黄金文件 %s: %v", path, err)
		}
		t.Logf("已更新黄金文件 %s", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			t.Fatalf("缺少黄金文件 %s；先运行 UPDATE_GOLDEN=1 go test ./internal/tui/... 生成", path)
		}
		t.Fatalf("读取黄金文件 %s: %v", path, err)
	}
	if string(want) != got {
		t.Errorf("黄金文件不一致 %s\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
	}
}

func TestTeatestFullFlow(t *testing.T) {
	tm, recorder, seams := startTeatest(t)

	listView := waitForView(t, recorder, 0, "↑↓/jk 选择")
	for _, want := range []string{"标题", "域名称", "状态", "当前网卡类型", "vm-ovs", "Windows 11 LTSC", "shut off", "bridge"} {
		if !strings.Contains(listView, want) {
			t.Errorf("列表页缺少 %q:\n%s", want, listView)
		}
	}
	compareGolden(t, "teatest_list", listView)

	// Select vm-ovs (second row) and open its plan.
	tm.Send(tea.KeyMsg{Type: tea.KeyDown})
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	planView := waitForView(t, recorder, 0, "动作:")
	for _, want := range []string{
		"计划: Windows 11 LTSC (vm-ovs)",
		"bridge → network=default",
		"--- a/vm-ovs.xml",
		"<source network='default'/>",
		"precheck",
	} {
		if !strings.Contains(planView, want) {
			t.Errorf("计划页缺少 %q:\n%s", want, planView)
		}
	}
	compareGolden(t, "teatest_plan", planView)

	// Confirm and execute.
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	confirmView := waitForView(t, recorder, 0, "y 执行")
	for _, want := range []string{"确认:", "目标文件:", "备份", "需要 root: 否"} {
		if !strings.Contains(confirmView, want) {
			t.Errorf("确认页缺少 %q:\n%s", want, confirmView)
		}
	}
	compareGolden(t, "teatest_confirm", confirmView)

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	resultView := waitForView(t, recorder, 0, "结果: ")
	for _, want := range []string{
		"结果: 已切换为 network=default",
		"备份: /fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml",
		"sudo fnvm rollback vm-ovs --backup /fake/etc/libvirt/qemu/fnvm-backups/vm-ovs.20261201T000000Z.xml",
		"verify",
	} {
		if !strings.Contains(resultView, want) {
			t.Errorf("结果页缺少 %q:\n%s", want, resultView)
		}
	}
	compareGolden(t, "teatest_result", resultView)

	if seams.applier.applyCalls != 1 {
		t.Errorf("Apply 调用次数 = %d，期望 1", seams.applier.applyCalls)
	}

	// q exits the program; the final session stream must show the result screen.
	// A WindowSizeMsg forces one more repaint first so the result frame is
	// already written when q is processed. Earlier screens (list/plan/confirm)
	// are asserted through the recorder and goldens above: the renderer
	// coalesces fast intermediate frames, so requiring them in the raw stream
	// would make this test timing dependent.
	frames := len(recorder.snapshot())
	tm.Send(tea.WindowSizeMsg{Width: 100, Height: 32})
	waitForView(t, recorder, frames, "已切换为 network=default")
	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	final, err := io.ReadAll(tm.FinalOutput(t, teatest.WithFinalTimeout(5*time.Second)))
	if err != nil {
		t.Fatalf("读取最终输出: %v", err)
	}
	for _, want := range []string{"结果: 已切换为 network=default", "sudo fnvm rollback vm-ovs", "verify"} {
		if !bytes.Contains(final, []byte(want)) {
			t.Errorf("最终会话输出缺少 %q:\n%s", want, final)
		}
	}
}

func TestTeatestCancelPath(t *testing.T) {
	tm, recorder, seams := startTeatest(t)

	waitForView(t, recorder, 0, "↑↓/jk 选择")
	tm.Send(tea.KeyMsg{Type: tea.KeyDown})
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	waitForView(t, recorder, 0, "动作:")

	frames := len(recorder.snapshot())
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	waitForView(t, recorder, frames, "y 执行")

	cancelFrom := len(recorder.snapshot())
	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	cancelled := waitForView(t, recorder, cancelFrom, "enter 继续")
	if strings.Contains(cancelled, "确认:") {
		t.Errorf("取消后仍停留在确认页:\n%s", cancelled)
	}
	if seams.applier.applyCalls != 0 {
		t.Errorf("取消路径不应执行 Apply，调用 %d 次", seams.applier.applyCalls)
	}

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

func TestTeatestSmallTerminal(t *testing.T) {
	model, _ := newTestModel(t, nil)
	tm := teatest.NewTestModel(t, model, teatest.WithInitialTermSize(60, 20))
	t.Cleanup(func() { _ = tm.Quit() })

	teatest.WaitFor(t, tm.Output(), func(out []byte) bool {
		// The folded table keeps the title/state/NIC columns and drops the
		// domain column entirely.
		return bytes.Contains(out, []byte("Windows 11 LTSC")) &&
			bytes.Contains(out, []byte("标题")) &&
			!bytes.Contains(out, []byte("域名称"))
	}, teatest.WithDuration(5*time.Second))

	tm.Send(tea.KeyMsg{Type: tea.KeyDown})
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	teatest.WaitFor(t, tm.Output(), func(out []byte) bool {
		return bytes.Contains(out, []byte("动作:"))
	}, teatest.WithDuration(5*time.Second))

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}
