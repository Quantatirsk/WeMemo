# 构建、打包与验收指南

所有构建、打包与验收命令均在仓库根目录执行。

## 目标发布矩阵（6 个平台 · 统一安装包模式）

统一打包脚本位于 [scripts/build-all.sh](../scripts/build-all.sh)，对全部 6 个平台/架构统一**只输出标准安装包**（不保留裸二进制、`.app`、`.tar.gz` 或 `.zip`）：

| 平台/架构 | 输出目录 | 安装包产物 |
| --- | --- | --- |
| `darwin/arm64` | `build/darwin-arm64/` | `wememo-0.0.1-arm64.dmg` |
| `darwin/amd64` | `build/darwin-amd64/` | `wememo-0.0.1-amd64.dmg` |
| `windows/amd64` | `build/windows-amd64/` | `wememo-setup-0.0.1-amd64.exe`（NSIS 自解压安装包） |
| `windows/arm64` | `build/windows-arm64/` | `wememo-setup-0.0.1-arm64.exe`（NSIS 自解压安装包） |
| `linux/arm64` | `build/linux-arm64/` | `wememo_0.0.1_arm64.deb`、`wememo-0.0.1-1.aarch64.rpm` |
| `linux/amd64` | `build/linux-amd64/` | `wememo_0.0.1_amd64.deb`、`wememo-0.0.1-1.x86_64.rpm` |

每次全量构建都会在 `build/SHA256SUMS.txt` 自动生成全部安装包的 SHA-256 校验清单。

## 常用构建命令

```bash
# 1. 安装前端依赖
bun install

# 2. 仅重新生成 TypeScript 绑定与检查类型
bun run generate
bun run typecheck

# 3. 编译本机单文件（开发调试用）
bun run build

# 4. 一键打包全部 6 个平台的标准安装包（需本机已安装 makensis）
bun run bundle

# 5. 仅打包指定平台安装包（例如仅打 Linux ARM64 供统信 UOS 使用）
bun run build:linux-arm64
# 或自定义子集：
bash scripts/build-all.sh darwin/arm64,windows/amd64
```

> 说明：MyGo 为零 cgo 架构，在 macOS 主机上即可直接交叉编译 Windows 与 Linux（`arm64` / `amd64`），无需目标平台的 GTK/WebKit 开发库或交叉 C 工具链。

## Windows 自解压安装包（NSIS）与打包签名署名

- **应用元信息署名**：[mygo.config.ts](../mygo.config.ts) 已为全部平台写入作者与邮箱（`Quant <pengzhia@gmail.com>`）及非商用版权声明：
  - **macOS**：写入 `.app/Contents/Info.plist` 的 `NSHumanReadableCopyright` 与 `CFBundleGetInfoString`；如需 Apple Developer ID 正式代码签名，可设置环境变量 `WEMEMO_MACOS_SIGNING_IDENTITY="Developer ID Application: ..."`。
  - **Windows**：写入 `.exe` 的 PE `VS_VERSION_INFO`（`CompanyName` / `LegalCopyright`）以及 NSIS 安装程序的版本信息与「设置 → 应用」发布者（[resources/installer.nsh](../resources/installer.nsh)）；如需 Authenticode 数字签名，可设置 `WEMEMO_WINDOWS_CERT=/path/to/cert.pfx` 与 `MYGO_WINDOWS_CERTIFICATE_PASSWORD`（macOS 上需安装 `osslsigncode`）。
  - **Linux**：写入 `.deb` 的 `Maintainer`、`.rpm` 的 `Packager` / `License` 以及 `.desktop` 描述信息。
- **生成 Windows 自解压安装包（`wememo-setup-0.0.1-*.exe`）**：
  - macOS 上安装 NSIS 即可直接交叉产出 LZMA 自解压安装向导（支持自选安装目录、免管理员安装、开始菜单/桌面快捷方式与卸载程序）：
    ```bash
    brew install makensis
    bash scripts/build-all.sh windows/amd64,windows/arm64
    ```
  - 在 Windows 主机上执行打包时，MyGo 会自动下载 NSIS，无需手动安装。

## 全链路测试与验收

```bash
# Go 竞态检测单元测试 + 多平台静态检查
go test -race -count=1 ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go vet ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...

# 前端单元测试、类型检查与生产构建
bun test
bun run typecheck
bun run build:web

# E2E 冒烟检查（需先执行 bun run build 生成本机 ./wememo）
node e2e/verify_e2e.mjs
```
