# GopherPurge

一款极简、绿色免安装的 Windows 内存净化工具，基于 **Go + Wails v2** 与原生暗黑 Web UI 构建，面向大内存主机（如 32GB）解决工作集与 Standby 缓存长期居高不下的问题。

## 文档

- [Wiki 技术文档](docs/WIKI.md)：系统架构、内存监控原理、释放流程、权限模型、构建指南与 FAQ。

---

## 核心特性

- **实时内存监控**：通过 Win32 `GlobalMemoryStatusEx`、`K32GetPerformanceInfo` 与 `NtQuerySystemInformation(SystemMemoryListInformation)` 每秒推送物理已用、可用、系统缓存（Standby / Cache）与占用率。
- **双模式手动释放**：
  - **深度净化（默认）**：遍历修剪进程工作集（`K32EmptyWorkingSet`）+ 清理 Standby 列表（`MemoryPurgeStandbyList`）+ 修剪系统文件缓存（`SetSystemFileCacheSize`）；默认不强制刷盘（`MemoryFlushModifiedList`），在显著释放内存的同时尽量避免磁盘 I/O 尖峰。
  - **轻度修剪**：仅修剪进程工作集，对后台程序干扰更小。
- **释放明细透明反馈**：每次释放后展示物理释放量、工作集累计修剪量、缓存释放量、已处理/跳过受保护进程数与耗时。
- **原生暗黑极简小窗**：`388×624` 固定无边框窗口，支持标题栏窗口置顶（Pin）、3 秒防连点冷却条、零磁盘配置残留，并自动跳过 `GopherPurge` 自身与 WebView2 子进程树以保持界面流畅。
- **内嵌 UAC 提权清单**：编译时嵌入 `requireAdministrator` Manifest 与 `PerMonitorV2` 高 DPI 声明，双击 `.exe` 即具备完整清理权限。

---

## 目录结构

```text
GopherPurge/
├── main.go                           # Wails v2 应用入口与窗口配置
├── app.go                            # 后端绑定方法与 1s 内存事件推送
├── internal/memory/
│   ├── types.go                      # 数据结构、模式归一化与进程树排除逻辑
│   ├── memory_windows.go             # Windows 底层内存查询与工作集/缓存释放实现
│   └── memory_test.go                # 单元测试
├── frontend/dist/                    # 原生 HTML / CSS / Vanilla JS 暗黑界面（零构建依赖）
│   ├── index.html
│   ├── styles.css
│   └── app.js
├── build/
│   ├── appicon.png                   # 应用图标源文件
│   └── windows/
│       ├── wails.exe.manifest        # UAC requireAdministrator 与 DPI 清单
│       └── info.json                 # Windows 可执行文件版本元数据
└── wails.json                        # Wails v2 打包配置
```

---

## 构建与运行

### 环境要求

- Windows 10 / Windows 11（系统内置 Microsoft Edge WebView2 Runtime）
- Go `1.20+`
- Wails CLI `v2.7+`（安装：`go install github.com/wailsapp/wails/v2/cmd/wails@v2.7.0`）

### 运行测试

```bash
go test -v ./...
```

### 编译单文件 `.exe`

```bash
wails build -clean -ldflags "-s -w"
```

编译产物位于 `build/bin/GopherPurge.exe`，单文件绿色免安装，不依赖外部 DLL，直接双击运行即可（将自动弹出 UAC 管理员授权提示）。

---

## 使用说明与注意事项

1. **关于“轻度修剪”与任务管理器数字变化**：Windows 会在进程工作集被修剪后将部分内存页转入 **Standby（备用）缓存**，因此在「轻度修剪」模式下，任务管理器的“使用中”数值下降可能不明显，但界面上的工作集修剪与系统缓存变化会如实反映；如需彻底回收备用缓存，请使用默认的「深度净化」。
2. **仅手动按需触发**：工具刻意不提供高频自动清理功能，并提供 3 秒释放冷却，以避免频繁触发页面文件交换导致系统卡顿。
3. **风险提示**：清理过程可能会短暂冻结部分后台程序，请勿在大型游戏、音视频实时录制或渲染期间点击释放。
