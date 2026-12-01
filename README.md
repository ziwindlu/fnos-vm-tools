# fnvm · 飞牛OS（fnOS）虚拟机 NAT 网络一键切换工具

`fnvm` 是一个单二进制 Go 工具：把 fnOS 虚拟机的网卡从 **bridge / OVS 桥接** 切换为 libvirt 的
**`default` NAT 网络**，并提供预览、备份、原子写回、`virsh define`、网络保障与回滚。
CLI 提供原始能力，TUI（bubbletea）提供交互界面，两者共用同一个 `internal/engine`。

> 本仓库同时是 fnOS 虚拟机相关工具与文档的归属仓库（原「fnos-vm-tools」脚手架）。
> v1 只实现 `fnvm` 这一条主线：**bridge → network=default**。

仓库地址：<https://github.com/ziwindlu/fnos-vm-tools>

## 背景与原理

fnOS 的虚拟机管理页只提供 bridge（OVS 桥接）网络。当宿主机只有一个公网/内网 IP 时，虚拟机拿不到
可用的网络地址。官方排障路径要求人工 SSH 改 libvirt XML，步骤分散且容易出错：

1. `sudo chmod 777 /etc/libvirt/qemu/<vm>.xml`（文件默认 600）
2. `<interface type='bridge'>` 改为 `<interface type='network'>`
3. 删除 `<source bridge='...'/>`
4. 删除整块 `<virtualport type='openvswitch'>…</virtualport>`
5. 插入 `<source network='default'/>`
6. `virsh define /etc/libvirt/qemu/<vm>.xml`
7. `virsh net-start default` + `virsh net-autostart default`（fnOS 默认不启用 default NAT 网络）

`fnvm` 把 1–7 封装成一条**可预览、可回滚、幂等**的链路，实际改动只有网卡这一小块：

| 字段 | 改前（bridge） | 改后（network=default） |
| --- | --- | --- |
| `interface/@type` | `bridge` | `network` |
| `<source bridge='…'/>` | 存在 | **删除** |
| `<virtualport type='openvswitch'>` | 存在（OVS 时） | **整块删除** |
| `<source network='default'/>` | — | **插入（在 `<mac>` 之后）** |
| `<mac>`、`<model>`、`<address type='pci'>`、`<alias>`、`<filterref>`、`<boot>` | 保留 | 保留 |
| 其余未知节点/属性、缩进风格、行尾（含 CRLF）、文件末尾换行 | 保留 | 保留 |

`apply` 的固定步骤顺序：`precheck → backup → rewrite → define → net-ensure → verify`。
备份默认写到 `<libvirt 目录>/fnvm-backups/<domain>.<UTC 时间戳>.xml`（权限继承原文件，通常 600）；
写回走「同目录临时文件 + chmod + Rename」的原子替换；`define` 或网络保障失败会自动用本次备份回滚。

## 环境要求

- 运行：Linux（fnOS/Debian 等）+ libvirt；改 `/etc/libvirt/qemu/*.xml` 需要 **root**。
- 工具**不会自动提权**（不调用 `sudo`）：无权限时返回退出码 3，并打印需要执行的 `sudo` 命令。
- 构建：Go **1.24+**（`go.mod` 声明 `go 1.24.2`）。构建与测试不需要 root、不需要真实 libvirt。

## 安装

```bash
git clone https://github.com/ziwindlu/fnos-vm-tools.git
cd fnos-vm-tools

# 构建到当前目录
go build -o fnvm ./cmd/fnvm

# 或安装到 $GOBIN / $GOPATH/bin
go install ./cmd/fnvm

# 可选：装到系统 PATH（需要写 /usr/local/bin）
sudo install -m 0755 fnvm /usr/local/bin/fnvm

fnvm version        # 版本 / commit / 构建用 Go 版本
```

单二进制、无运行时依赖；`CGO_ENABLED=0` 交叉编译出的产物可直接在 fnOS 上运行（见「发布」）。

## CLI 用法

命令与 `fnvm --help` 完全一致：

```text
fnvm list      [--json] [--quiet] [--verbose]
fnvm plan      <vm> [--mac <mac>] [--json]
fnvm apply     <vm> [--dry-run] [--yes] [--force] [--mac <mac>] [--backup-dir <dir>]
               [--create-default-network] [--expect-sha256 <sha>]
fnvm rollback  <vm> [--backup <file>] [--dry-run]
fnvm net ensure [--create-default-network] [--json]
fnvm tui
fnvm version   [--json]
```

`<vm>` 同时接受 libvirt 域名称（XML 文件名去掉 `.xml`）和虚拟机 `<title>` 显示名；命中多个时退出码 2
并列出候选。无参数且 stdout 是 TTY 时自动进入 TUI；非 TTY 时打印帮助并退出 2。

### 全局 flag（所有子命令）

| flag | 默认 | 说明 |
| --- | --- | --- |
| `--root <dir>` | 空 | 假根前缀，用于演练/测试（真实路径为 `<root>/etc/libvirt/qemu`） |
| `--libvirt-dir <dir>` | `<root>/etc/libvirt/qemu` | libvirt qemu XML 目录 |
| `--virsh <path>` | `virsh` | virsh 可执行文件路径 |
| `--no-virsh` | false | 纯文件模式：跳过所有 virsh 调用（不 define、不保障网络） |
| `--json` | false | 输出 JSON；**失败时也输出结构化错误** |
| `--no-color` | false | 禁用 ANSI 颜色（TUI；同时支持 `NO_COLOR` 环境变量） |
| `--quiet` | false | 精简输出（list 只打印域名称等） |
| `--verbose` | false | 输出扫描诊断信息 |

### 子命令 flag

| 子命令 | flag | 说明 |
| --- | --- | --- |
| `plan` / `apply` | `--mac <mac>` | 多网卡时指定要改写的那一块 |
| `apply` | `--dry-run` | 只预览：输出 diff 与动作，不写盘、不调用 virsh |
| `apply` | `--yes` | 非交互确认（stdin 不是 TTY 时必须显式给出，否则退出码 3） |
| `apply` | `--force` | 虚拟机运行中时仍执行（改动下次启动生效） |
| `apply` | `--backup-dir <dir>` | 覆盖默认备份目录 |
| `apply` / `net ensure` | `--create-default-network` | default 网络未定义时写入标准 NAT 定义并启用 |
| `apply` | `--expect-sha256 <sha>` | plan 时看到的文件 sha256；文件已变化则拒绝覆盖（退出码 4） |
| `rollback` | `--backup <file>` | 指定备份文件（默认取该域最新备份） |
| `rollback` | `--dry-run` | 只预览，不写盘 |

### 示例

`fnvm list --root ./testdata/fakeroot --no-virsh`（示例数据，路径已省略）：

```text
标题               域名称           状态       当前网卡类型         来源
Debian NAT       vm-default    unknown  network        default
OpenWrt Direct   vm-direct     unknown  direct         enp1s0
Windows 11 LTSC  vm-dup-title  unknown  bridge         br0
Multi NIC        vm-multi      unknown  bridge,bridge  br0,br1
Windows 11 LTSC  vm-ovs        unknown  bridge         enp9s0-ovs
Unknown Nodes    vm-unknown    unknown  bridge         br0
```

`fnvm plan vm-ovs --root ./testdata/fakeroot --no-virsh`（节选）：

```text
VM: Windows 11 LTSC (vm-ovs)  状态: unknown
文件: …/testdata/fakeroot/etc/libvirt/qemu/vm-ovs.xml
网卡: type=bridge mac=ba:c6:8a:28:bb:f4 source=enp9s0-ovs model=virtio virtualport=openvswitch
原因: bridge → network=default，将移除 OVS virtualport 与 bridge source

--- a/vm-ovs.xml
+++ b/vm-ovs.xml
@@ -11,12 +11,9 @@
-    <interface type='bridge'>
+    <interface type='network'>
       <mac address='ba:c6:8a:28:bb:f4'/>
-      <source bridge='enp9s0-ovs'/>
-      <virtualport type='openvswitch'>
-        <parameters interfaceid='5f7d0f7c-0000-4000-8000-000000000001'/>
-      </virtualport>
+      <source network='default'/>
       <model type='virtio'/>
计划动作（仅预览，不执行）:
  1. backup         备份 XML 到 …/fnvm-backups/vm-ovs.20261201T100551Z.xml
  2. rewrite        原子重写 …/etc/libvirt/qemu/vm-ovs.xml
  3. define         virsh define …/etc/libvirt/qemu/vm-ovs.xml
  4. net-start      virsh net-start default
  5. net-autostart  virsh net-autostart default
```

`fnvm apply vm-ovs --root ./testdata/fakeroot --no-virsh --yes --dry-run`（节选末尾）：

```text
步骤:
  1. precheck     ok       前置条件通过
  2. backup       pending  备份到 …/fnvm-backups/vm-ovs.20261201T100551Z.xml
  3. rewrite      pending  原子重写 …/etc/libvirt/qemu/vm-ovs.xml
  4. define       skipped  --no-virsh：跳过 virsh define
  5. net-ensure   skipped  --no-virsh：跳过网络保障
  6. verify       pending  校验写回后的 XML
警告: --no-virsh：跳过 virsh define 与网络保障
警告: dry-run：未写盘、未调用 virsh
结果: dry-run，未写盘
```

真机执行（会写盘并调用 virsh）：

```bash
# 1) 先看计划
sudo fnvm plan vm-ovs
# 2) 真正执行（非交互终端必须 --yes；运行中的 VM 需 --force）
sudo fnvm apply vm-ovs --yes
# 3) 只想保障 NAT 网络（不换网卡）
sudo fnvm net ensure
# 4) 从备份恢复
sudo fnvm rollback vm-ovs
```

### JSON 输出

所有命令支持 `--json`；失败时 stdout 仍是**一条合法 JSON**，且所有命令使用**同一个失败信封**：
`error` 对象 + （若有）`result` 部分结果（退出码同时反映错误类别）：

```json
{
  "error": {
    "code": 2,
    "kind": "usage",
    "message": "未找到虚拟机 \"nope\"。可用虚拟机：…"
  }
}
```

`kind` 取值：`usage`（2）、`precondition`（3）、`conflict`（4）、`runtime`（1）。
`apply` / `rollback` / `net ensure` 失败时把已产生的步骤等部分结果放在 `result` 下
（例如 `result.steps`、`result.rolled_back`），不会再有「结果对象 + error 字符串」的
第二套形状；成功输出保持不变（没有 `error` 字段）。

### 退出码

| 码 | 含义 | 典型场景 |
| --- | --- | --- |
| 0 | 成功，或已经是目标状态（no-op） | `list` / `plan` / 幂等的第二次 `apply` |
| 1 | 运行期错误 | IO 失败、`virsh` 非零返回、写回后校验失败 |
| 2 | 用法错误 | 参数缺失、VM 不存在、`<title>` 歧义、TUI 非 TTY、无备份可回滚 |
| 3 | 前置条件拒绝 | 无权限写入、VM 运行中未 `--force`、网卡类型不支持、多网卡未 `--mac`、`default` 未定义且未 `--create-default-network` |
| 4 | 状态冲突 | plan 之后文件已被改动（写前复读 sha256 不一致），拒绝覆盖 |

代码常量见 `internal/cli/exit.go`（`ExitOK`…`ExitConflict`），与上表一一对应。

## TUI

启动：直接运行 `fnvm`（stdout 是 TTY 时自动进入）或 `fnvm tui`。
屏幕流转：`扫描中 → VM 列表 → 计划/差异 → 确认 → 执行进度 → 结果`。
`--json` / `--quiet` 与 TUI 互斥（会退出码 2）；非 TTY 调用 `fnvm tui` 也是退出码 2。

列表页列名与规格一致：`标题 / 域名称 / 状态 / 当前网卡类型`；窗口小于 80x24 时折叠「域名称」列，
不崩溃。计划页展示原因摘要、可滚动统一 diff 与动作清单；非 root 或目标文件不可写时显示
「需要 sudo」并打印 `sudo fnvm apply <vm>`，**禁止进入确认页、不发起写操作**。

### 键位

| 键 | 页面 | 作用 |
| --- | --- | --- |
| `↑`/`↓`、`j`/`k` | 列表 / 计划 | 移动选择 / 滚动差异 |
| `g` / `G`（`Home`/`End`） | 列表 / 计划 | 跳到开头 / 末尾（**g 开头、G 末尾**） |
| `PgUp` / `PgDn` | 计划 | 整页滚动差异 |
| `enter` | 列表 / 计划 / 确认 | 查看计划 / 进入确认 / 执行 |
| `/` | 列表 | 实时过滤（`enter` 应用、`esc` 清除、`backspace` 删除） |
| `y` / `n` | 确认 | 执行 / 取消并回到计划页 |
| `r` | 列表 / 结果 / 扫描失败 | 重扫 |
| `?` | 列表 | 打开/关闭帮助（任意页面按任意键关闭） |
| `esc` | 计划 / 确认 | 返回上一步 |
| `q`、`ctrl+c` | 除执行页外 | 退出（执行中按键被忽略，不中断写操作） |

界面文案、帮助与键位由 `internal/tui/view.go` 维护；`--no-color` 或环境变量 `NO_COLOR` 下不输出任何
ANSI 颜色。

## 回滚

`apply` 每次成功写回前都会在备份目录落一份与源文件逐字节一致的备份：

```bash
sudo fnvm rollback vm-ovs                          # 恢复该域最新备份
sudo fnvm rollback vm-ovs --backup /path/to.xml    # 指定备份
sudo fnvm rollback vm-ovs --dry-run                # 只预览
```

恢复同样走原子写，并对恢复后的文件做 sha256 校验（校验失败退出码 1），随后 `virsh define`。
`apply` 本身在 `define` / 网络保障失败时会自动回滚，并在输出与 TUI 结果页给出「已自动回滚」与备份路径。
状态冲突（退出码 4）时本次新写的备份会被删除，避免它成为「最新备份」被后续 `rollback` 误用。

## 故障排查

**`default` 网络未定义（退出码 3）**
fnOS 默认不启用 default NAT 网络。先看：

```bash
sudo virsh net-list --all
sudo ls -l /etc/libvirt/qemu/networks/default.xml
```

要自动补写标准 NAT 定义（`virsh net-define` + `net-start` + `net-autostart`）：

```bash
sudo fnvm net ensure --create-default-network
sudo fnvm apply vm-ovs --yes --create-default-network
```

**`virsh net-list` 列名/语言差异**
解析器对列名大小写、空白与分隔线是宽容的（跳过表头与 `----`）。如果仍解析失败，用
`fnvm --verbose ...` 看诊断信息，并贴出 `LANG=C sudo virsh net-list --all` 的原始输出。

**虚拟机正在运行**
未加 `--force` 时 `apply` 拒绝执行（退出码 3）。`virsh define` 对运行中的域合法，但网络改动
**下次启动才生效**：`sudo fnvm apply vm-ovs --yes --force`。TUI 在确认页会显示运行中警告并二次确认。

**权限不足 / 需要 sudo（退出码 3）**
工具不自动提权。按提示执行 `sudo fnvm apply <vm>`；或 `sudo chown` 调整 XML/备份目录的属主。
注意备份目录默认为 `<libvirt 目录>/fnvm-backups/`，也需要可写。

**虚拟机能拿到 192.168.122.x 但上不了外网**
检查宿主机 IPv4 转发与 NAT：

```bash
sysctl net.ipv4.ip_forward              # 期望 = 1；否则 sudo sysctl -w net.ipv4.ip_forward=1 并写入 /etc/sysctl.d/
ip addr show virbr0                     # 期望 192.168.122.1/24
sudo iptables -t nat -L POSTROUTING -n  # 期望有 192.168.122.0/24 MASQUERADE（nftables 同理）
```

**演练/无 virsh 环境**
`--no-virsh` 只改文件、不调用 virsh，配合 `--root <假根>` 可在任意目录完整演练：

```bash
fnvm list --root ./testdata/fakeroot --no-virsh
fnvm apply vm-ovs --root ./testdata/fakeroot --no-virsh --yes
fnvm rollback vm-ovs --root ./testdata/fakeroot --no-virsh
```

**想确认实际会执行什么**
`fnvm plan <vm>` / `fnvm apply <vm> --dry-run` 都只读；`--json` 便于脚本消费。

## 开发与测试

目录结构：

```text
cmd/fnvm/                入口（main.version / main.commit 由 ldflags 注入）
internal/libvirtxml/     纯函数：解析域 XML、重写网卡、统一 diff（零 IO）
internal/virsh/          virsh Runner 接口 + exec 实现 + 输出解析
internal/vm/             VM 发现、名称/title 解析、状态合并
internal/engine/         Plan/Apply/Rollback/EnsureNetwork（FS + Runner 抽象，可假根）
internal/cli/            cobra 命令、输出与退出码映射
internal/tui/            bubbletea Model/Update/View（纯 Elm 结构，可单测）
internal/testenv/        假根、内存 FS、假 virsh（测试专用）
scripts/verify.sh        一键验收（gofmt/vet/build/test/跨平台/seam/SKIP 语义/e2e/发布自检）
scripts/lib/summary.sh   verify.sh 的汇总与 SKIP 退出码逻辑（被 test-verify-skip.sh 单测）
scripts/test-verify-skip.sh  SKIP 语义脚本级测试（有 SKIP 必须 exit 3 且不打印 ALL PASS）
scripts/seamcheck/       engine 无 os/exec 直接依赖的 AST/import 门禁（被 verify.sh 调用）
scripts/build.sh         交叉编译到 out/（linux/amd64、linux/arm64，--all 加 darwin/arm64）
scripts/e2e-cli.sh       假根 + 假 virsh 的 CLI 全链路 E2E
scripts/e2e-tui.sh       tmux 真终端 TUI E2E（缺 tmux 时 SKIP 并退出 0）
scripts/release.sh       发布打包：build.sh + tar.gz + checksums.txt（本地与 CI 共用）
scripts/check-release-tag.sh  发布前校验版本号已有 tag（禁止 dispatch 凭空造 tag）
scripts/release-selftest.sh     发布自检：产物内容/权限/静态链接/版本注入/幂等/tag 防护 + workflow 校验
scripts/check-release-workflow.sh  workflow 静态校验（actionlint + YAML 契约断言）
testdata/fakeroot/       fixture：OVS/普通 bridge、已是 default、多网卡、title 歧义等
internal/*/testdata/     XML 黄金文件、teatest 黄金输出
docs/release.md          发布说明（打 tag、产物命名、校验、重跑与撤回）
```

常用命令（本机沙箱不允许写 `~/go`，脚本会自动把缓存指到工作区 `../.gopath`）：

```bash
export GOPATH="$PWD/../.gopath" GOMODCACHE="$PWD/../.gopath/pkg/mod" GOCACHE="$PWD/../.gopath/build" GOFLAGS=-mod=mod

gofmt -l .                 # 必须为空
go vet ./...
go build ./...
go test ./... -count=1

bash scripts/verify.sh     # 一键验收：gofmt/vet/build/跨平台/test/engine seam/SKIP 语义/e2e-cli/e2e-tui/发布自检
bash scripts/build.sh --all
```

`scripts/verify.sh` 的 SKIP 语义：出现 SKIP（例如环境缺 `tmux`）时汇总尾行会带 SKIP 计数、
退出码为 **3（INCOMPLETE）**，不会打印 `ALL PASS`；显式接受跳过项才用
`bash scripts/verify.sh --allow-skip`（发布链路不使用该开关）。

测试分层：

- 单元/黄金：`internal/libvirtxml` 的表驱动 + before/after XML 黄金文件（缩进、CRLF、未知节点保持）
- engine：假根 `internal/testenv` 覆盖备份、原子写、失败自动回滚、幂等、冲突（含备份写盘窗口）
- CLI：真实 cobra 解析 + 假根 + 假 virsh 脚本，断言退出码与输出
- TUI：`Model/Update` 纯函数单测 + `teatest` 驱动完整 Program + 黄金输出
  （`UPDATE_GOLDEN=1 go test ./internal/tui/...` 更新）
- 真终端：`scripts/e2e-tui.sh` 用 tmux `send-keys`/`capture-pane` 走完列表→计划→确认→执行→结果、
  取消路径与不可写降级

## 发布

linux/amd64 与 linux/arm64 的发布包由 `scripts/release.sh` 一次产出，打 tag 后由
`.github/workflows/release.yml` 自动创建 GitHub Release。细节（tag 命令、撤回、手动重跑、
`GITHUB_TOKEN` 权限）见 **`docs/release.md`**。

```bash
bash scripts/build.sh --all      # 只编译：out/fnvm-linux-amd64、out/fnvm-linux-arm64（+ darwin）
bash scripts/release.sh v0.1.0   # 打包：dist/fnvm_v0.1.0_linux_{amd64,arm64}.tar.gz + checksums.txt
(cd dist && sha256sum -c checksums.txt)          # macOS: (cd dist && shasum -a 256 -c checksums.txt)
bash scripts/release-selftest.sh # 发布自检（也包含在 scripts/verify.sh 里）
```

真实发布只需要维护者打一个 tag（CI 自动完成打包 + 上传 Release）：

```bash
git tag v0.1.0 && git push origin v0.1.0
```

手动 `workflow_dispatch` 重跑时必须填写**已存在**的 tag：publish 会先跑
`scripts/check-release-tag.sh`（并给 `gh release create` 加 `--verify-tag`），
版本号没有对应 tag 就失败退出，不会替你创建指向默认分支 HEAD 的 tag。

下载位置：`https://github.com/ziwindlu/fnos-vm-tools/releases`（tag 存在后即可下载；
本仓库不提交 `out/`、`dist/` 等构建产物）。

`scripts/build.sh` 只负责编译（`CGO_ENABLED=0`、`-trimpath`、注入 `main.version`/`main.commit`），
`scripts/release.sh` 只做「调用 build.sh + tar + checksums」，二者共同构成唯一一套发布实现。

## 本地化说明

- 面向中文 fnOS 用户：CLI 输出、TUI 文案、错误提示与本文档均为中文。
- 代码、包名、flag 名、JSON 字段名与退出码保持英文，便于脚本消费与后续国际化。
- v1 不引入 i18n 框架；需要英文界面时在 `internal/cli` 与 `internal/tui` 的文案处集中替换即可。

## License

[MIT](LICENSE)
