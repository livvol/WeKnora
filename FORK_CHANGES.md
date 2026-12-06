# 本仓库的客制化改动

本仓库是 [Tencent/WeKnora](https://github.com/Tencent/WeKnora) 的个人 fork：`livvol/WeKnora-win`。
目标只有一个，给 Windows 用户提供可以直接用的发行包（桌面安装版、桌面绿色版、Web CLI 版）。
上游 `release-lite.yml` 的 Windows 构建只有 `workflow_dispatch`，官方 NSIS 模板也只装 exe 和 license，
装完是白窗口，所以 fork 侧的改动集中在「让 Windows 上能装、能跑、能升级」。

上游基准：`main`（以仓库根 `VERSION` 为准）。同步方式见 README 的「Windows release (fork)」，脚本是 `scripts/sync-release.py`。

本文档记录所有偏离上游的改动，新增客制化提交时请同步追加一节。
提交号只用于定位，改动本身以代码为准。

## 速查

| 区域 | 主要文件 | 提交 |
| --- | --- | --- |
| 发布流水线 | `.github/workflows/release-windows.yml`、`.github/workflows/app.yml` | `70ee34eef` `650942a4f` |
| 同步发版脚本 | `scripts/sync-release.py`、`scripts/test_sync_release.py` | `37fc925fe` `bc36bed60` `d591df490` `650942a4f` |
| Windows 目录约定 | `cmd/desktop/desktop_layout.go`、`cmd/desktop/main.go` | `f9c66bbe1` `2bc7b45f9` `bb72fba98` |
| 安装器 | `cmd/desktop/build/windows/installer/project.nsi` | `f9c66bbe1` `5131d2744` `d94fe784d` |
| 应用内更新 | `cmd/desktop/update.go`、`cmd/desktop/update_installed_*.go` | `f9c66bbe1` `bb72fba98` `d94fe784d` `279aa829f` `650942a4f` `fe69eeed9` |
| 数据目录设置 | `cmd/desktop/desktop_datadir*.go`、`app.go`、`prefs*.go`、`frontend/src/views/settings/components/DataDirectorySetting.vue` | `4893f9120` `650942a4f` `fe69eeed9` |
| 文档与仓库杂项 | `README.md`、`README_CN.md`、`.gitignore`、`cmd/desktop/wails.json` | `cd711b146` `8d358bccb` `bb72fba98` |

## 1. 发布流水线

### 1.1 `.github/workflows/release-windows.yml`（新增，`70ee34eef`）

触发方式两种：推 `win-v*` tag，或在 Actions 页手动 run 并填入同一个 tag（同版本重发走这条，资产用 `--clobber` 覆盖）。

| job | runner | 产出 |
| --- | --- | --- |
| `meta` | ubuntu | 解析 tag 得到版本号，校验形如 `win-v0.9.1` |
| `desktop` | windows-latest | `..._setup.exe` + 桌面绿色版 zip |
| `cli` | windows-latest | Web CLI zip |
| `release` | ubuntu | 复核 6 个资产（内容 + sha256），再发布 |

与上游 `release-lite.yml` 的关键差异：

- 原生 Windows + CGO 构建（sqlite3、sqlite-vec、DuckDB），不能从 Linux 交叉编译。
- 用 `wails build` 时**不传** `-o`，让 wails 自己补 `.exe`（`66d666142`）。
- sqlite-vec 的 cgo 需要 `sqlite3.h`，仓库里没有，CI 把 `mattn/go-sqlite3` 的
  `sqlite3-binding.h` 复制成 `sqlite3.h` 并加 `-I`（`9c9389894`）。
- 构建时注入 `-X main.updateRepo=<owner>/<repo>`，否则应用内更新会去查上游 release。
- 发布前校验 `VERSION` 与 tag 一致且为纯数字 `x.y.z`（NSIS 的 `VIProductVersion` 要求）。
- 每个资产附一份 `<asset>.sha256`，供更新器在运行安装包前校验。
- Release notes 在该 workflow 里用 heredoc 生成，中文，含「下载哪个 / 安装版 / 绿色版 / Web CLI / 目录必须包含的文件 / 数据位置 / 已知限制」。

### 1.2 `.github/workflows/app.yml`（`650942a4f`）

- 触发路径增加 `scripts/sync-release.py`、`scripts/test_sync_release.py`、`cmd/desktop/build/windows/installer/project.nsi`。
- 新增步骤 `python3 scripts/test_sync_release.py`。

### 1.3 同步发版脚本

`scripts/sync-release.py`（Python，`d591df490` 取代了最初的 `sync-release.sh`）：

1. 前置检查：在 `main` 分支、工作区干净、有 `upstream` remote（没有就加）。
2. `git fetch upstream` + `git merge upstream/main`。有冲突就停下，人工解决并 commit 后重跑脚本。
3. 版本号：带参数就写 `VERSION`，不带就读现有 `VERSION`；必须是纯数字 `x.y.z`。
4. 同步 `cmd/desktop/wails.json` 的 `info.productVersion`（仅在不等时改写，保留原行尾）。
5. 有改动才提交 `chore: bump version to <ver>`（`bc36bed60` 修的就是这里：无改动时 `git commit` 返回非零被 `set -e` 当致命错误）。
6. 先 push `main`，再打 `win-v<ver>` tag 并 push，触发流水线。

`scripts/test_sync_release.py` 用 mock 覆盖失败路径（不执行真 git 命令）。

## 2. Windows 目录约定

| 内容 | 默认位置 |
| --- | --- |
| 程序目录 | `%LOCALAPPDATA%\Programs\WeKnora Lite`（安装时可改） |
| 数据库 | `%LOCALAPPDATA%\WeKnora Lite\data\weknora.db` |
| 上传文件 | `%USERPROFILE%\.weknora\data\files` |

改成自定义数据目录后，数据库和上传文件一起搬到 `<root>\weknora.db` 和 `<root>\files\`。

代码位置：

- `cmd/desktop/desktop_layout.go`（新增）：`desktopInstallDirName`、`windowsDesktopDataRoot()`
  （优先 `%LOCALAPPDATA%`，缺失时回落 `os.UserConfigDir`）、`desktopLocalFilesDir`、
  `resolveDesktopDataPath`。路径 helper 从 `main.go` 挪出来的原因：`bindings` 构建不包含 `main.go`。
- `cmd/desktop/main.go`：`configureDesktopStorage` 增加 Windows 分支（`configureWindowsDesktopStorage`）；
  `runtime` 改名 `goruntime` 以避开 `wailsRuntime` 之外的同名冲突（`2bc7b45f9`）；
  `migrateLegacyDesktopData` 在 `os.Rename` 跨卷失败时改为 copy 再删（`bb72fba98`）。

为什么数据库不放在程序目录：安装器免管理员，且卸载器 `RMDir /r $INSTDIR` 会连库一起删。
放在 `%LOCALAPPDATA%\WeKnora Lite` 这个同级目录，升级、重装、卸载都不会动数据。

## 3. 安装器（`project.nsi`）

- `!define REQUEST_EXECUTION_LEVEL "user"`：按用户安装，不弹 UAC，静默 `/S` 升级才有可能跑通。
- `InstallDir "$LOCALAPPDATA\Programs\WeKnora Lite"`，加 `InstallDirRegKey HKCU`，
  让用户的静默升级装回自己选过的目录（`d94fe784d`）。
- 额外安装运行资源：`web/`、`config/`、`migrations/sqlite/`、`.env`（来自 `.env.lite.example`）。
  缺任何一个都会白窗口或启动失败，上游模板只装 exe 和 license。
- `.env` 用 `SetOverwrite off` 写入，升级不覆盖用户已经改过的配置。
- 卸载信息写 HKCU（`5131d2744`）：wails 模板写 HKLM，免管理员安装时会被静默拒绝，
  结果是「设置 → 应用」里看不到卸载项。同时写 `Software\WeKnora Lite\InstallLocation`。
- 卸载删除 HKCU 的卸载键与 `InstallLocation`，但保留 `%LOCALAPPDATA%\WeKnora Lite` 下的数据。

## 4. 应用内更新（`cmd/desktop/update.go`）

| 改动 | 原因 |
| --- | --- |
| `updateRepo` 变量（构建时 `-X` 注入） | 上游 release 不挂安装包，fork 必须查自己的 release |
| `normalizeReleaseTag` | `win-v0.9.1` 归一成 `v0.9.1`，否则 `semver.IsValid` 不过，永远「已是最新」 |
| `findBestAsset` 先剔除 `*.sha256` | sidecar 名字里也有 `win`/`amd64`，会被当成待下载的二进制（`279aa829f`） |
| `findBestAsset` 在 Windows 上优先 `.exe` | 同名规则下 zip 不能响应 `/S`，装不上 |
| `releaseChecksum` + SHA-256 校验 | 执行安装包前校验，sidecar 缺失或读不出就拒绝安装 |
| 下载超时 15 分钟、上限 512MB | 原实现用 `http.Get` 无超时，可能挂死或写满临时盘 |
| 临时文件名带纳秒时间戳，失败时清理 | 避免捡到上次残留的文件，以及并发检查互相覆盖 |
| 更新 bat 增加 `errorlevel` 分支 | 静默安装失败时保留校验过的安装包并提示，不再静默失败 |
| `selfUpdateSupported` | 只给安装版静默自更新；绿色版改为打开 release 页面，避免在 `Programs` 里多装一份 |
| `applyUpdateAndRestart` 返回 bool | 让调用方只在成功交接后放弃清理临时文件 |

`selfUpdateSupported` 的判定（`update_installed_windows.go`）：程序目录里有 `uninstall.exe`，
且 HKCU `Software\WeKnora Lite\InstallLocation` 与当前 exe 目录指向同一个目录（`os.SameFile`），
且卸载项的 `UninstallString` 指向这个 `uninstall.exe`。只认路径不够，安装目录整个复制出来也能跑。

## 5. 数据目录设置（Settings → General → Data directory）

仅 Windows 显示（`desktopDataDirSupported()`），macOS 保持 Application Support 布局。

### 后端

- `cmd/desktop/desktop_datadir.go`：布局解析、目录校验、迁移拷贝、清单式清理。
  - 迁移在启动时、打开数据库之前执行，SQLite 不能在连接活跃时搬家。
  - 每个文件先写 `.wk-copy` 再校验（数据库比 SHA-256，上传目录比文件数与总字节），通过后 rename 就位。
  - 失败回滚本次写入的部分，继续用旧目录；目标目录已有 `weknora.db` 时直接接管，不覆盖。
  - 清理只删迁移清单里记录过的文件，绝不递归删除用户选的目录；活动库不在固定盘时不提供清理。
- `cmd/desktop/desktop_datadir_windows.go`：`GetDriveTypeW` 区分固定盘 / 可移动盘 / 网络盘。
- `cmd/desktop/prefs.go`：新增 `data_dir`、`active_db_path`、`active_db_dir`、`active_files_dir`、
  `legacy_data_dirs`、`legacy_data_files`、`legacy_data_bytes`、`data_dir_error`。
  `saveDesktopPrefs` 改为临时文件 + 原子替换（`prefs_replace_windows.go` 用 `MoveFileEx`）。
- `cmd/desktop/app.go`：对外暴露 `GetDesktopDataDirState`、`HasDesktopDataDirExistingLibrary`、
  `SetDesktopDataDir`、`PickDesktopDataDir`、`CleanDesktopLegacyData`；目录选择器抽成 `pickDirectory`。

### 前端

- `frontend/src/views/settings/components/DataDirectorySetting.vue`：展示当前库路径、新目录、默认目录、
  待重启提示、迁移后旧数据清理入口。目录校验失败时 Go 侧返回的是错误码
  （`required`、`networkShare`、`programDir` 等），组件把它映射成 `settings.dataDirectory.errors.<code>`，
  映射不到时原样显示详情（迁移类错误走这条）。
- `frontend/src/views/settings/GeneralSettings.vue`：在 Lite 模式下挂载。
- 6 个语言的 `settings.ts` 增加 `settings.dataDirectory.*`，含 `errors` 一组错误码文案。
  这些键是运行时拼出来的，所以 `frontend/src/i18n/localeKeyAudit.ts` 的 `EXTRA_PREFIXES`
  里登记了 `settings.dataDirectory.errors.`，否则剪枝会删掉它们；`localeKeyAudit.test.ts` 有对应断言。
- `frontend/src/wailsjs/go/main/{App.d.ts,App.js,models.ts}` 为 wails 生成的绑定，重新生成时不要手改。

## 6. 文档与仓库杂项

- `README.md` / `README_CN.md`：顶部 fork 说明 + 「Windows 发版（fork）」章节（`8d358bccb`）。
- `.gitignore`：放行 `.env.lite.example`（`cd711b146`）。
- `cmd/desktop/wails.json`：`productVersion` 由发版脚本维护，等于 `VERSION`。

## 7. 合并上游时的冲突热点

| 文件 | 为什么容易冲突 | 处理建议 |
| --- | --- | --- |
| `cmd/desktop/build/windows/installer/project.nsi` | 整个 `Section` 段落被改写，上游模板一升级就冲突 | 保留 fork 的 user 级安装 + 运行资源，逐段对照上游新增内容 |
| `cmd/desktop/main.go` | `configureDesktopStorage` 加了 Windows 分支 | 保留 Windows 分支，macOS 部分跟随上游 |
| `cmd/desktop/update.go` | 上游也有自更新逻辑 | 保留校验、sidecar 过滤、安装版判定，其余跟随上游 |
| `cmd/desktop/prefs.go` | 新增字段 + 原子写 | 字段只增不改，写入逻辑保留 fork 版本 |
| `frontend/src/i18n/locales/*/settings.ts` | 上游会在同一对象里加键 | 只保留 `dataDirectory` 段，其余按上游 |
| `cmd/desktop/prefs_test.go`、`cmd/desktop/desktop_env_test.go` | 上游测试按 macOS 写死路径，fork 改成跨平台 | 保留「宿主绝对路径」与两处 macOS 专用跳过 |
| `.github/workflows/app.yml` | 触发路径与步骤列表 | 把 fork 增量重新加到上游列表里 |

`desktop_datadir*.go`、`desktop_layout.go`、`sync-release.py`、`release-windows.yml` 是新增文件，正常不会冲突。

## 8. 发版后回归清单

- [ ] 四个 job 全绿，Release 里 6 个资产齐全（setup.exe、桌面 zip、CLI zip，各带 `.sha256`）。
- [ ] 安装 setup.exe 不弹 UAC，装到 `%LOCALAPPDATA%\Programs\WeKnora Lite`，快捷方式建好。
- [ ] 首次启动出界面（不是白窗口），About 版本号等于 `VERSION`，`%LOCALAPPDATA%\WeKnora Lite\data\weknora.db` 生成。
- [ ] 改过 `.env` 后覆盖安装，内容仍在。
- [ ] 「设置 → 应用」里能看到卸载项；卸载后数据目录保留。
- [ ] 设置里改数据目录到其他盘，重启后库和上传文件都在，页面出现旧数据清理入口，点击后旧目录被清空。
- [ ] 指向一个已有 `weknora.db` 的目录时，接管而不是覆盖。
- [ ] 绿色版解压即用，`Check for Updates...` 打开 release 页面而不是静默安装。

## 9. 已知限制

- 未做代码签名，SmartScreen 会拦，release notes 已说明。
- 只构建 Windows x64，ARM64 未出包。
- 绿色版不自动更新，设计如此。
- 卸载保留用户数据，要彻底清理需手动删 `%LOCALAPPDATA%\WeKnora Lite`。
- 改数据目录需要重启，不做运行时热搬。
- 数据目录设置只在 Windows 提供。
- 不自动跟进上游，同步和发版都由人触发。
