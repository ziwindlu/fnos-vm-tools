// Package cli implements the fnvm command line interface.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// Options holds the global flags shared by every subcommand.
type Options struct {
	Root       string
	LibvirtDir string
	Virsh      string
	NoVirsh    bool
	JSON       bool
	NoColor    bool
	Quiet      bool
	Verbose    bool

	// jsonEmitted records that the command already wrote its own structured
	// payload, so the error path must not append a second JSON document.
	jsonEmitted bool
}

// Build information, injected by cmd/fnvm through SetBuildInfo (the linker
// sets main.version / main.commit).
var (
	buildVersion = "dev"
	buildCommit  = "unknown"
)

// SetBuildInfo records the version and commit the binary was built from.
func SetBuildInfo(version, commit string) {
	if strings.TrimSpace(version) != "" {
		buildVersion = version
	}
	if strings.TrimSpace(commit) != "" {
		buildCommit = commit
	}
}

// Execute runs fnvm with os.Args and returns the process exit code.
func Execute() int {
	return RunWithIO(&Options{}, os.Args[1:], os.Stdout, os.Stderr)
}

// RunWithIO runs fnvm against explicit arguments and streams. It is the test
// seam for the whole CLI.
func RunWithIO(opts *Options, args []string, stdout, stderr io.Writer) int {
	if opts == nil {
		opts = &Options{}
	}
	root := New(opts)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetIn(os.Stdin)

	if err := root.Execute(); err != nil {
		code := ExitCode(err)
		if opts.JSON {
			// Machine-readable failure: every error path (argument errors
			// included) still emits one JSON document on stdout (contract 4).
			if !opts.jsonEmitted {
				writeJSONError(stdout, code, err)
			}
			return code
		}
		fmt.Fprintf(stderr, "fnvm: %v\n", err)
		if code == ExitUsage {
			fmt.Fprintln(stderr, "运行 'fnvm --help' 查看用法。")
		}
		return code
	}
	return ExitOK
}

// New builds the cobra command tree.
func New(opts *Options) *cobra.Command {
	root := &cobra.Command{
		Use:   "fnvm",
		Short: "飞牛OS（fnOS）虚拟机 NAT 网络切换工具",
		Long: `fnvm 把 fnOS 虚拟机的网络从 bridge/OVS 切换到 libvirt 的 default NAT 网络。

  list            列出虚拟机与当前网卡
  plan <vm>       只读预览：原因、统一 diff 与动作清单
  apply <vm>      备份 → 原子写回 → virsh define → 保障 default 网络（失败自动回滚）
  rollback <vm>   从备份恢复 XML 并 virsh define
  net ensure      保障 default NAT 网络已定义、active 且开机自启
  tui             交互界面（无参数且 stdout 是 TTY 时自动进入）
  version         打印版本信息

退出码：0 成功/无需变更，1 运行期错误，2 用法错误，3 前置条件拒绝，4 状态冲突`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErrorf("未知子命令 %q", args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return tuiOrHelp(cmd, opts)
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageErrorf("%v", err)
	})

	flags := root.PersistentFlags()
	flags.StringVar(&opts.Root, "root", "", "假根前缀（用于演练与测试，默认空）")
	flags.StringVar(&opts.LibvirtDir, "libvirt-dir", "", "libvirt qemu XML 目录（默认 <root>/etc/libvirt/qemu）")
	flags.StringVar(&opts.Virsh, "virsh", "virsh", "virsh 可执行文件路径")
	flags.BoolVar(&opts.NoVirsh, "no-virsh", false, "纯文件模式：跳过所有 virsh 调用")
	flags.BoolVar(&opts.JSON, "json", false, "输出 JSON")
	flags.BoolVar(&opts.NoColor, "no-color", false, "禁用 ANSI 颜色")
	flags.BoolVar(&opts.Quiet, "quiet", false, "精简输出")
	flags.BoolVar(&opts.Verbose, "verbose", false, "输出诊断信息")

	root.AddCommand(newListCmd(opts), newPlanCmd(opts), newApplyCmd(opts), newRollbackCmd(opts),
		newNetCmd(opts), newTUICmd(opts), newVersionCmd(opts))
	return root
}

// jsonErrorPayload is the stable error shape printed by --json on failure.
type jsonErrorPayload struct {
	Code    int    `json:"code"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// jsonErrorEnvelope is the one failure shape for --json: every command emits
// the same {code,kind,message} object. Commands that already computed partial
// results (apply/rollback/net ensure) put them under "result" instead of
// inventing a second shape, while plain commands (list/plan) emit just "error".
type jsonErrorEnvelope struct {
	Error  jsonErrorPayload `json:"error"`
	Result any              `json:"result,omitempty"`
}

// writeJSONError emits a failure document without a partial result.
func writeJSONError(w io.Writer, code int, err error) {
	writeJSONFailure(w, code, err, nil)
}

// writeJSONFailure emits the uniform failure document. result may be nil.
func writeJSONFailure(w io.Writer, code int, err error, result any) {
	envelope := jsonErrorEnvelope{
		Error: jsonErrorPayload{
			Code:    code,
			Kind:    exitKind(code),
			Message: err.Error(),
		},
		Result: result,
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(envelope); err != nil {
		fmt.Fprintf(os.Stderr, "fnvm: 输出 JSON 错误失败: %v\n", err)
	}
}

// exitKind names the documented exit-code classes for machine consumers.
func exitKind(code int) string {
	switch code {
	case ExitUsage:
		return "usage"
	case ExitPrecondition:
		return "precondition"
	case ExitConflict:
		return "conflict"
	case ExitRuntime:
		return "runtime"
	default:
		return "ok"
	}
}

func newVersionCmd(opts *Options) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "打印版本信息",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.JSON {
				opts.jsonEmitted = true
				return encodeJSON(cmd, map[string]string{
					"version": buildVersion,
					"commit":  buildCommit,
					"go":      runtime.Version(),
				})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "fnvm %s\n", buildVersion)
			fmt.Fprintf(out, "commit: %s\n", buildCommit)
			fmt.Fprintf(out, "go: %s\n", runtime.Version())
			return nil
		},
	}
}

func libvirtDir(opts *Options) string {
	if strings.TrimSpace(opts.LibvirtDir) != "" {
		return opts.LibvirtDir
	}
	if strings.TrimSpace(opts.Root) != "" {
		return filepath.Join(opts.Root, "etc", "libvirt", "qemu")
	}
	return "/etc/libvirt/qemu"
}

func newScanner(opts *Options) *vm.Scanner {
	scanner := &vm.Scanner{LibvirtDir: libvirtDir(opts)}
	if !opts.NoVirsh {
		bin := opts.Virsh
		if strings.TrimSpace(bin) == "" {
			bin = "virsh"
		}
		scanner.Runner = virsh.ExecRunner{Bin: bin}
	}
	return scanner
}

func newListCmd(opts *Options) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出虚拟机与当前网卡状况",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, opts)
		},
	}
}

type listInterface struct {
	Type        string `json:"type"`
	MAC         string `json:"mac"`
	Source      string `json:"source"`
	SourceKind  string `json:"source_kind"`
	Model       string `json:"model"`
	VirtualPort string `json:"virtualport"`
}

type listVM struct {
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	UUID       string          `json:"uuid"`
	State      string          `json:"state"`
	File       string          `json:"file"`
	Interfaces []listInterface `json:"interfaces"`
}

func runList(cmd *cobra.Command, opts *Options) error {
	dir := libvirtDir(opts)
	result, err := newScanner(opts).Scan()
	if err != nil {
		return err
	}
	printWarnings(cmd, opts, result.Warnings)

	if opts.JSON {
		items := make([]listVM, 0, len(result.VMs))
		for _, v := range result.VMs {
			items = append(items, toListVM(v))
		}
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(items); err != nil {
			return err
		}
		opts.jsonEmitted = true
		return nil
	}

	out := cmd.OutOrStdout()
	if len(result.VMs) == 0 {
		fmt.Fprintf(out, "未发现任何虚拟机（目录: %s）\n", dir)
		return nil
	}
	if opts.Quiet {
		for _, v := range result.VMs {
			fmt.Fprintln(out, v.DomainName)
		}
		return nil
	}

	writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "标题\t域名称\t状态\t当前网卡类型\t来源")
	for _, v := range result.VMs {
		types, sources := interfaceColumns(v.Interfaces)
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", displayTitle(v), v.DomainName, v.State, types, sources)
	}
	return writer.Flush()
}

func toListVM(v vm.VM) listVM {
	item := listVM{
		Name:       v.DomainName,
		Title:      v.Title,
		UUID:       v.UUID,
		State:      v.State,
		File:       v.FilePath,
		Interfaces: make([]listInterface, 0, len(v.Interfaces)),
	}
	for _, iface := range v.Interfaces {
		item.Interfaces = append(item.Interfaces, listInterface{
			Type:        iface.Type,
			MAC:         iface.MAC,
			Source:      iface.Source,
			SourceKind:  iface.SourceKind,
			Model:       iface.Model,
			VirtualPort: iface.VirtualPort,
		})
	}
	return item
}

func interfaceColumns(interfaces []libvirtxml.Interface) (types, sources string) {
	if len(interfaces) == 0 {
		return "-", "-"
	}
	typesList := make([]string, 0, len(interfaces))
	sourcesList := make([]string, 0, len(interfaces))
	for _, iface := range interfaces {
		typesList = append(typesList, iface.Type)
		if iface.Source == "" {
			sourcesList = append(sourcesList, "-")
		} else {
			sourcesList = append(sourcesList, iface.Source)
		}
	}
	return strings.Join(typesList, ","), strings.Join(sourcesList, ",")
}

func displayTitle(v vm.VM) string {
	if strings.TrimSpace(v.Title) != "" {
		return v.Title
	}
	return v.DomainName
}

func printWarnings(cmd *cobra.Command, opts *Options, warnings []string) {
	if !opts.Verbose {
		return
	}
	for _, warning := range warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "警告: %s\n", warning)
	}
}
