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

# dist/ 里只有 tar.gz 与 checksums.txt，先解包再看二进制的构建信息：
tar -xzf dist/fnvm_v0.0.0-test_linux_amd64.tar.gz -O fnvm > /tmp/fnvm
go version -m /tmp/fnvm   # 查看目标平台：GOOS=linux GOARCH=amd64|arm64
```

- 重复执行会先清空 `dist/`，不会残留旧版本文件（幂等）。
- 需要 `go`、`tar`、`sha256sum` 或 `shasum`；**不需要 sudo、不读写仓库外文件**。
  打包本身不联网；只有在模块缓存尚未就绪（首次构建、缺依赖）时才需要能访问
  Go module proxy，缓存就绪后即可完全离线重复构建。
- `FNVM_DIST=<dir>` 可把产物写到别处（`scripts/release-selftest.sh` 用它在临时目录里自检）。
- 本地自检：`bash scripts/release-selftest.sh`（校验产物内容/权限/静态链接/版本注入/幂等，
  并静态校验 workflow）。它也作为 `scripts/verify.sh` 的一条 gate 运行。

## 自动发布（维护者只需打 tag）

发布 workflow 位于 `.github/workflows/release.yml`：

- 触发：push 形如 `v*` 的 tag；或手动 `workflow_dispatch`（必须填版本号）。
- `build` job（matrix `amd64` / `arm64`）：`actions/checkout` → `actions/setup-go`
  （版本取自 `go.mod`）→ `bash scripts/verify.sh` → `bash scripts/release.sh "$VERSION" --arch "$ARCH"`
  → `actions/upload-artifact`。
- `publish` job（`needs: build`）：先 `fetch-depth: 0` 取回全部 tag，用
  `scripts/check-release-tag.sh "$VERSION"` **校验版本号对应的 tag 已存在**
  （不存在则失败退出，不会创建 tag）；再下载两个架构的产物，合并 `checksums.txt`
  并用 `sha256sum -c` 复校，然后 `gh release create --verify-tag`；tag 已有 Release
  时改为 `gh release upload --clobber` + `gh release edit`，**幂等更新而不是失败**。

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

**手动重跑必须是已存在的 tag**：publish 第一步会校验 `refs/tags/<version>`，
不存在就失败退出——`workflow_dispatch` 不会替你创建 tag（否则会发布一个指向
默认分支 HEAD 的错误版本）。需要发新版本时先打 tag 并 push。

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

- 只使用仓库内置的 `GITHUB_TOKEN`，**不需要也不应配置任何自定义 secret**。
- 权限最小化：workflow 与 `build` job 都是 `contents: read`，只有 `publish` job
  单独声明 `contents: write`（创建/更新 Release 与附件所需）。
- workflow 不使用 `sudo`、不安装第三方发布服务、不改仓库设置。
- 发布产物只包含 `fnvm`、`README.md`、`LICENSE`。

## 故障排查

**`scripts/verify.sh` 退出码 3（INCOMPLETE）**
出现 SKIP（常见是 runner 缺 `tmux`，`e2e-tui.sh` 会自动跳过）。SKIP 不计为通过，
workflow 会因此阻断发布而不是假绿。确认可接受时本地可用
`bash scripts/verify.sh --allow-skip`；发布链路**不应**使用该开关。

**workflow 静态校验**
`bash scripts/check-release-workflow.sh` 会同时跑两道检查：装了 `actionlint` 就先做
语法/表达式检查（未安装时明确打印降级信息），随后**始终**用 ruby/psych 解析 YAML 并
逐条断言触发条件、最小权限（写权限只给 publish）、matrix、tag 防护、上传/下载路径、
Release 幂等与「无自定义 secret」。缺 ruby 时会失败并要求安装，不会静默通过。

**workflow_dispatch 报「没有对应的 git tag」**
这通常是填了一个还没打的版本号。校验步骤（`scripts/check-release-tag.sh`）故意
失败退出，不会替你创建 tag；先 `git tag <version> && git push origin <version>` 再重跑。

**版本号不对**
`fnvm version` 依赖 `-X main.version` 注入。`go build` 直接构建是 `dev`；
走 `scripts/build.sh` / `scripts/release.sh` 才会注入 tag 或 `git describe` 结果。
