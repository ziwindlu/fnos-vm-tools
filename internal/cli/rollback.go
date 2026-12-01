package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
)

func newRollbackCmd(opts *Options) *cobra.Command {
	var (
		backup string
		dryRun bool
	)
	cmd := &cobra.Command{
		Use:   "rollback <vm>",
		Short: "从备份恢复虚拟机 XML 并 virsh define",
		Long: `从备份恢复指定虚拟机最近的（或 --backup 指定的）XML 文件。

恢复走原子写，并在写回后校验 sha256 与备份一致，然后 virsh define。
没有可用备份时退出码为 2。`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErrorf("rollback 需要且只需要一个 <vm> 参数（域名称或 <title>）")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			eng := newEngineFor(opts)
			result, rollbackErr := eng.Rollback(args[0], engine.RollbackOptions{
				Backup: backup,
				DryRun: dryRun,
			})
			if opts.JSON {
				opts.jsonEmitted = true
				if rollbackErr != nil {
					writeJSONFailure(cmd.OutOrStdout(), ExitCode(rollbackErr), rollbackErr, result)
				} else if err := encodeJSON(cmd, result); err != nil {
					return err
				}
			} else {
				printRollback(cmd, opts, result, rollbackErr)
			}
			return rollbackErr
		},
	}
	cmd.Flags().StringVar(&backup, "backup", "", "指定备份文件（默认取该域最新备份）")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "只预览：不写盘、不调用 virsh")
	return cmd
}

func printRollback(cmd *cobra.Command, opts *Options, result engine.RollbackResult, rollbackErr error) {
	out := cmd.OutOrStdout()
	if opts.Quiet {
		switch {
		case rollbackErr != nil:
			fmt.Fprintln(out, "失败:", rollbackErr)
		case result.Backup != "":
			fmt.Fprintln(out, result.Backup)
		default:
			fmt.Fprintln(out, "无需变更")
		}
		return
	}
	fmt.Fprintf(out, "VM: %s (%s)\n", displayName(result.VM.Title, result.VM.Name), result.VM.Name)
	if result.Path != "" {
		fmt.Fprintf(out, "文件: %s\n", result.Path)
	}
	if result.Backup != "" {
		fmt.Fprintf(out, "备份: %s\n", result.Backup)
	}
	printSteps(cmd, result.Steps)
	printWarningsList(cmd, result.Warnings)
	switch {
	case rollbackErr != nil:
		fmt.Fprintln(out, "结果: 失败 -", rollbackErr)
	case result.DryRun:
		fmt.Fprintln(out, "结果: dry-run，未写盘")
	default:
		fmt.Fprintln(out, "结果: 已从备份恢复")
	}
}
