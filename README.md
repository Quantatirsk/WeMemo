# WeMemo（企微拾光）

> [!IMPORTANT]
> **免责与非商用声明**：本项目（**WeMemo**）**仅供个人学习与技术研究使用，严禁作为任何商业用途**（包括但不限于售卖、打包分发牟利、商业集成或提供付费服务）。使用者须自行确保仅对本人拥有合法权限的本地数据进行研究与备份；因违规使用产生的一切责任均由使用者自行承担。详情请参阅 [LICENSE](./LICENSE)。
>
> **Disclaimer**: This repository (**WeMemo**) is provided strictly **for learning and research purposes only. Commercial use is strictly prohibited.** See [LICENSE](./LICENSE) for details.

基于纯 Go（零 cgo）+ [MyGo](https://github.com/egoist/mygo) + React 19 + Tailwind CSS v4 + Motion 构建的本地只读消息浏览、全模态知识图谱、离线 HTML 归档与「拾光」年度洞察原生桌面端，原生支持 **macOS / Windows / Linux**。

- **仓库地址**：[`https://github.com/Quantatirsk/WeMemo`](https://github.com/Quantatirsk/WeMemo)
- **版本**：`0.0.1`
- **作者**：Quant (`pengzhia@gmail.com`)
- **许可协议**：非商业学习研究许可（见 [LICENSE](./LICENSE)）

## 仓库结构

```text
.
├── README.md                  # 项目总览与快速开始
├── LICENSE                    # 非商业学习研究许可协议（严禁商用）
├── mygo.config.ts             # 多端打包、署名与安装包配置
├── go.mod / go.sum            # Go 依赖定义
├── package.json / bun.lock    # 前端依赖与脚本入口
├── main.go / service.go       # 原生桌面端、CLI 与自动降级入口
├── internal/                  # Go 后端分层（platform / storage / crypto / mirror / protobuf / media / analytics / docindex / kg / openexport / engine / session）
├── src/                       # React 19 + TypeScript 前端（含 src/glimmer/ 拾光工作台）
├── resources/                 # 多端图标、NSIS 安装包署名脚本与 Linux 降级引导页
├── scripts/build-all.sh       # 6 平台统一安装包构建脚本
├── e2e/verify_e2e.mjs         # 端到端冒烟验收脚本
└── docs/                      # 技术文档
    ├── architecture.md        # 后端分层、SQLite 只读镜像与前端模块设计
    ├── offline-and-linux.md   # 离线 HTML 查看器导出规范、CLI 与旧版统信/Linux 自动降级
    └── build-and-release.md   # 6 平台统一安装包构建、签名署名与测试验收
```

## 核心特性

1. **零导出只读直读 + 实时 WAL 热刷新**
   - 严格以只读方式（`O_RDONLY`，零锁、零写操作）读取本地客户端数据库：
     - `Messages1/Info.db`（聊天记录、会话置顶/免打扰/草稿/群公告/群置顶消息/引用回复/已读未读回执/45 类消息解析）
     - `Messages1/Session.db` + `SessionFTS.db`（全量组织架构树、通讯录、工作状态、备注、自定义字段、常用联系人）
     - `collection/Collection.db`（收藏夹及 `MSG_APPINFO` 原消息联动跳转）
     - `FileMapping/file_mapping.db` + `local_storage_index.db`（零拷贝媒体与真实群聊拼图头像缓存）
   - 自动复用已有本机密钥缓存（`keys.json`）。
   - 多核并行 SM4-CBC / AES-128-CBC 页解密，运行期间通过写时复制 + WAL 增量补丁后台热更新本地只读镜像，实时推送新消息至界面。

2. **高还原原生多工作区 UI/UX**
   - **消息**：置顶会话、免打扰标识、草稿与 `@我` 标记、真实群聊拼图头像、双向 `react-virtuoso` 虚拟滚动、群公告条与群置顶消息条、点击引用直接跳转原消息、点击己方已读/未读查看具体人员列表、语音转文字与 `.silk.wav` 播放（支持 `silk-wasm` 解码降级）、AI 助手 Markdown、微盘/文档/审批/名片/位置/小程序卡片、合并转发子窗口、点击任意头像查看同事名片弹窗、右侧群/单聊详情抽屉。
   - **通讯录**：支持姓名/拼音/账号/邮箱/手机/部门即时检索、常用联系人与多级懒加载组织架构树。
   - **收藏**：按分类浏览本地收藏并直达原聊天消息。
   - **拾光（`⌘Y`）**：暖杏陶土单屏多视图平滑切换时光洞察，支持按年穿透定位主窗口原消息。
   - **全模态知识图谱**：内置 RelateDB v1.7.0 与 `wememo-anydoc`（支持 PDF/Office 文本抽取与纯 Rust 页渲染），支持 30 分钟增量同步、混合向量/关键词/图谱检索引擎与本地只读 MCP Server。
   - **离线 HTML 归档导出**：支持一键导出开放格式数据包（`viewer.html` + `messages.jsonl` + `manifest.json`，可选 CSV / SQLite），无需安装客户端即可在任意浏览器离线还原浏览。

## 开发、构建与打包

> 前置依赖：Go 1.27+、[Bun](https://bun.sh/)；交叉打包 Windows NSIS 自解压安装包需安装 `makensis`（macOS：`brew install makensis`）。
> 说明：本项目使用 [MyGo](https://github.com/egoist/mygo) 作为跨平台桌面框架，已直接引用 `github.com/egoist/mygo v1.0.0-beta.13` 公开模块，克隆本仓库即可独立构建与打包。

```bash
# 安装前端依赖
bun install

# 生成 MyGo 绑定 + 前端编译 + 编译本机单文件（开发调试）
bun run build
./wememo

# 直接打开「拾光」窗口
./wememo --glimmer

# 一键构建全部 6 个平台的标准安装包（.dmg / Windows NSIS setup.exe / .deb / .rpm）
bun run bundle
```

## 命令行模式与旧版 Linux / 统信 UOS 自动降级

同一个 `wememo` 二进制同时承担**原生桌面端**与**离线 HTML 查看器导出器**：在旧版 Linux（例如缺少 GTK 4.14 / WebKitGTK 6.0 的统信 UOS ARM64）上直接启动 `./wememo` 时，会自动退回到离线 HTML 导出模式（有终端 TTY 时走交互式命令行向导；桌面双击无 TTY 时自动拉起本地浏览器导出引导页），导出完成后可直接在当前电脑浏览器打开 `viewer.html` 离线浏览历史聊天记录与媒体附件。

```bash
./wememo --version                                                      # 查看版本与声明
./wememo --doctor                                                       # 环境、进程、内存可读性与数据库密钥诊断
sudo ./wememo --key-extract [--keys-out ./keys.json]                    # 只读提取并缓存本机数据库密钥
./wememo --key-status                                                   # 查看本机密钥缓存状态
sudo ./wememo --export-html ~/企微拾光离线归档                           # 一键导出离线 HTML 查看器（默认轻量媒体）
sudo ./wememo --export-html ~/企微拾光离线归档 --media-mode=full --include-csv --include-sqlite
./wememo --fallback-web                                                 # 手动以本地浏览器离线 HTML 导出引导页启动
./wememo --fallback-cli                                                 # 手动以终端交互式离线 HTML 导出向导启动
```

## 测试与验收

```bash
go vet ./...
go test -race -v -count=1 ./...
bun test
node e2e/verify_e2e.mjs
```

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | Go 后端分层、SQLite 只读镜像、强类型「拾光」引擎与 React 19 前端模块设计 |
| [docs/offline-and-linux.md](docs/offline-and-linux.md) | 离线 HTML 查看器归档格式、单一入口 CLI、旧版统信 UOS / Linux 自动降级模式 |
| [docs/build-and-release.md](docs/build-and-release.md) | 6 平台统一安装包构建、签名署名、`SHA256SUMS.txt` 校验及全链路验收命令 |

## 作者与许可

- **作者**：Quant (`pengzhia@gmail.com`)
- **声明**：本项目仅供学习研究使用，严禁作为商业用途。详见 [LICENSE](./LICENSE)。
