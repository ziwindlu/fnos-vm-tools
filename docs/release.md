# 发布说明（fnvm）

面向维护者：如何把 fnvm 打成 linux/amd64 与 linux/arm64 的单二进制压缩包，并把它们
自动发布到 GitHub Release。实现只有一处——`scripts/release.sh`，本地与 CI 共用。

## 产物

| 文件 | 内容 |
| --- | --- |
| `dist/fnvm_<ver>_linux_amd64.tar.gz` | `fnvm`（x86_64）、`README.md`、`LICENSE` |
| `dist/fnvm_<ver>_linux_arm64.tar.gz` | `fnvm`（arm64）、`README.md`、`LICENSE` |
| `dist/checksums.txt` | 两个 tar.gz 的 sha256，`sha256sum -c` / `shasum -a 256 -c` 兼容 |

- `<ver>` 保留 `v` 前缀，例如 `v0.1.0` → `fnvm_v0.1.0_linux_amd64.tar.gz`。
- 包内只有三个文件，不含 `out/`、`dist/`、`.gopath`、测试数据。
- 二进制由 `scripts/build.sh` 编译（`CGO_ENABLED=0`、`-trimpath`、
  `-X main.version` / `-X main.commit`），静态链接，可直接在 fnOS（Debian）运行；
  `fnvm version` 会打印注入的 tag。

## 本地打包与校验

```bash
bash scripts/release.sh v0.0.0-test        # 省略版本号则用 git describe --tags --always --dirty
bash scripts/release.sh v0.0.0-test --arch arm64   # 只打 arm64（CI matrix 用）

ls -l dist/
tar -tzf dist/fnvm_v0.0.0-test_linux_amd64.tar.gz   # fnvm / README.md / LICENSE
(cd dist && sha256sum -c checksums.txt) || (cd dist && shasum -a 256 -c checksums.txt)

go version -m dist/... # 查看目标平台：GOOS=linux GOARCH=amd64|arm64
```

- 重复执行会先清空 `dist/`，不会残留旧版本文件（幂等）。
- 需要 `go`、`tar`、`sha256sum` 或 `shasum`；**不需要 sudo、不联网、不读写仓库外文件**。
- `FNVM_DIST=<dir>` 可把产物写到别处（`scripts/release-selftest.sh` 用它在临时目录里自检）。
- 本地自检：`bash scripts/release-selftest.sh`（校验产物内容/权限/静态链接/版本注入/幂等，
  并静态校验 workflow）。它也作为 `scripts/verify.sh` 的一条 gate 运行。

## 自动发布（维护者只需打 tag）

发布 workflow 位于 `.github/workflows/release.yml`：

- 触发：push 形如 `v*` 的 tag；或手动 `workflow_dispatch`（必须填版本号）。
- `build` job（matrix `amd64` / `arm64`）：`actions/checkout` → `actions/setup-go`
  （版本取自 `go.mod`）→ `bash scripts/verify.sh` → `bash scripts/release.sh "$VERSION" --arch "$ARCH"`
  → `actions/upload-artifact`。
- `publish` job（`needs: build`）：下载两个架构的产物，合并 `checksums.txt` 并用
  `sha256sum -c` 复校，然后 `gh release create`；tag 已有 Release 时改为
  `gh release upload --clobber` + `gh release edit`，**幂等更新而不是失败**。

第一次真实发布：

```bash
git tag v0.1.0
git push origin v0.1.0
```

之后 Actions 自动完成打包与 GitHub Release 创建，下载地址形如
`https://github.com/ziwindlu/fnos-vm-tools/releases/tag/v0.1.0`。

### 手动重跑

在仓库 Actions 页面选 `release` → `Run workflow`，填入要重跑的版本号（如 `v0.1.0`）。
手动触发没有 tag，所以版本号是必填项；分发包与 Release 名称都以它为准。

### 撤回一次 Release

```bash
# 删除 Release 与远端 tag（谨慎：已有人下载后不要轻易撤回）
gh release delete v0.1.0 --yes
git push origin :refs/tags/v0.1.0
git tag -d v0.1.0
```

只想替换产物而不改 tag：用 `workflow_dispatch` 重跑同一版本号，publish 会
`--clobber` 覆盖附件。

## 权限与安全

- 只使用仓库内置的 `GITHUB_TOKEN`（`permissions: contents: write`），
  **不需要也不应配置任何自定义 secret**。
- workflow 不使用 `sudo`、不安装第三方发布服务、不改仓库设置。
- 发布产物只包含 `fnvm`、`README.md`、`LICENSE`；代码里的 `AI_*` 之类环境变量与发布无关。

## 故障排查

**`scripts/verify.sh` 退出码 3（INCOMPLETE）**
出现 SKIP（常见是 runner 缺 `tmux`，`e2e-tui.sh` 会自动跳过）。SKIP 不计为通过，
workflow 会因此阻断发布而不是假绿。确认可接受时本地可用
`bash scripts/verify.sh --allow-skip`；发布链路**不应**使用该开关。

**workflow 静态校验**
`bash scripts/check-release-workflow.sh` 优先用 `actionlint`；未安装时明确打印降级信息，
用 ruby/psych 真正解析 YAML 并逐条断言触发条件、权限、matrix、上传/下载路径、
Release 幂等与「无自定义 secret」。两边都不可用时会失败并要求安装其一，不会静默通过。

**版本号不对**
`fnvm version` 依赖 `-X main.version` 注入。`go build` 直接构建是 `dev`；
走 `scripts/build.sh` / `scripts/release.sh` 才会注入 tag 或 `git describe` 结果。
