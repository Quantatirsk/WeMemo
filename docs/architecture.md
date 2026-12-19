# WeMemo（企微拾光）架构说明

WeMemo 基于 **纯 Go（零 cgo）+ MyGo + React 19 + Tailwind CSS v4 + Motion** 构建，核心目标是在严格只读（`O_RDONLY`、零写锁、不修改原客户端数据）的前提下，提供秒开级聊天检索、全模态知识图谱、「拾光」统计视图与离线 HTML 归档导出能力。

## 后端分层（Go `internal/`）

```text
.
├── main.go                    # 单一入口：桌面 GUI / CLI 子命令 / 旧版 Linux 自动降级调度
├── service.go                 # MyGo RPC 与原生窗口 adapter（委托至 internal/session 与 internal/kg）
├── cli_offline.go             # 终端 CLI 与交互式 TTY 离线 HTML 导出向导 adapter
├── fallback_web.go            # 旧版 Linux 无 TTY 时的本地令牌鉴权浏览器导出引导 adapter
├── tools/wememo-anydoc/       # 内置 Rust 文档解析与纯 Rust PDF 页面渲染工具（hayro + anydoc）
└── internal/
    ├── platform/              # 叶子包：路径规范、客户端探活、AppConfig、11 库 Canonical DB Catalog
    ├── storage/               # 存储原语：APFS clonefile(2) 原子拷贝、符号链接校验、RO SQLite 与可淘汰表结构缓存
    ├── crypto/                # SM4-CBC / AES-128-CBC 页解密、WAL 补丁、macOS/Linux/Windows 进程密钥匹配、keys.json 读写
    ├── mirror/                # 只读热镜像管理器（冷启并行解密 + 增量 WAL 刷新）
    ├── protobuf/              # 45 种企微消息体解码、嵌套合并转发媒体引用抽取（ExtractMediaRefs / DecodeAppInfoKey）
    ├── media/                 # 容器内沙箱路径校验、媒体解析器、回环 MediaServer、进程内远程头像抓取
    ├── glimmer/               # 拾光 v5「时光档案馆」引擎（全历史/单年双尺度、10 章架构、三级数据引擎 L3 语义完整 / L2 图谱离线+锚点持久化 / L1 纯 SQLite 词法与词典回退、指纹缓存 glimmer_base_v5.json）
    ├── docindex/              # 文档抽取与切片（调用内置 wememo-anydoc，兼容纯 Go OOXML/纯文本降级）
    ├── kg/                    # 全模态知识图谱与语义智能 v2 引擎（RelateDB v1.7.0 托管、组织树与元数据同步、内联向量预过滤、三模态专家发现、Louvain 跨模态议题卷宗、六维工作原型、零 OCR 视觉分类、文档共振/语义血缘、自我中心 SNA、版本化预计算缓存与 5 工具只读 MCP 网关）
    ├── openexport/            # 开放格式与单文件离线 HTML 查看器导出器（JSONL / CSV / SQLite / viewer.html）
    ├── engine/                # 只读查询引擎（会话/消息窗口/搜索/通讯录/收藏/洞察/图谱与导出数据源外观）
    └── session/               # 运行时会话控制器（数据源生命周期、后台 watcher、环境诊断、单飞可取消 OpenExportRunner）
```

### 关键设计约束

1. **叶子包无环依赖**：`internal/platform` 不依赖任何其他 `internal/*` 包；底层磁盘与 SQLite 能力沉淀在 `internal/storage`。
2. **单一数据库目录真相**：11 个企微本地数据库定义集中在 `internal/platform/catalog.go`，镜像、引擎与诊断全部复用 `(*WeComLayout).DBDescriptors()`。
3. **单一运行时会话与导出入口**：桌面端 `NativeService`、终端 CLI 与降级 Web 引导页共同委托给 `internal/session`（含 `OpenExportRunner`），避免状态机和导出流程分叉。
4. **严格安全沙箱**：
   - 本地文件打开/路径解析经过 `storage.ResolvePathWithSymlinks` 与容器目录包含校验，全部文件通过系统默认应用打开。
   - 离线 HTML 导出禁止写入企微数据目录内部，目录打开操作显式拒绝 `.app` 包路径。
   - 严禁在 CLI 输出或日志中泄漏明文十六进制密钥或 API Key。

## 前端分层（React 19 `src/`）

- `src/mygo.ts`：由 `MYGO_GENERATE=src/mygo.ts go run .` 自动生成的强类型 RPC 与事件绑定（含强类型 `YearGlimmer` / `GlimmerPayload` / KG & OpenExport 模型）。
- `src/components/message/`：
  - `richText.tsx`：统一 URL 识别、企微 `[表情]`、可点击 `@提及` 与搜索高亮渲染（由 `ChatStage` 与 `ForwardRecordView` 共享）。
  - `MessageCards.tsx`：统一名片、位置与富文本卡片标记渲染（由 `ChatStage`、`ForwardRecordView` 与 `FavoritesView` 共享）。
- `src/components/knowledge/`：全模态知识图谱工作台（五模态内联预过滤检索、三标签洞察工作台：议题卷宗与三模态专家 / 零 OCR 视觉与文档共振血缘 / 自我中心 SNA 与文件传播链、同事协作画像抽屉 `PersonCollabDrawer`、RelateDB 与 7 工具只读 MCP 配置面板）。
- `src/components/OpenExportModal.tsx`：离线 HTML 查看器与开放格式导出配置弹窗（挂载在左下角「更多」菜单）。
- `src/components/AboutModal.tsx`：应用关于弹窗（作者信息、联系邮箱与非商用声明）。
- `src/lib/messageWindow.ts`：纯函数虚拟窗口状态机（初始窗口、实时尾部合并、向前翻页与 `MAX_DOM_MESSAGES` 裁剪、向后翻页去重），可脱离 DOM 直接通过 `bun test` 单元测试。
- `src/glimmer/`：拾光 v5「暖色年鉴」前端（左侧 10 章卷帙目录 + 全部历史/单年切换 + 右侧长卷滚动、D3 河流图/年轮/关系生命周期/原型雷达、`PersonCollabDrawer` 下钻联动与 `html-to-image` 高清 PNG 藏书票印记导出）。

## 密钥缓存路径规范

密钥缓存统一使用当前产品标准路径（`企微拾光/keys.json`），不保留旧版历史路径兼容；上游第三方客户端标识符（`三峡行云`、`UniWeCom`、`WXWorkLocal`、`com.tencent.*`）保持原样以保证进程与数据目录定位准确。
