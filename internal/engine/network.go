package engine

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// StandardNATNetworkXML is the standard libvirt default NAT network definition
// written by --create-default-network. It matches what
// /etc/libvirt/qemu/networks/default.xml ships with on a normal libvirt
// installation.
const StandardNATNetworkXML = `<network>
  <name>default</name>
  <forward mode='nat'/>
  <bridge name='virbr0' stp='on' delay='0'/>
  <ip address='192.168.122.1' netmask='255.255.255.0'>
    <dhcp>
      <range start='192.168.122.2' end='192.168.122.254'/>
    </dhcp>
  </ip>
</network>
`

// NetworkOptions controls Engine.EnsureNetwork.
type NetworkOptions struct {
	CreateDefaultNetwork bool
}

// EnsureNetwork makes sure the libvirt "default" NAT network is defined,
// active and set to autostart. It performs no XML rewrite of any domain.
func (e *Engine) EnsureNetwork(opts NetworkOptions) (NetworkResult, error) {
	result := NetworkResult{
		Network: NetworkStatus{Name: "default", Path: e.NetworkPath()},
		Actions: []string{},
		Steps:   []Step{{Name: StepNetEnsure, Status: StatusPending}},
	}
	if e.Runner == nil {
		result.Warnings = append(result.Warnings, "--no-virsh：跳过 libvirt 网络保障")
		result.Steps[0].Status = StatusSkipped
		result.Steps[0].Detail = "--no-virsh：跳过网络保障"
		return result, nil
	}

	status, err := e.inspectNetwork()
	if err != nil {
		return result, err
	}

	if !status.Defined {
		if !opts.CreateDefaultNetwork {
			return result, fmt.Errorf("%w: libvirt 网络 default 未定义（%s）。请执行:\n"+
				"  virsh net-define %s\n  virsh net-start default\n  virsh net-autostart default\n"+
				"或给 fnvm 加 --create-default-network 由工具写入标准 NAT 定义",
				ErrPrecondition, status.Path, status.Path)
		}
		if err := e.createDefaultNetwork(&result, &status); err != nil {
			result.Network = status
			result.Steps[0].Status = StatusFail
			result.Steps[0].Detail = err.Error()
			return result, err
		}
	}

	if !status.Active {
		if _, err := e.Runner.Run("net-start", "default"); err != nil {
			result.Network = status
			result.Steps[0].Status = StatusFail
			result.Steps[0].Detail = "virsh net-start default 失败: " + err.Error()
			return result, fmt.Errorf("启动 libvirt 网络 default: %w", err)
		}
		status.Active = true
		result.Actions = append(result.Actions, "net-start default")
	}

	if !status.Autostart {
		if _, err := e.Runner.Run("net-autostart", "default"); err != nil {
			result.Network = status
			result.Steps[0].Status = StatusFail
			result.Steps[0].Detail = "virsh net-autostart default 失败: " + err.Error()
			return result, fmt.Errorf("设置 libvirt 网络 default 开机自启: %w", err)
		}
		status.Autostart = true
		result.Actions = append(result.Actions, "net-autostart default")
	}

	result.Network = status
	result.Changed = len(result.Actions) > 0
	if result.Changed {
		result.Steps[0].Status = StatusOK
		result.Steps[0].Detail = strings.Join(result.Actions, " → ")
	} else {
		result.Steps[0].Status = StatusSkipped
		result.Steps[0].Detail = "default 网络已 active 且 autostart=yes"
	}
	return result, nil
}

func (e *Engine) createDefaultNetwork(result *NetworkResult, status *NetworkStatus) error {
	netPath := status.Path
	if err := e.fsys().MkdirAll(filepath.Dir(netPath), 0o755); err != nil {
		return fmt.Errorf("创建网络定义目录 %s: %w", filepath.Dir(netPath), err)
	}
	if err := writeAtomic(e.fsys(), netPath, []byte(StandardNATNetworkXML), 0o644); err != nil {
		return fmt.Errorf("写入标准 NAT 网络定义 %s: %w", netPath, err)
	}
	if _, err := e.Runner.Run("net-define", netPath); err != nil {
		return fmt.Errorf("virsh net-define %s: %w", netPath, err)
	}
	status.Defined = true
	status.Active = false
	result.Actions = append(result.Actions, "net-define "+netPath)
	return nil
}

// filePermOr returns perm, or fallback when perm has no owner-write bit.
func filePermOr(perm, fallback fs.FileMode) fs.FileMode {
	if perm == 0 {
		return fallback
	}
	return perm
}
