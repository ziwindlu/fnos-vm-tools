package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ziwindlu/fnos-vm-tools/internal/tui"
)

// withTTY swaps the terminal and program seams for the duration of one test.
func withTTY(t *testing.T, tty bool) *int {
	t.Helper()
	oldTTY, oldRun := isTTY, runProgram
	called := 0
	isTTY = func() bool { return tty }
	runProgram = func(tui.Model) error {
		called++
		return nil
	}
	t.Cleanup(func() {
		isTTY, runProgram = oldTTY, oldRun
	})
	return &called
}

func TestTUIExplicitOnTTY(t *testing.T) {
	called := withTTY(t, true)
	code, stdout, stderr := run(t, "tui", "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if *called != 1 {
		t.Fatalf("交互界面启动次数 = %d，期望 1", *called)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("TUI 接管终端前不应写 stdout: %q", stdout)
	}
}

func TestBareFnvmEntersTUIOnTTY(t *testing.T) {
	called := withTTY(t, true)
	code, _, stderr := run(t, "--root", fakeroot(t), "--no-virsh")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if *called != 1 {
		t.Fatalf("无参数 + TTY 应直接进入 TUI，启动次数 = %d", *called)
	}
}

func TestTUINonTTYExits2(t *testing.T) {
	called := withTTY(t, false)
	code, stdout, stderr := run(t, "tui")
	if code != 2 {
		t.Fatalf("非 TTY 下 fnvm tui exit = %d，期望 2", code)
	}
	if *called != 0 {
		t.Fatal("非 TTY 下不应启动交互界面")
	}
	combined := stdout + stderr
	for _, want := range []string{"TTY", "list / plan / apply"} {
		if !strings.Contains(combined, want) {
			t.Errorf("非 TTY 提示缺少 %q:\n%s", want, combined)
		}
	}
}

func TestBareFnvmNonTTYPrintsHelpAndExits2(t *testing.T) {
	called := withTTY(t, false)
	code, stdout, _ := run(t)
	if code != 2 {
		t.Fatalf("无参数 + 非 TTY exit = %d，期望 2", code)
	}
	if *called != 0 {
		t.Fatal("非 TTY 下不应启动交互界面")
	}
	for _, want := range []string{"fnvm", "list", "plan", "apply", "rollback", "net", "tui"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("帮助输出缺少 %q:\n%s", want, stdout)
		}
	}
}

func TestTUIMissingVMDirStillStarts(t *testing.T) {
	called := withTTY(t, true)
	code, _, stderr := run(t, "tui", "--root", t.TempDir())
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if *called != 1 {
		t.Fatalf("交互界面启动次数 = %d", *called)
	}
}

func TestTUIRejectsJSON(t *testing.T) {
	called := withTTY(t, true)
	code, stdout, _ := run(t, "tui", "--json")
	if code != 2 {
		t.Fatalf("--json exit = %d，期望 2", code)
	}
	if *called != 0 {
		t.Fatal("--json 下不应启动交互界面")
	}
	// --json 失败也要输出结构化错误（stdout 上一条 JSON 文档）。
	var envelope struct {
		Error struct {
			Code    int    `json:"code"`
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("--json 失败输出不是合法 JSON: %v\n%s", err, stdout)
	}
	if envelope.Error.Code != 2 || envelope.Error.Kind != "usage" {
		t.Errorf("错误码/类型 = %+v，期望 code=2 kind=usage", envelope.Error)
	}
	if !strings.Contains(envelope.Error.Message, "--json") {
		t.Errorf("错误信息未说明 --json 不支持: %+v", envelope.Error)
	}
}

func TestTUIRejectsArguments(t *testing.T) {
	called := withTTY(t, true)
	code, _, stderr := run(t, "tui", "vm-ovs")
	if code != 2 {
		t.Fatalf("多余参数 exit = %d，期望 2", code)
	}
	if *called != 0 {
		t.Fatal("参数非法时不应启动交互界面")
	}
	if !strings.Contains(stderr, "不接受参数") {
		t.Errorf("stderr 未说明参数非法: %s", stderr)
	}
}
