package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/tui"
)

// isTTY reports whether stdout is an interactive terminal. It is a variable so
// both branches of the dispatch can be tested without a real terminal.
var isTTY = func() bool {
	return term.IsTerminal(int(os.Stdout.Fd()))
}

// runProgram launches the bubbletea program. Tests replace it to assert the
// dispatch without touching a terminal.
var runProgram = func(model tui.Model) error {
	return tui.Run(model)
}

// tuiOrHelp enters the TUI for a bare `fnvm` on an interactive terminal;
// otherwise it prints the help and exits 2 (spec §5: 非 TTY 时打印帮助并退出 2).
func tuiOrHelp(cmd *cobra.Command, opts *Options) error {
	if isTTY() {
		return runTUI(cmd, opts)
	}
	_ = cmd.Help()
	return usageErrorf("缺少子命令（list / plan / apply / rollback / net / tui）；非终端环境不自动进入 TUI")
}

func newTUICmd(opts *Options) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "启动交互界面：扫描 → 列表 → 计划 → 确认 → 执行 → 结果",
		Long: `启动全键盘交互界面。

屏幕流转：扫描中 → VM 列表 → 计划/差异 → 确认 → 执行进度 → 结果。
界面与 CLI 共用同一个 engine：先 plan 再 apply，带上 plan 时的 sha256，
因此 plan 之后文件被改动会以状态冲突拒绝覆盖。

需要 stdout 是交互终端；非 TTY 调用会打印提示并退出码 2。`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return usageErrorf("tui 不接受参数（收到 %q）", args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTUI(cmd, opts)
		},
	}
}

func runTUI(cmd *cobra.Command, opts *Options) error {
	if !isTTY() {
		return usageErrorf("fnvm tui 需要交互终端（stdout 不是 TTY）；非交互环境请使用 list / plan / apply 子命令")
	}
	if opts.JSON || opts.Quiet {
		return usageErrorf("fnvm tui 是交互界面，不支持 --json / --quiet")
	}

	eng := newEngineFor(opts)
	// The engine reports each step through OnStep; the channel turns that into
	// bubbletea messages so execution progress never blocks the update loop.
	steps := make(chan engine.Step, 32)
	eng.OnStep = func(step engine.Step) {
		select {
		case steps <- step:
		default: // the final result carries the authoritative step list
		}
	}

	model := tui.New(tui.Config{
		Scanner:    newScanner(opts),
		Applier:    eng,
		Dir:        libvirtDir(opts),
		Steps:      steps,
		WriteProbe: writableByUser,
		NoColor:    opts.NoColor || os.Getenv("NO_COLOR") != "",
	})
	if err := runProgram(model); err != nil {
		return fmt.Errorf("交互界面异常退出: %w", err)
	}
	return nil
}

// writableByUser probes whether the current user may write path. It opens the
// file for writing and closes it at once: no bytes and no metadata change, so
// this is a safe access check that also works on platforms without a cheap
// euid/uid query.
func writableByUser(path string) bool {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}
