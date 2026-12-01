package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

type planStep struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type planInterface struct {
	Type        string `json:"type"`
	MAC         string `json:"mac"`
	Source      string `json:"source"`
	SourceKind  string `json:"source_kind"`
	Model       string `json:"model"`
	VirtualPort string `json:"virtualport"`
}

type planVM struct {
	Name      string        `json:"name"`
	Title     string        `json:"title"`
	State     string        `json:"state"`
	File      string        `json:"file"`
	Interface planInterface `json:"interface"`
}

type planOutput struct {
	VM       planVM     `json:"vm"`
	Changed  bool       `json:"changed"`
	Reason   string     `json:"reason"`
	Diff     string     `json:"diff"`
	Backup   string     `json:"backup"`
	Steps    []planStep `json:"steps"`
	Warnings []string   `json:"warnings"`
}

func newPlanCmd(opts *Options) *cobra.Command {
	var mac string
	cmd := &cobra.Command{
		Use:   "plan <vm>",
		Short: "只读预览：输出原因、统一 diff 与动作清单",
		Long: `只读预览把指定虚拟机的网卡从 bridge/OVS 切换为 libvirt default NAT 网络。

<vm> 可以是 libvirt 域名称（XML 文件名）或虚拟机 <title> 显示名。
多网卡时用 --mac 指定要改写的那一块。
本命令不会写盘，也不会调用 virsh。`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErrorf("plan 需要且只需要一个 <vm> 参数（域名称或 <title>）")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPlan(cmd, opts, args[0], mac)
		},
	}
	cmd.Flags().StringVar(&mac, "mac", "", "多网卡时指定要改写的网卡 MAC")
	return cmd
}

func runPlan(cmd *cobra.Command, opts *Options, query, mac string) error {
	target, candidates, err := newScanner(opts).Resolve(query)
	if err != nil {
		switch {
		case errors.Is(err, vm.ErrAmbiguous):
			return usageErrorf("虚拟机 %q 命中多个候选，请改用域名称指定：\n%s", query, formatCandidates(candidates))
		case errors.Is(err, vm.ErrNotFound):
			message := fmt.Sprintf("未找到虚拟机 %q", query)
			if len(candidates) > 0 {
				message += "。可用虚拟机：\n" + formatCandidates(candidates)
			}
			return usageErrorf("%s", message)
		default:
			return err
		}
	}

	iface, err := selectInterface(target, mac)
	if err != nil {
		return err
	}
	if iface.Type != "bridge" && iface.Type != "network" {
		return preconditionErrorf("不支持网卡类型 %q（%s）：本工具只处理 bridge → network=default，%s网卡需要手动处理。",
			iface.Type, describeInterface(iface), unsupportedHint(iface.Type))
	}
	if iface.Type == "network" && (iface.SourceKind != "network" || iface.Source != "default") {
		return preconditionErrorf("网卡 %s 已是 network=%q（%s）：本工具只支持 bridge → network=default。",
			iface.MAC, iface.Source, describeInterface(iface))
	}

	before := target.Domain.Render()
	result, err := libvirtxml.Rewrite(target.Domain, iface.Index)
	if err != nil {
		return err
	}

	diff := ""
	if result.Changed {
		diff = libvirtxml.Diff(before, result.XML, filepath.Base(target.FilePath))
	}
	backupPath := filepath.Join(filepath.Dir(target.FilePath), "fnvm-backups",
		fmt.Sprintf("%s.%s.xml", target.DomainName, time.Now().UTC().Format("20060102T150405Z")))
	reason := reasonFor(iface, result.Changed)
	steps := buildPlanSteps(opts, backupPath, target.FilePath, result.Changed)
	warnings := []string{}

	output := planOutput{
		VM: planVM{
			Name:      target.DomainName,
			Title:     target.Title,
			State:     target.State,
			File:      target.FilePath,
			Interface: toPlanInterface(iface),
		},
		Changed:  result.Changed,
		Reason:   reason,
		Diff:     diff,
		Backup:   backupPath,
		Steps:    steps,
		Warnings: warnings,
	}

	if opts.JSON {
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(output); err != nil {
			return err
		}
		opts.jsonEmitted = true
		return nil
	}

	out := cmd.OutOrStdout()
	if opts.Quiet {
		if result.Changed {
			fmt.Fprint(out, diff)
		} else {
			fmt.Fprintln(out, "无需变更")
		}
		return nil
	}

	fmt.Fprintf(out, "VM: %s (%s)  状态: %s\n", displayTitle(target), target.DomainName, target.State)
	fmt.Fprintf(out, "文件: %s\n", target.FilePath)
	fmt.Fprintf(out, "网卡: %s\n", describeInterface(iface))

	if !result.Changed {
		fmt.Fprintln(out, "无需变更：网卡已是 network=default")
		fmt.Fprintln(out, "（未写盘，也未调用 virsh）")
		return nil
	}

	fmt.Fprintf(out, "原因: %s\n\n", reason)
	fmt.Fprint(out, diff)
	if !strings.HasSuffix(diff, "\n") {
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out, "计划动作（仅预览，不执行）:")
	for i, step := range steps {
		fmt.Fprintf(out, "  %d. %-14s %s\n", i+1, step.Name, step.Detail)
	}
	return nil
}

func toPlanInterface(iface libvirtxml.Interface) planInterface {
	return planInterface{
		Type:        iface.Type,
		MAC:         iface.MAC,
		Source:      iface.Source,
		SourceKind:  iface.SourceKind,
		Model:       iface.Model,
		VirtualPort: iface.VirtualPort,
	}
}

func reasonFor(iface libvirtxml.Interface, changed bool) string {
	if !changed {
		return "无需变更：网卡已是 network=default"
	}
	if iface.VirtualPort != "" {
		return "bridge → network=default，将移除 OVS virtualport 与 bridge source"
	}
	return "bridge → network=default，将移除 bridge source"
}

func buildPlanSteps(opts *Options, backupPath, xmlPath string, changed bool) []planStep {
	if !changed {
		return []planStep{
			{Name: "backup", Status: "skipped", Detail: "无需变更，不创建备份"},
			{Name: "rewrite", Status: "skipped", Detail: "无需变更，XML 保持不变"},
			{Name: "define", Status: "skipped", Detail: "无需变更，不调用 virsh"},
			{Name: "net-start", Status: "skipped", Detail: "无需变更，不调用 virsh"},
			{Name: "net-autostart", Status: "skipped", Detail: "无需变更，不调用 virsh"},
		}
	}
	virshStatus := "planned"
	skipNote := ""
	if opts.NoVirsh {
		virshStatus = "skipped"
		skipNote = "（--no-virsh：跳过）"
	}
	return []planStep{
		{Name: "backup", Status: "planned", Detail: "备份 XML 到 " + backupPath},
		{Name: "rewrite", Status: "planned", Detail: "原子重写 " + xmlPath},
		{Name: "define", Status: virshStatus, Detail: "virsh define " + xmlPath + skipNote},
		{Name: "net-start", Status: virshStatus, Detail: "virsh net-start default" + skipNote},
		{Name: "net-autostart", Status: virshStatus, Detail: "virsh net-autostart default" + skipNote},
	}
}

func selectInterface(v vm.VM, mac string) (libvirtxml.Interface, error) {
	if strings.TrimSpace(mac) != "" {
		for _, iface := range v.Interfaces {
			if strings.EqualFold(iface.MAC, mac) {
				return iface, nil
			}
		}
		return libvirtxml.Interface{}, usageErrorf("虚拟机 %s 没有 MAC 为 %s 的网卡。可用网卡：\n%s",
			v.DomainName, mac, formatInterfaces(v.Interfaces))
	}
	switch len(v.Interfaces) {
	case 0:
		return libvirtxml.Interface{}, preconditionErrorf("虚拟机 %s 没有 <interface> 网卡，无法切换网络", v.DomainName)
	case 1:
		return v.Interfaces[0], nil
	default:
		return libvirtxml.Interface{}, preconditionErrorf("虚拟机 %s 有多块网卡，请用 --mac 指定要改写的那一块：\n%s",
			v.DomainName, formatInterfaces(v.Interfaces))
	}
}

func formatInterfaces(interfaces []libvirtxml.Interface) string {
	var b strings.Builder
	if len(interfaces) == 0 {
		b.WriteString("  （无）\n")
		return b.String()
	}
	for _, iface := range interfaces {
		fmt.Fprintf(&b, "  - MAC=%s type=%s source=%s model=%s\n", iface.MAC, iface.Type, sourceLabel(iface), iface.Model)
	}
	return b.String()
}

func formatCandidates(vms []vm.VM) string {
	var b strings.Builder
	for _, v := range vms {
		fmt.Fprintf(&b, "  - %s  %s  状态=%s  网卡=%s\n", v.DomainName, displayTitle(v), v.State, interfaceSummary(v.Interfaces))
	}
	return b.String()
}

func interfaceSummary(interfaces []libvirtxml.Interface) string {
	if len(interfaces) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(interfaces))
	for _, iface := range interfaces {
		parts = append(parts, fmt.Sprintf("%s(mac=%s,source=%s)", iface.Type, iface.MAC, sourceLabel(iface)))
	}
	return strings.Join(parts, " ")
}

func sourceLabel(iface libvirtxml.Interface) string {
	if iface.Source == "" {
		return "-"
	}
	return iface.Source
}

func describeInterface(iface libvirtxml.Interface) string {
	parts := []string{
		"type=" + iface.Type,
		"mac=" + iface.MAC,
		"source=" + sourceLabel(iface),
		"model=" + iface.Model,
	}
	if iface.VirtualPort != "" {
		parts = append(parts, "virtualport="+iface.VirtualPort)
	}
	return strings.Join(parts, " ")
}

func unsupportedHint(kind string) string {
	switch kind {
	case "direct":
		return "直通（direct）"
	case "user":
		return "user 模式"
	case "ethernet":
		return "ethernet"
	case "hostdev":
		return "hostdev 直通"
	default:
		return "该类型"
	}
}
