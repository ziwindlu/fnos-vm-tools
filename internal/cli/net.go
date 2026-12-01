package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
)

func newNetCmd(opts *Options) *cobra.Command {
	netCmd := &cobra.Command{
		Use:   "net",
		Short: "libvirt 网络操作",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = cmd.Help()
			return usageErrorf("net 需要子命令 ensure")
		},
	}
	netCmd.AddCommand(newNetEnsureCmd(opts))
	return netCmd
}

func newNetEnsureCmd(opts *Options) *cobra.Command {
	var createNet bool
	cmd := &cobra.Command{
		Use:   "ensure",
		Short: "保障 default NAT 网络已定义、active 且开机自启",
		Long: `检查 libvirt 的 default 网络并把它带到可用状态：

  - 未定义：默认报错（退出码 3）；加 --create-default-network 则写入标准 NAT 定义
  - 存在但 inactive：virsh net-start default
  - Autostart=no：virsh net-autostart default
  - 已 active 且 autostart=yes：直接跳过`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			eng := newEngineFor(opts)
			result, ensureErr := eng.EnsureNetwork(engine.NetworkOptions{CreateDefaultNetwork: createNet})
			if opts.JSON {
				opts.jsonEmitted = true
				if ensureErr != nil {
					writeJSONFailure(cmd.OutOrStdout(), ExitCode(ensureErr), ensureErr, result)
				} else if err := encodeJSON(cmd, result); err != nil {
					return err
				}
			} else {
				printNetEnsure(cmd, opts, result, ensureErr)
			}
			return ensureErr
		},
	}
	cmd.Flags().BoolVar(&createNet, "create-default-network", false, "default 网络未定义时写入标准 NAT 定义并启用")
	return cmd
}

func printNetEnsure(cmd *cobra.Command, opts *Options, result engine.NetworkResult, ensureErr error) {
	out := cmd.OutOrStdout()
	if opts.Quiet {
		switch {
		case ensureErr != nil:
			fmt.Fprintln(out, "失败:", ensureErr)
		case result.Changed:
			fmt.Fprintln(out, result.Network.Name)
		default:
			fmt.Fprintln(out, "已就绪")
		}
		return
	}
	if result.Network.Path != "" {
		fmt.Fprintf(out, "网络: %s  定义文件: %s\n", result.Network.Name, result.Network.Path)
	}
	if result.Network.Defined {
		fmt.Fprintf(out, "当前: defined=%t active=%t autostart=%t\n",
			result.Network.Defined, result.Network.Active, result.Network.Autostart)
	}
	printSteps(cmd, result.Steps)
	if len(result.Actions) > 0 {
		fmt.Fprintln(out, "已执行:")
		for _, action := range result.Actions {
			fmt.Fprintf(out, "  - virsh %s\n", action)
		}
	}
	printWarningsList(cmd, result.Warnings)
	switch {
	case ensureErr != nil:
		fmt.Fprintln(out, "结果: 失败 -", ensureErr)
	case result.Changed:
		fmt.Fprintln(out, "结果: default 网络已启用")
	default:
		fmt.Fprintln(out, "结果: default 网络已就绪，无需操作")
	}
}
