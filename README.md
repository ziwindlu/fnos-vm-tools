# fnos-vm-tools

Helper scripts, notes and templates for running **fnOS** (飞牛OS / Feiniu OS) as a
virtual machine guest instead of on bare metal.

fnOS is a Debian-based NAS operating system. Running it in a VM is convenient for
evaluation, migration and homelab consolidation, but a few things need extra care:
guest agents, disk and USB passthrough, GPU/iGPU forwarding, network setup under
bridged adapters, and clean shutdown integration with the hypervisor.

## Supported hypervisors (planned)

| Hypervisor            | Status | Notes                                                  |
| --------------------- | ------ | ------------------------------------------------------ |
| Proxmox VE (KVM/QEMU) | planned | virtio drivers, qemu-guest-agent, iGPU passthrough     |
| KVM / libvirt         | planned | CLI and XML domain templates                           |
| VMware ESXi / Workstation | planned | open-vm-tools, VMX notes                            |
| Hyper-V               | planned | Generation 2 VM, integration services                  |

## Planned layout

```text
scripts/      install / check scripts per hypervisor
templates/    VM definition templates (VMX, libvirt XML, qm create args)
docs/         step-by-step guides, troubleshooting, known issues
```

## Quick start

Nothing is installable yet — the repository is at the scaffolding stage. Watch
this space, or open an issue describing the hypervisor you want supported first.

## Contributing

Issues and pull requests are welcome. Please describe your fnOS version and
hypervisor version when reporting a problem.

## License

[MIT](LICENSE)

---

## 中文说明

本仓库用于收集**飞牛OS（fnOS）作为虚拟机运行**时的工具脚本、配置模板与踩坑记录，
覆盖 Proxmox VE、KVM/libvirt、VMware、Hyper-V 等平台，包括：

- 客户机工具（qemu-guest-agent / open-vm-tools）安装与开机自启
- 虚拟磁盘、USB 设备、核显（iGPU）直通
- 桥接网络与 MAC 地址配置
- 宿主机联动关机、快照与备份注意事项

当前为脚手架阶段，尚未提供可安装的脚本。如需要优先支持某个平台，欢迎提 issue。
