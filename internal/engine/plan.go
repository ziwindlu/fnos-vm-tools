package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// PlanOptions controls Engine.Plan.
type PlanOptions struct {
	Mac string
}

// Plan computes the write plan without touching the target file. It resolves
// the VM, selects the interface, renders the rewritten XML and the unified
// diff, and reports the libvirt default-network state. Nothing is written.
func (e *Engine) Plan(query string, opts PlanOptions) (Plan, error) {
	return e.buildPlan(query, opts.Mac, e.Runner != nil, "")
}

func (e *Engine) buildPlan(query, mac string, withVirsh bool, backupDir string) (Plan, error) {
	target, _, err := e.resolve(query, withVirsh)
	if err != nil {
		return Plan{}, err
	}

	iface, err := selectInterface(target, mac)
	if err != nil {
		return Plan{}, err
	}
	if err := checkInterface(iface); err != nil {
		return Plan{}, err
	}

	before := target.Domain.Render()
	result, err := libvirtxml.Rewrite(target.Domain, iface.Index)
	if err != nil {
		return Plan{}, err
	}

	info, err := e.fsys().Stat(target.FilePath)
	if err != nil {
		return Plan{}, fmt.Errorf("读取 %s 的元信息: %w", target.FilePath, err)
	}

	plan := Plan{
		VM: VMInfo{
			Name:  target.DomainName,
			Title: target.Title,
			State: target.State,
			File:  target.FilePath,
		},
		Interface: iface,
		Path:      target.FilePath,
		Changed:   result.Changed,
		Reason:    reasonFor(iface, result.Changed),
		SHA256:    sha256Hex(before),
		Warnings:  []string{},
		identity: FileIdentity{
			SHA256:  sha256Hex(before),
			Size:    int64(len(before)),
			ModTime: info.ModTime(),
			Mode:    info.Mode().Perm(),
		},
		before: before,
		after:  result.XML,
	}
	if result.Changed {
		plan.Diff = libvirtxml.Diff(before, result.XML, filepath.Base(target.FilePath))
		plan.Backup = e.backupPath(target.DomainName, plan.identity.Mode, backupDir)
	}
	plan.Steps = e.planSteps(plan, withVirsh)

	if withVirsh {
		net, err := e.inspectNetwork()
		if err != nil {
			return Plan{}, err
		}
		plan.Network = net
		if !net.Defined {
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("libvirt 网络 default 未定义（%s）", net.Path))
		} else if !net.Ready() {
			plan.Warnings = append(plan.Warnings, "libvirt 网络 default 尚未 active 或未设置开机自启")
		}
	}
	return plan, nil
}

func (e *Engine) planSteps(plan Plan, withVirsh bool) []Step {
	steps := newApplySteps()
	set := func(name string, status StepStatus, detail string) {
		for i := range steps {
			if steps[i].Name == name {
				steps[i].Status = status
				steps[i].Detail = detail
			}
		}
	}
	set(StepPrecheck, StatusOK, fmt.Sprintf("目标 %s（状态 %s），网卡 %s", plan.VM.File, plan.VM.State, describeInterface(plan.Interface)))
	switch {
	case !plan.Changed:
		set(StepBackup, StatusSkipped, "无需变更，不创建备份")
		set(StepRewrite, StatusSkipped, "无需变更，XML 保持不变")
		set(StepDefine, StatusSkipped, "无需变更，不调用 virsh")
	default:
		set(StepBackup, StatusPending, "备份到 "+plan.Backup)
		set(StepRewrite, StatusPending, "原子重写 "+plan.Path)
		if withVirsh {
			set(StepDefine, StatusPending, "virsh define "+plan.Path)
		} else {
			set(StepDefine, StatusSkipped, "--no-virsh：跳过 virsh define")
		}
	}
	if withVirsh {
		switch {
		case !plan.Network.Defined:
			set(StepNetEnsure, StatusPending, "default 未定义：需 --create-default-network 写入 "+plan.Network.Path)
		case !plan.Network.Ready():
			set(StepNetEnsure, StatusPending, "启动并设置 default 网络开机自启")
		default:
			set(StepNetEnsure, StatusSkipped, "default 网络已 active 且 autostart=yes")
		}
	} else {
		set(StepNetEnsure, StatusSkipped, "--no-virsh：跳过网络保障")
	}
	if plan.Changed {
		set(StepVerify, StatusPending, "校验写回后的 XML")
	} else {
		set(StepVerify, StatusSkipped, "无需变更，跳过校验")
	}
	return steps
}

// inspectNetwork queries virsh net-list --all and extracts the default network.
func (e *Engine) inspectNetwork() (NetworkStatus, error) {
	status := NetworkStatus{Name: "default", Path: e.NetworkPath()}
	if e.Runner == nil {
		return status, nil
	}
	out, err := e.Runner.Run("net-list", "--all")
	if err != nil {
		return status, fmt.Errorf("查询 libvirt 网络列表: %w", err)
	}
	for _, network := range virsh.ParseNetList(out) {
		if !strings.EqualFold(network.Name, "default") {
			continue
		}
		status.Defined = true
		status.Active = strings.EqualFold(network.State, "active")
		status.Autostart = strings.EqualFold(network.Autostart, "yes")
		return status, nil
	}
	return status, nil
}

func (e *Engine) backupPath(domainName string, perm fs.FileMode, dirOverride string) string {
	dir := strings.TrimSpace(dirOverride)
	if dir == "" {
		dir = e.BackupDirOrDefault()
	}
	name := fmt.Sprintf("%s.%s.xml", domainName, e.now().UTC().Format("20060102T150405Z"))
	return filepath.Join(dir, name)
}

func selectInterface(target vm.VM, mac string) (libvirtxml.Interface, error) {
	if strings.TrimSpace(mac) != "" {
		for _, iface := range target.Interfaces {
			if strings.EqualFold(iface.MAC, mac) {
				return iface, nil
			}
		}
		return libvirtxml.Interface{}, fmt.Errorf("%w: 虚拟机 %s 没有 MAC 为 %s 的网卡；可用网卡：%s",
			ErrPrecondition, target.DomainName, mac, formatInterfaces(target.Interfaces))
	}
	switch len(target.Interfaces) {
	case 0:
		return libvirtxml.Interface{}, fmt.Errorf("%w: 虚拟机 %s 没有 <interface> 网卡",
			ErrPrecondition, target.DomainName)
	case 1:
		return target.Interfaces[0], nil
	default:
		return libvirtxml.Interface{}, fmt.Errorf("%w: 虚拟机 %s 有多块网卡，请用 --mac 指定；可用网卡：%s",
			ErrPrecondition, target.DomainName, formatInterfaces(target.Interfaces))
	}
}

func checkInterface(iface libvirtxml.Interface) error {
	switch iface.Type {
	case "bridge":
		return nil
	case "network":
		if iface.SourceKind == "network" && iface.Source == "default" {
			return nil
		}
		return fmt.Errorf("%w: 网卡 %s 已是 network=%q，本工具只支持 bridge → network=default",
			ErrPrecondition, iface.MAC, iface.Source)
	default:
		return fmt.Errorf("%w: 不支持网卡类型 %q（%s）：本工具只处理 bridge → network=default",
			ErrPrecondition, iface.Type, describeInterface(iface))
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

func describeInterface(iface libvirtxml.Interface) string {
	source := iface.Source
	if source == "" {
		source = "-"
	}
	parts := []string{"type=" + iface.Type, "mac=" + iface.MAC, "source=" + source}
	if iface.Model != "" {
		parts = append(parts, "model="+iface.Model)
	}
	if iface.VirtualPort != "" {
		parts = append(parts, "virtualport="+iface.VirtualPort)
	}
	return strings.Join(parts, " ")
}

func formatInterfaces(interfaces []libvirtxml.Interface) string {
	var b strings.Builder
	for _, iface := range interfaces {
		source := iface.Source
		if source == "" {
			source = "-"
		}
		fmt.Fprintf(&b, "\n  - MAC=%s type=%s source=%s", iface.MAC, iface.Type, source)
	}
	return b.String()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
