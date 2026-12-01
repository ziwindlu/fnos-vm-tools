package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
)

func newApplyCmd(opts *Options) *cobra.Command {
	var (
		dryRun       bool
		yes          bool
		force        bool
		createNet    bool
		mac          string
		backupDir    string
		expectSHA256 string
	)
	cmd := &cobra.Command{
		Use:   "apply <vm>",
		Short: "把虚拟机网卡切换为 default NAT（备份 → 原子写回 → virsh define → 保障网络）",
		Long: `把指定虚拟机的网卡从 bridge/OVS 切换为 libvirt 的 default NAT 网络。

执行顺序固定：precheck → backup → rewrite → define → net-ensure → verify。
define 或 net-ensure 失败时会用本次备份自动回滚文件并重新 virsh define。

--dry-run 只输出将执行的动作与 diff，不写盘、不调用 virsh。
非交互终端（stdin 不是 TTY）必须显式加 --yes。`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErrorf("apply 需要且只需要一个 <vm> 参数（域名称或 <title>）")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if !dryRun && !yes {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return preconditionErrorf("当前 stdin 不是交互终端，拒绝执行；请加 --yes 以非交互方式确认")
				}
				fmt.Fprintf(cmd.OutOrStdout(), "确认把虚拟机 %q 切换为 default NAT 网络？[y/N] ", args[0])
				line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				answer := strings.ToLower(strings.TrimSpace(line))
				if answer != "y" && answer != "yes" {
					return preconditionErrorf("已取消：未确认执行")
				}
			}

			eng := newEngineFor(opts)
			result, applyErr := eng.Apply(args[0], engine.ApplyOptions{
				Mac:                  mac,
				BackupDir:            backupDir,
				Force:                force,
				DryRun:               dryRun,
				CreateDefaultNetwork: createNet,
				ExpectSHA256:         expectSHA256,
			})
			if opts.JSON {
				opts.jsonEmitted = true
				if applyErr != nil {
					writeJSONFailure(cmd.OutOrStdout(), ExitCode(applyErr), applyErr, result)
				} else if err := encodeJSON(cmd, result); err != nil {
					return err
				}
			} else {
				printApply(cmd, opts, result, applyErr)
			}
			return applyErr
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "只预览：不写盘、不调用 virsh")
	cmd.Flags().BoolVar(&yes, "yes", false, "非交互确认，跳过确认提示")
	cmd.Flags().BoolVar(&force, "force", false, "虚拟机运行中时仍执行（改动下次启动生效）")
	cmd.Flags().BoolVar(&createNet, "create-default-network", false, "default 网络未定义时写入标准 NAT 定义并启用")
	cmd.Flags().StringVar(&mac, "mac", "", "多网卡时指定要改写的网卡 MAC")
	cmd.Flags().StringVar(&backupDir, "backup-dir", "", "备份目录（默认 <libvirt 目录>/fnvm-backups）")
	cmd.Flags().StringVar(&expectSHA256, "expect-sha256", "", "plan 时看到的文件 sha256；文件已变化则拒绝覆盖（退出码 4）")
	return cmd
}

func printApply(cmd *cobra.Command, opts *Options, result engine.ApplyResult, applyErr error) {
	out := cmd.OutOrStdout()
	if opts.Quiet {
		switch {
		case applyErr != nil:
			fmt.Fprintln(out, "失败:", applyErr)
		case result.Backup != "":
			fmt.Fprintln(out, result.Backup)
		default:
			fmt.Fprintln(out, "无需变更")
		}
		return
	}

	fmt.Fprintf(out, "VM: %s (%s)  状态: %s\n", displayName(result.VM.Title, result.VM.Name), result.VM.Name, result.VM.State)
	if result.Path != "" {
		fmt.Fprintf(out, "文件: %s\n", result.Path)
	}
	if result.Interface.Type != "" {
		fmt.Fprintf(out, "网卡: %s\n", describeInterface(result.Interface))
	}
	if result.Backup != "" {
		fmt.Fprintf(out, "备份: %s\n", result.Backup)
	}
	if result.DryRun {
		printDiff(cmd, result.Diff)
	}
	printSteps(cmd, result.Steps)
	printWarningsList(cmd, result.Warnings)

	switch {
	case applyErr != nil:
		fmt.Fprintln(out, "结果: 失败 -", applyErr)
		if result.RolledBack {
			fmt.Fprintln(out, "结果: 已自动回滚到本次备份，原文件内容未改变")
		}
	case result.DryRun:
		fmt.Fprintln(out, "结果: dry-run，未写盘")
	case result.Changed:
		fmt.Fprintln(out, "结果: 已切换为 network=default")
	default:
		fmt.Fprintln(out, "结果: 无需变更")
	}
}
