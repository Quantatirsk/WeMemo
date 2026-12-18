# 离线 HTML 归档与旧版 Linux / 统信 UOS 降级指南

## 适用场景

当目标机器为**旧版统信 UOS（如 ARM64 / 旧版 glibc / 缺少 GTK 4.14 与 WebKitGTK 6.0）**，或希望把历史聊天记录导出为开放、免密钥、跨平台长期保存的数据包时，可使用同一份 `wememo` 二进制一键脱密导出**离线 HTML 查看器归档**。导出完成后，直接双击 `viewer.html` 即可在本机或任意其他设备的浏览器中离线浏览消息与附件。

## 单一入口自动降级机制

在 Linux 上直接启动 `./wememo` 时，程序会自动执行图形环境与 WebKitGTK 6.0 预检：

1. **支持原生桌面窗口**：直接启动完整 MyGo 图形桌面端。
2. **不支持原生桌面窗口（自动降级）**：
   - **终端交互环境（TTY）**：自动进入终端交互式离线 HTML 导出向导。
   - **桌面双击启动（无 TTY，有图形会话）**：自动启动绑定 `127.0.0.1` 的随机令牌鉴权本地 Web 引导页，并打开系统浏览器进行可视化一键导出；导出完成后支持直接打开结果目录或预览 `viewer.html`。
   - **纯无头脚本环境（无 TTY 且无图形会话）**：直接执行一次性离线 HTML 归档导出。

## 常用命令行参数

```bash
# 查看版本与声明信息
./wememo --version

# 诊断数据目录、三峡行云进程、内存可读性与密钥命中状态
./wememo --doctor
./wememo --key-status

# 只读提取并缓存本机解密密钥（可选同时导出便携 keys.json）
sudo ./wememo --key-extract
sudo ./wememo --key-extract --keys-out ./keys.json

# 一键导出离线 HTML 查看器（默认 --media-mode=light：含图片/语音/文档，跳过视频）
sudo ./wememo --export-html ~/企微拾光离线归档

# 完整媒体模式（含视频），并附加 CSV 与只读 SQLite 分析库
sudo ./wememo --export-html ~/企微拾光离线归档 --media-mode=full --include-csv --include-sqlite

# 仅导出纯文本消息与索引，不拷贝任何媒体附件
sudo ./wememo --export-html ~/企微拾光离线归档 --media-mode=none

# 仅使用明文库或已有 keys.json，不扫描进程内存
./wememo --export-html ~/企微拾光离线归档 --no-key-extract

# 手动指定数据根目录或进程 PID
sudo ./wememo --source /path/to/wecom_data --pid 12345 --export-html ~/企微拾光离线归档

# 手动强制进入降级引导模式
./wememo --fallback-web
./wememo --fallback-cli
```

## 离线 HTML 归档目录结构

```text
企微拾光离线归档/
├── viewer.html          # 自包含离线查看器（无外网依赖，兼容统信 UOS 旧版 Chromium，双击直接打开）
├── manifest.json        # 归档版本、账号摘要、统计计数、筛选条件与导出选项
├── users.json           # 联系人与群成员基础信息表
├── conversations.json   # 会话列表、置顶/免打扰与消息计数
├── messages.jsonl       # 全量消息明细（按行 JSON，便于 Python / DuckDB / jq 直接分析）
├── messages.csv         # 可选（--include-csv）：UTF-8 BOM CSV，可直接用 Excel / WPS 打开
├── archive.sqlite       # 可选（--include-sqlite）：标准化明文 SQLite 数据库（含 FTS/索引）
└── media/               # 按 SHA-256 去重归档的图片、语音（含 .wav）、文档与视频（按 media-mode 决定）
```

- 导出前会自动校验目标路径，禁止写入企业微信/三峡行云原始数据目录内部。
- 在 Linux/macOS 使用 `sudo` 运行导出时，结束后会自动将归档目录归属修复回原普通用户（`SUDO_USER`）。
