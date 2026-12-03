# GopherPurge · Wiki 技术文档

> 版本 v1.0.0 ｜ 适用平台 Windows 10 / 11 ｜ 构建栈 Go + Wails v2 ｜ 文档更新日期 2026-12-03
>
> 本文档所有内容均依据仓库 `tiny999-web/GopherPurge` 的**真实源码**整理（`app.go`、`main.go`、`internal/memory/memory_windows.go`、`internal/memory/types.go`、`build/windows/wails.exe.manifest`），不描述未经代码证实的行为。

---

## 目录

1. [产品概览](#1-产品概览)
2. [系统架构](#2-系统架构)
3. [模块详解](#3-模块详解)
4. [内存模型与监控原理](#4-内存模型与监控原理)
5. [释放流程深入](#5-释放流程深入)
6. [权限与安全模型](#6-权限与安全模型)
7. [前端界面](#7-前端界面)
8. [构建与运行](#8-构建与运行)
9. [FAQ 与已知行为](#9-faq-与已知行为)
10. [设计取舍与后续版本](#10-设计取舍与后续版本)

---

## 1. 产品概览

GopherPurge 是一款**极简、绿色免安装**的 Windows 内存净化工具，基于 Go + Wails v2 与原生暗黑 Web UI 构建，面向大内存主机（如 32GB）解决工作集与 Standby 缓存长期居高不下的问题。

### 设计目标

| 目标 | 落地方式 |
|---|---|
| 绿色免安装 | 单文件 `.exe`，无外部 DLL 依赖，零磁盘配置残留 |
| 权限一步到位 | 编译期嵌入 `requireAdministrator` UAC 清单，双击即具备完整清理权限 |
| 视觉克制 | `388×624` 固定无边框窗口，暗黑主题，原生 HTML/CSS/JS 零前端构建依赖 |
| 结果透明 | 每次释放后如实回报物理释放量、工作集修剪量、缓存释放量、处理/跳过进程数、耗时 |
| 不误伤自身 | 自动跳过自身进程与 WebView2 子进程树，保证界面在清理期间不卡顿 |

### 三个核心能力

- **实时内存监控** —— 每秒推送物理已用、可用、系统缓存（Standby / Cache）与占用率。
- **双模式手动释放** —— 深度净化（默认）与轻度修剪。
- **释放明细反馈** —— 一次操作的真实影响全部可见，不隐藏、不夸大。

---

## 2. 系统架构

GopherPurge 采用 Wails v2 标准的**前后端分离 + 绑定**结构：

```text
┌─────────────────────────────────────────────┐
│              WebView2 渲染层                   │
│  index.html / styles.css / app.js（原生 JS）   │
│  ┌───────────────┐   ┌──────────────────┐    │
│  │  内存仪表盘     │◄──┤ memory:update     │    │
│  │  释放按钮      │───►│ 事件流（1s 推送）  │    │
│  │  置顶 / 最小化 │   └──────────────────┘    │
│  └───────────────┘                            │
│              ↑ 绑定调用                        │
├──────────────────────────────────────────────┤
│            Go 后端（app.go / App）             │
│  GetMemoryInfo / ReleaseMemory /             │
│  ToggleAlwaysOnTop / MinimizeWindow /        │
│  CloseApp                                    │
│  startMemoryTicker（1s ticker 事件推送）       │
├──────────────────────────────────────────────┤
│      internal/memory（Windows 底层实现）        │
│  GlobalMemoryStatusEx / K32GetPerformanceInfo│
│  NtQuerySystemInformation / K32EmptyWorking │
│  Set / MemoryPurgeStandbyList /              │
│  SetSystemFileCacheSize                      │
├──────────────────────────────────────────────┤
│            Windows 内核 / 内存管理器           │
└─────────────────────────────────────────────┘
```

### 数据流

- **监控**：`app.startMemoryTicker()` 启动一个 `1 * time.Second` 的 ticker 协程，循环调用 `memory.GetMemoryInfo()`，成功后通过 `runtime.EventsEmit(ctx, "memory:update", info)` 推给前端；失败则 `continue`（静默跳过，不中断推送）。
- **释放**：前端调用绑定的 `ReleaseMemory(mode)`，后端加锁、归一化模式、执行清理、再用 `memory:update` 事件把释放后的最新状态推回前端，同时返回 `ReleaseResult` 作为绑定返回值。
- **窗口控制**：`ToggleAlwaysOnTop` / `MinimizeWindow` / `CloseApp` 分别映射到 `runtime.WindowSetAlwaysOnTop` / `WindowMinimise` / `Quit`。

---

## 3. 模块详解

### 3.1 `main.go` — 入口与窗口配置

- `//go:embed all:frontend/dist`：把前端产物编译期内嵌进二进制，因此最终产物是单文件、无运行时资源依赖。
- 窗口参数：`Width: 388`、`Height: 624`、`DisableResize: true`、`Frameless: true`。
- 背景色 `RGBA{11, 15, 23, 255}`（深近黑），与暗黑 UI 一致。
- Windows 选项：`WebviewIsTransparent: false`、`WindowIsTranslucent: false`、`DisableWindowIcon: false`、`Theme: windows.Dark`。
- `Bind: []interface{}{app}` 把整个 `App` 暴露给前端。

### 3.2 `app.go` — 后端绑定方法

`App` 结构体持有的状态：

| 字段 | 用途 |
|---|---|
| `ctx context.Context` | Wails 生命周期上下文 |
| `releaseMu sync.Mutex` | 释放操作的并发保护（用 `TryLock`，避免重复点击） |
| `pinMu sync.Mutex` | 置顶状态切换的互斥 |
| `alwaysOnTop bool` | 当前置顶状态 |
| `stopOnce sync.Once` + `stopCh chan struct{}` | 优雅停止 ticker 协程 |

关键方法：

- `startup(ctx)`：保存 ctx、调用 `memory.InitPrivileges()`、启动内存推送协程。
- `shutdown(_)`：用 `sync.Once` 关闭 `stopCh`，保证 ticker 协程干净退出。
- `ReleaseMemory(mode)`：`TryLock` 失败直接返回错误 `"正在清理中，请稍候"` —— 这是后端层的**防连点**第一道闸（前端另有 3 秒冷却条）。
- `NormalizeMode` 之后调用 `memory.Release`，成功则推送 `memory:update`。

### 3.3 `internal/memory/types.go` — 数据结构

- `CleanMode`：`ModeLight = "light"`、`ModeDeep = "deep"`。
- `Info`：`TotalBytes`、`UsedBytes`、`AvailableBytes`、`CachedBytes`、`CacheSource`、`UsedPercent`、`IsAdmin`、`Timestamp`。
  - `CacheSource` 取值：`"standby"`（`NtQuerySystemInformation` 成功）或 `"system_cache"`（回退到 `K32GetPerformanceInfo` 的 `SystemCache`）。
- `ReleaseResult`：模式、物理释放量、缓存释放量、工作集修剪量、已处理/跳过进程数、`StandbyPurged`、`FileCacheFlushed`、`DurationMs`、`Before`/`After` 快照、`CompletedAt`、`Warnings`。
- `NormalizeMode(raw)`：**默认回退到 deep** —— 空串、非法值都按深度净化处理。
- `collectExcludedPIDs(selfPID, parentByPID)`：构造永不修剪的 PID 集合（见 [6.3 进程排除逻辑](#63-进程排除逻辑)）。
- `safeSub(a, b)`：无符号安全减法，`a > b` 才减，否则返回 0 —— 避免 `uint64` 下溢产生巨大假数值。---

## 4. 内存模型与监控原理

`GetMemoryInfo()` 一次调用聚合三类数据源，优先级与回退关系如下：

### 4.1 物理内存：`GlobalMemoryStatusEx`

- 结构体 `memoryStatusEx`：`TotalPhys`、`AvailPhys` 等字段。
- 计算：
  - `UsedBytes = safeSub(TotalPhys, AvailPhys)`
  - `UsedPercent = round(UsedBytes * 100 / TotalPhys * 10) / 10`，保留 1 位小数。
- 调用返回 0 时直接报错，`GlobalMemoryStatusEx failed: %w`。

### 4.2 缓存字节数：`NtQuerySystemInformation` 优先，`K32GetPerformanceInfo` 回退

`queryCachedBytes()` 的逻辑：

1. 页大小默认 `4096`；先用 `K32GetPerformanceInfo` 取真实 `PageSize` 与 `SystemCache`，得到回退值 `fallbackCache = SystemCache * pageSize`。
2. 再用 `NtQuerySystemInformation(SystemMemoryListInformation)`，其中：
   ```go
   systemMemoryListInformation = 80
   ```
   成功（`int32(status) >= 0`）时，把 `memList.PageCountByPriority`（8 个优先级桶）求和得到 `standbyPages`，返回 `standbyPages * pageSize`，标记来源为 `"standby"`。
3. 失败则返回回退值，标记 `"system_cache"`。

> **为什么两者不同**：`SystemCache` 是系统文件缓存总量；`PageCountByPriority` 求和是 **Standby（备用）列表**页数的合计。前者偏宽，后者更贴近"可被快速回收的干净备用页"。界面如实标注来源，不混为一谈。

### 4.3 管理员状态

`IsAdmin()` 用 `windows.GetCurrentProcessToken().IsElevated()` 判断，随 `Info` 一起推送，前端可据此提示权限情况。

---

## 5. 释放流程深入

`Release(mode)` 的完整时序：

```text
1. InitPrivileges()
2. before = GetMemoryInfo()          # 释放前快照
3. trimAllProcessWorkingSets()       # 两种模式都执行
4. if mode == deep:
      purgeStandbyList()            # Standby 列表回收
      flushSystemFileCache()        # 系统文件缓存修剪
5. time.Sleep(120ms)                # 给内存管理器一个计数器沉降窗口
6. after = GetMemoryInfo()          # 释放后快照
7. 汇总差值、耗时，返回 ReleaseResult
```

### 5.1 工作集修剪 `trimAllProcessWorkingSets()`

- 用 `CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0)` 快照进程表，`Process32First` / `Process32Next` 遍历，同时收集 `parentByPID` 与全部 `pids`（供进程树排除用）。
- 打开句柄的**权限两级降级**策略：
  ```go
  desiredAccess  = PROCESS_QUERY_INFORMATION | PROCESS_SET_QUOTA
  fallbackAccess = PROCESS_QUERY_LIMITED_INFORMATION | PROCESS_SET_QUOTA
  ```
  首选权限打不开就降级再试；仍打不开则该进程 `skipped++`。
- 修剪调用：`procEmptyWorkingSet.Call(handle)`，即 `K32EmptyWorkingSet`。失败则 `skipped++`。
- 量差统计：修剪前后各调一次 `readWorkingSet`（`K32GetProcessMemoryInfo` 取 `WorkingSetSize`），`trimmedBytes += safeSub(beforeWS, afterWS)`。
- 每个句柄用完即 `CloseHandle`。
- 进程枚举本身出错时，结果里追加 `Warnings`（`"进程枚举部分异常: %v"`），不整体失败。

### 5.2 Standby 列表回收 `purgeStandbyList()`

- 先 `enablePrivilege(SeProfileSingleProcessPrivilege)`。
- 核心调用：
  ```go
  memoryPurgeStandbyList uint32 = 4
  NtSetSystemInformation(systemMemoryListInformation, &cmd, sizeof(cmd))
  ```
- 失败（`int32(status) < 0`）时返回带 NTSTATUS 的错误，上层把 warning 写成 `"清理 Standby 缓存需要管理员权限"`，并**不会**置 `StandbyPurged = true`。

### 5.3 系统文件缓存修剪 `flushSystemFileCache()`

- 调用 `SetSystemFileCacheSize`。**刻意不使用 `MemoryFlushModifiedList`（强制刷盘）** —— 在显著回收缓存的同时尽量避免磁盘 I/O 尖峰，这是本工具一个明确的取舍。

### 5.4 结果量化的口径

- `PhysicalFreedBytes = safeSub(after.AvailableBytes, before.AvailableBytes)`
- `CacheFreedBytes   = safeSub(before.CachedBytes, after.CachedBytes)`
- `WorkingSetTrimmedBytes`：各进程修剪前后差值之和
- `DurationMs`：整段耗时
- `Warnings` 只在发生降级/失败时出现（`omitempty`）

> **120ms 沉降**：第 5 步的 `time.Sleep(120 * time.Millisecond)` 是刻意的——Windows 内存管理器更新计数器需要时间，立即读数会低估效果。

---

## 6. 权限与安全模型

### 6.1 特权启用 `InitPrivileges()`

```go
SeDebugPrivilege
SeProfileSingleProcessPrivilege
SeIncreaseQuotaPrivilege
```

用 `sync.Once` 保证只启用一次。**缺失的特权被优雅忽略**（`_ = enablePrivilege(...)`），因此即便在非提权环境运行，监控功能依然可用，只是清理能力降级——这是"功能可用 > 硬报错"的设计。

### 6.2 惰性加载

所有 DLL 与函数指针都通过 `LazySystemDLL` / `NewProc` 延迟绑定：`kernel32.dll`、`ntdll.dll`。避免启动期硬依赖、也便于按需解析。

### 6.3 进程排除逻辑 `collectExcludedPIDs`

永不修剪的 PID 集合：

- **内核伪进程**：`0`（System Idle Process）、`4`（System）
- **自身**：`selfPID`
- **自身的全部后代**：通过 `parentByPID` 建父子图，BFS 收集 `selfPID` 的子、孙……——这覆盖 Wails 自带的 `msedgewebview2` 宿主与渲染子进程。修剪掉它们会直接打断界面渲染，导致"清理时界面卡死"。

边界处理：

- 遍历父子图时跳过 `pid == 0 || pid == ppid` 的自指边（测试用例 `500: 500` 即此场景），避免死循环。
- 已排除的节点不再重复入队。

单元测试 `memory_test.go` 断言：`{0,4,100,200,300}` 必须被排除，`{400,500}` 不得被排除。

### 6.4 UAC 清单 `build/windows/wails.exe.manifest`

- `<requestedExecutionLevel level="requireAdministrator" uiAccess="false"/>` —— 双击即弹 UAC，无需用户自行"以管理员身份运行"。
- 兼容声明覆盖 Win7 / 8 / 8.1 / 10 / 11。
- 高 DPI：`dpiAware = true/pm`、`dpiAwareness = permonitorv2,permonitor` —— 多显示器不同缩放比例下不糊。
- 依赖 `Microsoft.Windows.Common-Controls 6.0.0.0`。

### 6.5 版本元数据 `build/windows/info.json`

`file_version = 1.0.0.0`、`ProductName = GopherPurge`、`FileDescription = "GopherPurge - Windows 内存净化工具"`、`LegalCopyright = "Copyright © 2026 GopherPurge"`。任务管理器 / 文件属性里显示的就是这份元数据。---

## 7. 前端界面

前端位于 `frontend/dist/`，是**原生 HTML / CSS / Vanilla JS**，零构建依赖（无 npm、无打包器、无框架）。

### 7.1 窗口

- 固定 `388×624`、无边框、禁用缩放、暗黑背景（`#0b0f17`）。
- 标题栏承载窗口控制：置顶（Pin）、最小化、关闭。

### 7.2 交互约束

- **3 秒防连点冷却条**：前端层的第一道闸，与后端 `releaseMu.TryLock()` 构成双保险。
- 后端兜底文案：`"正在清理中，请稍候"`。

### 7.3 事件协议

| 方向 | 通道 | 载荷 |
|---|---|---|
| 后端 → 前端 | `memory:update` 事件 | `Info` 结构 |
| 前端 → 后端 | `GetMemoryInfo` 绑定 | 返回 `Info` |
| 前端 → 后端 | `ReleaseMemory(mode)` 绑定 | 返回 `ReleaseResult` |
| 前端 → 后端 | `ToggleAlwaysOnTop` / `MinimizeWindow` / `CloseApp` | 窗口控制 |

---

## 8. 构建与运行

### 8.1 环境要求

| 依赖 | 要求 |
|---|---|
| 操作系统 | Windows 10 / 11（需系统内置 Microsoft Edge WebView2 Runtime） |
| Go | `1.20+` |
| Wails CLI | `v2.7+` |
| 依赖 | `golang.org/x/sys`（Windows 系统调用） |

安装 Wails CLI：

```bash
go install github.com/wailsapp/wails/v2/cmd/wails/v2/cmd/wails@latest
```

### 8.2 运行测试

```bash
go test -v ./...
```

### 8.3 编译单文件 `.exe`

```bash
wails build -clean -ldflags "-s -w"
```

- 产物：`build/bin/GopherPurge.exe`
- `-s -w` 去掉符号表与 DWARF 调试信息，减小体积。
- 单文件、绿色免安装、不依赖外部 DLL，双击运行即弹 UAC。

### 8.4 目录结构

```text
GopherPurge/
├── main.go                           # Wails v2 应用入口与窗口配置
├── app.go                            # 后端绑定方法与 1s 内存事件推送
├── internal/memory/
│   ├── types.go                      # 数据结构、模式归一化与进程树排除逻辑
│   ├── memory_windows.go             # Windows 底层内存查询与工作集/缓存释放实现
│   └── memory_test.go                # 单元测试
├── frontend/dist/                    # 原生暗黑界面（零构建依赖）
│   ├── index.html
│   ├── styles.css
│   └── app.js
├── build/
│   ├── appicon.png                   # 应用图标源文件
│   └── windows/
│       ├── wails.exe.manifest        # UAC requireAdministrator 与 DPI 清单
│       └── info.json                 # Windows 可执行文件版本元数据
├── wails.json                        # Wails v2 打包配置
├── go.mod / go.sum
└── .gitignore
```

### 8.5 获取发布产物

v1.0.0 已发布的 Windows 构建可从 GitHub Release 下载：
`https://github.com/tiny999-web/GopherPurge/releases/tag/v1.0.0`

---

## 9. FAQ 与已知行为

### Q1：点了「轻度修剪」，任务管理器"使用中"数字几乎没变？

**这是预期行为，不是 bug。** Windows 在进程工作集被修剪后，会把部分内存页转入 **Standby（备用）缓存**。因此轻度修剪模式下任务管理器的"使用中"数值下降可能不明显，但界面上的工作集修剪量与系统缓存变化会如实反映。如需彻底回收备用缓存，请使用默认的「深度净化」。

### Q2：「深度净化」会强制刷盘、造成磁盘卡顿吗？

不会。实现**刻意跳过** `MemoryFlushModifiedList`（强制刷盘），只做 Standby 列表回收与文件缓存修剪，在显著回收内存的同时尽量避免磁盘 I/O 尖峰。

### Q3：为什么没有"自动定时清理"？

**刻意不提供。** 高频自动清理会让系统反复触发页面文件交换，反而导致卡顿。工具设计为**仅手动按需触发**，并内置 3 秒冷却（前端冷却条 + 后端 `TryLock` 双保险）。

### Q4：清理期间界面会不会卡死？

不会。`collectExcludedPIDs` 会把自身 PID 与其全部后代（含 `msedgewebview2` 宿主/渲染子进程）加入排除集，永不修剪，界面在清理期间保持流畅。

### Q5：未开启管理员权限时能用吗？

监控功能仍可用（特权启用失败被优雅忽略），但 Standby 列表回收、部分工作集修剪会降级，结果中会在 `Warnings` 里说明"需要管理员权限"。推荐直接双击带 UAC 的 `.exe` 运行以获得完整能力。

### Q6：`CachedBytes` 有时和任务管理器的"缓存"不一致？

正常。本工具的缓存口径优先取 **Standby 列表页数合计**（`CacheSource = "standby"`），这是比任务管理器"缓存"更贴近"可快速回收"的口径；`NtQuerySystemInformation` 不可用时才回退到 `K32GetPerformanceInfo` 的 `SystemCache`（此时 `CacheSource = "system_cache"`）。界面标注了来源，便于区分。

---

## 10. 设计取舍与后续版本

### 10.1 明确的取舍

| 取舍 | 理由 |
|---|---|
| 手动触发，不做高频自动清理 | 避免频繁页面文件交换导致系统卡顿 |
| 不强制刷盘 | 避免磁盘 I/O 尖峰，牺牲少量"脏页"回收换取流畅度 |
| 缓存口径优先取 Standby | 更贴近真实可回收量，且如实标注来源 |
| 自身与 WebView2 子树永不修剪 | 保证清理期间界面不卡死 |
| 特权缺失优雅降级而非报错 | 监控功能始终可用，清理能力按需降级 |
| 前端零构建依赖 | 保持项目极简、构建链路短 |

### 10.2 v1.0.1 计划

- **发布页 README 补充**：在 Release 页 README 中追加 Wiki 链接与更完整的下载说明（当前 Release README 已包含功能特性与构建说明，v1.0.1 将补充本文档入口）。
- **CI 自动化**：在 GitHub Actions 中添加 Windows 构建与 `go test ./...` 校验，减少手工发布环节。
- **缓存口径可视化**：在 UI 中显式展示 `CacheSource`，让用户清楚当前数据来自 Standby 还是 SystemCache。
- **释放前/后对比图**：在界面中加入更直观的内存变化可视化。

### 10.3 文档与代码的对应关系

本文档每一条技术描述均来自以下源码位置，便于交叉核对：

| 文档章节 | 源码位置 |
|---|---|
| 系统架构 | `main.go`、`app.go` |
| 内存监控 | `memory_windows.go` → `GetMemoryInfo`、`queryCachedBytes` |
| 释放流程 | `memory_windows.go` → `Release`、`trimAllProcessWorkingSets`、`purgeStandbyList` |
| 进程排除 | `types.go` → `collectExcludedPIDs`；`memory_test.go` |
| 权限模型 | `memory_windows.go` → `InitPrivileges`、`IsAdmin` |
| UAC / DPI | `build/windows/wails.exe.manifest` |
| 版本元数据 | `build/windows/info.json` |

---

## 附录 A · 术语表

| 术语 | 全称 / 含义 | 在本项目中的角色 |
|---|---|---|
| 工作集（Working Set） | 进程当前驻留在物理内存中的页集合 | `K32EmptyWorkingSet` 修剪的目标，修剪后页面转入备用列表 |
| Standby（备用）列表 | 已被换出但内容仍有效、可快速复用的物理页 | 深度净化通过 `MemoryPurgeStandbyList` 回收的核心对象 |
| 系统文件缓存（System File Cache） | 操作系统为文件 I/O 缓存的物理页 | `SetSystemFileCacheSize` 修剪的对象 |
| Modified List（已修改列表） | 内容已修改、尚未写回磁盘的页 | 刻意**不**触碰，避免强制刷盘 |
| NTSTATUS | Windows 内核调用的 32 位返回状态码 | `NtQuerySystemInformation` / `NtSetSystemInformation` 的返回值，`>= 0` 视为成功 |
| UAC | 用户账户控制 | 通过清单 `requireAdministrator` 在启动时提权 |
| WebView2 | Microsoft Edge WebView2 运行时 | Wails 前端渲染宿主，其子进程被加入排除集 |

---

## 附录 B · 核心 Windows API 速查

| API | 所属模块 | 用途 | 调用位置 |
|---|---|---|---|
| `GlobalMemoryStatusEx` | kernel32 | 读取物理内存总量 / 可用量 | `GetMemoryInfo` |
| `K32GetPerformanceInfo` | kernel32 | 读取页大小与 `SystemCache`，作为缓存回退口径 | `queryCachedBytes` |
| `NtQuerySystemInformation(SystemMemoryListInformation)` | ntdll | 读取按优先级分桶的 Standby 页数 | `queryCachedBytes` |
| `NtSetSystemInformation(SystemMemoryListInformation, MemoryPurgeStandbyList)` | ntdll | 触发 Standby 列表回收 | `purgeStandbyList` |
| `K32EmptyWorkingSet` | kernel32 | 修剪单个进程工作集 | `trimAllProcessWorkingSets` |
| `K32GetProcessMemoryInfo` | kernel32 | 读取进程 `WorkingSetSize`，用于差值统计 | `readWorkingSet` |
| `SetSystemFileCacheSize` | kernel32 | 修剪系统文件缓存 | `flushSystemFileCache` |
| `CreateToolhelp32Snapshot` / `Process32First` / `Process32Next` | kernel32 | 枚举进程表，构建父子关系 | `trimAllProcessWorkingSets` |
| `OpenProcess` / `CloseHandle` | kernel32 | 打开 / 关闭进程句柄 | `trimAllProcessWorkingSets` |
| `GetCurrentProcessToken().IsElevated()` | x/sys/windows | 判断当前进程是否已提权 | `IsAdmin` |

> 说明：`SystemMemoryListInformation`（信息类 `80`）在查询与设置两侧复用同一常量，区别仅在调用的是 `NtQuerySystemInformation` 还是 `NtSetSystemInformation`，以及设置侧传入的命令字 `memoryPurgeStandbyList = 4`。

---

## 附录 C · 数据结构字段参考

### `Info`（每秒推送到前端）

| 字段 | 类型 | 含义 |
|---|---|---|
| `TotalBytes` | `uint64` | 物理内存总量 |
| `UsedBytes` | `uint64` | 已用物理内存（`TotalPhys - AvailPhys`） |
| `AvailableBytes` | `uint64` | 可用物理内存 |
| `CachedBytes` | `uint64` | 缓存字节数（口径见 `CacheSource`） |
| `CacheSource` | `string` | `"standby"` 或 `"system_cache"` |
| `UsedPercent` | `float64` | 占用率，保留 1 位小数 |
| `IsAdmin` | `bool` | 当前是否已提权 |
| `Timestamp` | `time.Time` | 采样时间 |

### `ReleaseResult`（释放操作返回值）

| 字段 | 含义 |
|---|---|
| `Mode` | 本次执行的模式（`light` / `deep`） |
| `PhysicalFreedBytes` | 可用内存增量 |
| `CacheFreedBytes` | 缓存减量 |
| `WorkingSetTrimmedBytes` | 各进程工作集修剪量之和 |
| `ProcessedCount` / `SkippedCount` | 成功处理 / 跳过的进程数 |
| `StandbyPurged` | Standby 列表是否成功回收 |
| `FileCacheFlushed` | 系统文件缓存是否成功修剪 |
| `DurationMs` | 整段耗时（毫秒） |
| `Before` / `After` | 释放前后的 `Info` 快照 |
| `CompletedAt` | 完成时间 |
| `Warnings` | 降级 / 失败说明（`omitempty`） |

---

## 附录 D · 错误与告警文案对照

| 场景 | 用户可见文案 | 内部处理 |
|---|---|---|
| 重复点击释放 | “正在清理中，请稍候” | 后端 `releaseMu.TryLock()` 失败直接返回 |
| Standby 回收失败 | “清理 Standby 缓存需要管理员权限” | 写入 `Warnings`，`StandbyPurged` 保持 `false` |
| 进程枚举部分异常 | “进程枚举部分异常: %v” | 写入 `Warnings`，整体流程不中断 |
| 进程句柄打不开 | 无文案 | 该进程 `skipped++` |
| 内存状态查询失败 | “GlobalMemoryStatusEx failed: %w” | `GetMemoryInfo` 返回错误，ticker 协程 `continue` |

---

## 附录 E · 单元测试覆盖点

`internal/memory/memory_test.go` 重点覆盖以下纯逻辑，便于在无 Windows 环境下回归：

- **模式归一化 `NormalizeMode`**：空串、大小写混写、非法值均回退到 `deep`；`"light"` 正确保留。
- **进程排除 `collectExcludedPIDs`**：
  - 内核伪进程 `0`、`4` 必须被排除；
  - 自身 PID 及其全部后代必须被排除；
  - 无关进程（如 `400`）不得被排除；
  - 自指边（`500: 500`）不得引发死循环。
- **安全减法 `safeSub`**：`a > b` 才相减，否则返回 `0`，杜绝 `uint64` 下溢。

运行方式：

```bash
go test -v ./...
```

---

## 附录 F · 版本历史

| 版本 | 日期 | 主要内容 |
|---|---|---|
| v1.0.0 | 2026-12-03 | 首个发布版本：实时监控、双模式释放、暗黑 UI、UAC 一键提权、单文件绿色构建 |

后续版本规划见 [10.2 v1.0.1 计划](#102-v101-计划)。本文档随代码演进同步更新，所有描述均以仓库源码为准。
