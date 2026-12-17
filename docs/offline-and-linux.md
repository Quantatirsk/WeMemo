# 离线数据副本与旧版 Linux / 统信 UOS 降级指南

## 适用场景

当目标机器为**旧版统信 UOS（如 ARM64 / 旧版 glibc / 缺少 GTK 4.14 与 WebKitGTK 6.0）**或需要将数据迁移到另一台 **Windows / macOS** 电脑查阅时，可使用同一份 `wememo` 二进制在源机一键脱密导出**便携离线数据副本**，拷走后在目标机免密钥只读打开。

## 单一入口自动降级机制

在 Linux 上直接启动 `./wememo` 时，程序会自动执行图形环境与 WebKitGTK 6.0 预检：

1. **支持原生桌面窗口**：直接启动完整 MyGo 图形桌面端。
2. **不支持原生桌面窗口（自动降级）**：
   - **终端交互环境（TTY）**：自动进入终端交互式离线采集向导。
   - **桌面双击启动（无 TTY，有图形会话）**：自动启动绑定 `127.0.0.1` 的随机令牌鉴权本地 Web 引导页，并打开系统浏览器进行可视化一键导出。
   - **纯无头脚本环境（无 TTY 且无图形会话）**：直接执行一次性离线副本导出。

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

# 一键导出完整便携离线副本（内网/断网机器建议追加 --skip-network-avatars）
sudo ./wememo --export-offline ~/企微拾光离线副本
sudo ./wememo --export-offline ~/企微拾光离线副本 --skip-network-avatars

# 跳过大附件（仅保留图片、语音、表情及 <= 20 MiB 文件）
sudo ./wememo --export-offline ~/企微拾光离线副本 --include-large-files=false

# 仅使用明文库或已有 keys.json，不扫描进程内存
./wememo --export-offline ~/企微拾光离线副本 --no-key-extract

# 手动指定数据根目录或进程 PID
sudo ./wememo --source /path/to/wecom_data --pid 12345 --export-offline ~/企微拾光离线副本

# 手动强制进入降级引导模式
./wememo --fallback-web
./wememo --fallback-cli

# 在桌面端直接打开已有便携离线副本（只读免密钥）
./wememo --offline ~/企微拾光离线副本
```

## 便携离线副本目录结构

```text
企微拾光离线副本/
├── manifest.json              # 副本版本、账号摘要、统计计数、数据库清单与导出选项
├── insights.json              # 预计算的「拾光」统计缓存（v4 强类型结构）
├── db/
│   ├── Info.sqlite            # 解密后的只读明文聊天库
│   ├── Session.sqlite         # 通讯录与组织架构库
│   ├── ...                    # 其他存在的可选功能库（Collection / Calendar 等）
│   └── offline_media.sqlite   # 附件与头像索引（统一 POSIX 相对路径，跨平台兼容）
├── avatars/                   # 去重后的联系人/群聊/应用头像
└── media/                     # 按 SHA-256 去重归档的图片、语音（含 .wav）、视频与文件
```

- 副本支持**增量导出**：重复导出到同一目录会保留原 `CreatedAt` 并跳过已存在的媒体与头像文件。
- 导出结束自动执行 `ValidateBundleDir` 自检，并在 Linux/macOS `sudo` 运行场景下自动将导出目录归属修复回原普通用户（`SUDO_USER`）。
