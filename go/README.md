# MuMu 云管平台 Go 版

Go 版的服务端使用 PostgreSQL，继续使用项目里的浏览器界面。Linux 采集端通过 Windows 已开放的远程 ADB 转发按需截图。[迁移设计](../Go与PostgreSQL迁移设计.md)

## 编译

在项目的 `go` 目录使用 Go 1.24 或更新版本。

```sh
mkdir -p bin
go build -trimpath -o bin/mumu-cloud ./cmd/mumu-cloud
go build -trimpath -o bin/mumu-agent ./cmd/mumu-agent
```

## PostgreSQL 和旧数据

为候选服务准备独立的 PostgreSQL 16 数据库。通过权限为 `0600` 的环境文件设置 `MUMU_DATABASE_URL`。数据库角色应能在应用使用的 schema 创建和管理表。以下命令从项目根目录执行，环境变量由当前 shell 或服务管理器提供。

```sh
go/bin/mumu-cloud migrate
python3 archive/python-legacy-2026-12-12/scripts/export-sqlite.py /var/lib/mumu-cloud/mumu.sqlite3 /secure/path/mumu.snapshot.json
go/bin/mumu-cloud import-snapshot --snapshot /secure/path/mumu.snapshot.json
go/bin/mumu-cloud serve --listen 127.0.0.1:8001 --insecure-local --web-root mumu_cloud/static
```

快照需要保护，因为包含密码哈希与主机令牌摘要。导入目标需是已迁移 schema 的空业务库。导入后沿用账号密码，用户重新登录，实例状态由采集端心跳恢复。新建库也可以通过 `create-admin --username <账号> --password-file <受保护的文件>` 初始化管理员。

## 采集端

Go 二进制兼容项目已有的 JSON 配置。并行验收时先复制配置到受保护的新文件，把云端地址指向 Go 服务。Linux 远程 ADB 使用独立服务账户，账户主目录需要可写，以便 ADB 保存认证文件。云端和采集端同时运行时分别管理自己的状态目录。

```sh
go/bin/mumu-agent --config /etc/mumu-cloud-go/remote-adb.json --discover
go/bin/mumu-agent --config /etc/mumu-cloud-go/remote-adb.json
```

## Windows 按需视频

Windows Agent 使用 MuMu 本机 ADB 和 scrcpy 采集 H.264。Agent 与浏览器分别通过同一站点的 HTTPS/WSS 接入 Go 服务。云端沿用预览和租约权限，在内存中汇合观众并转发视频。一台实例同时有多名观众时只启动一路抓取。已有 Linux 远程 ADB 主机继续使用现有预览接口。

在有 Go 工具链的机器编译 Windows Agent，并同时编译新版本 Go 服务。Web 根目录使用配套的静态文件。

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -o bin/mumu-agent-windows-amd64.exe ./cmd/mumu-agent
go build -buildvcs=false -trimpath -o bin/mumu-cloud-video-candidate ./cmd/mumu-cloud
```

把 `bin/mumu-agent-windows-amd64.exe` 和 `bin/scrcpy-server-v3.3.4` 放到 Windows 本机。服务端文件来自 scrcpy 官方发布，已核对发布页提供的 SHA-256。MuMu 安装路径以现场为准，ADB 使用该 MuMu 安装包自带的版本。[scrcpy v3.3.4](https://github.com/Genymobile/scrcpy/releases/tag/v3.3.4)

```json
{
  "mode": "local_mumu",
  "server_url": "https://kldlz.surepi.cn",
  "token": "从平台管理取得的测试主机令牌",
  "adb_path": "D:/MuMu/nx_main/adb.exe",
  "manager_path": "D:/MuMu/shell/MuMuManager.exe",
  "scrcpy_server": "D:/mumu-agent/scrcpy-server-v3.3.4",
  "adb_state_dir": "D:/mumu-agent/state",
  "max_parallel": 8,
  "local_instances": []
}
```

在 Windows 管理账号下运行以下检查。先使用独立的测试主机令牌和专用测试实例。正式切换采集端时使用同一主机令牌、逐个沿用已登记的本机 ID，并核对索引和创建时间。这样云端实例 ID、授权和租约可继续使用。同一主机令牌只交给一个运行中的采集端。

1. 用 `mumu-agent-windows-amd64.exe --config agent.json --discover` 获取实际实例索引和创建时间。将试点行登记到 `local_instances`，每项包含 `id`、`index`、`created_timestamp`，均为字符串。限制配置文件的 Windows ACL，只允许 Agent 运行账号读取。遇到重建实例先核对身份再重新绑定。
2. 用 `mumu-agent-windows-amd64.exe --config agent.json --check <索引>` 检查能否收到 H.264 配置和关键帧。
3. 用 `mumu-agent-windows-amd64.exe --config agent.json` 启动。使用最新版 Chrome 或 Edge 打开预览，验收两名观众共享一路视频、最后一名观众离开后停采、租约到期终止播放。Caddy 需要把两个视频路由随原有路径反向代理到新 Go 服务，连接使用标准 WebSocket Upgrade。

视频目标码率为每实例 2 Mbps，最长边 720 像素，最高 24 帧每秒。VPS 入口流量以不同实例的视频数计，出口以在线预览数计。实例空闲时，Go 不保留视频文件。

### 管理员控制 MuMu 实例电源

试点主控启动时应用 PostgreSQL 迁移 `003_power.sql`。在运行新版 Windows Agent 的专用测试主机上配置 `"power_control": true`，重启 Agent 后，管理员可在实例页对本机绑定的实例发起启动、关机和重启。默认关闭电源控制。

Agent 用本机 MuMuManager 复核索引和创建时间，再执行指定操作。启动确认 Android 已运行，关机确认 MuMu 进程已停止，重启确认进程更换或经过停机后重新启动。未收到确认时，后台显示「待核实」。管理员请求和任务结果写入审计。同一实例同一时间只处理一个电源任务，进程重启跳过旧会话排队的任务。

实机验收用专用实例依次测试启动、重启和关机，再启动并恢复实时预览。

### 在 MuMu 多开器显示租约到期时间

在新版 Agent 的本机配置里启用 `"sync_rental_names": true`。Agent 会按云端租约状态修改它已绑定的实例名称，例如 `MuMu安卓设备 【租约 view0 01-13 23:59 到期】`。时间按北京时间显示。续期后更新日期，到期后保留租户和时间并显示「已到期」，提前归还显示「待清理」，管理员确认回池后恢复原名。

功能默认关闭，可与手动电源管理分别启用。Agent 在改名前校验索引和创建时间，在改名后复核名称。租约标签留在 MuMu 多开器，云端实例列表继续显示基础名称。上线前用专用实例验收多开器刷新、关机状态改名，以及较长名称的显示。

### 自动停机、网页触控和主机运维

在独立试点主控完成 PostgreSQL 迁移后，按需要开启以下 Windows Agent 配置项。

| 配置 | 功能 |
| --- | --- |
| `"auto_discover": true` | 随心跳上报本机新增的 MuMu 实例，按索引和创建时间识别实例，并沿用原有的显式绑定。443 安装包已开启。 |
| `"power_control": true` | 管理员操作已绑定的单个 MuMu 实例。 |
| `"tenant_power": true` | 租户可启动和重启自己租用中的实例。依赖 `power_control`。 |
| `"auto_shutdown_on_expiry": true` | 实例到期后记录停机任务。Agent 离线时任务保留，重连领取前复核租约和实例绑定。依赖 `power_control`。 |
| `"input_control": true` | 租户或管理员可以在实时预览点击、滑动、发送文字以及使用 Android 返回和主页键。文字输入能力受 Android 键盘映射和应用输入框支持。 |
| `"monitor_host": true` | 上报 Windows CPU、内存和 MuMu 安装盘使用率，后台显示离线、发现失败和磁盘占用提示。 |
| `"templates": {"clean": "D:/templates/clean.mumudata"}` | 将经过现场审核的干净 MuMu 导出文件注册为模板。后台可创建或替换实例，新实例通过 Android 和 ADB 就绪检查后进入空闲池。替换时旧实例停机并标记退役，保留给运营核对。 |
| `"host_power_control": true` | 管理员提交 Windows 整机关机或重启。主机仍有生效租约时会拒绝请求。 |

在 Windows 用运行 MuMu 的同一账号双击 `install-agent.bat`。向导先扫描 MuMu 的安装位置和实例，首次确认接入编号后保存配置并启用后台任务。有效的原有绑定会按索引和创建时间沿用。升级解压时保留原有的 `agent.json`，可继续使用已填写的实例和权限配置。需要重新选安装位置或实例时双击 `configure-agent.bat`。

后台任务名为 `MuMu Cloud Agent`。任务直接运行 Agent，随该账号登录启动。Agent 异常退出后约一分钟重试，并每五分钟补查一次。日志在安装目录的 `logs\agent.stderr.log`，上一次运行的日志保存在同目录的 `agent.stderr.log.previous`。双击 `stop-agent.bat` 停止并禁用任务，双击 `start-agent.bat` 恢复任务和自启。

本机 ADB 服务不可用时，Agent 会尝试启动该服务，再使用 MuMuManager 上报的本机端口恢复连接。

Windows 安装包会登记每 15 分钟运行的更新任务。更新沿用主站 HTTPS 和主机令牌，验证签名与文件哈希。主站在该主机没有观看会话或运维任务时才允许替换程序，更新后未收到新进程心跳会回退。暂停 Agent 时同时停用更新任务。更新日志位于安装目录的 `logs\agent-update.log`。

主站通过 `MUMU_AGENT_RELEASE_DIR` 指定更新文件目录。使用 `deploy/sign-agent-release.py --version go-0.6.0 --binary <Windows-EXE> --key <签名私钥> --output <暂存目录>` 生成发布文件。将带版本号的 EXE 上传到该目录后，再原子替换 `release.json`。签名私钥留在签发机器，Windows 安装包携带公钥 `agent-update-key.xml`。

443 安装包已带主站 `agent.json`。完整解压后，用运行 MuMu 的 Windows 账号双击 `install-agent.bat`。新发现的实例在后台实例池显示为「待分配」。在主机列表开启「自动入池」后，该主机自动发现的实例在 ADB 就绪时进入空闲池。关闭开关后，已入池实例和租约继续沿用。

需要远程唤醒时，在主控环境变量 `MUMU_WAKE_TARGETS` 配置主机 ID 到 UDP 地址和网卡 MAC 的映射。示例 `{"<主机ID>":{"address":"10.0.8.255:9","mac":"02:00:00:00:00:01"}}`。真实地址以现场可达的网卡唤醒网络为准。硬件、Windows 关机状态和网络是否支持广播转发需要实机确认。

集中验收使用独立试点和专用实例。验证租户启动、网页触控、续期改名、到期断流和停机，再验证从干净模板回收并给新租户发租。另用没有生效租约的试点主机验证整机关机、重启、自动启动和网络唤醒。

## 并行验收

候选云端监听 `127.0.0.1:8001`。可以通过 SSH 转发访问 `http://127.0.0.1:18001`。

```sh
ssh -N -L 18001:127.0.0.1:8001 root@10.0.8.9
```

设置 `MUMU_TEST_DATABASE_URL` 指向隔离的 PostgreSQL 测试库，运行 `go test -race ./...`。测试会为其回归创建单独的 schema。正式切换使用新的备份和 PostgreSQL 数据库，并按迁移设计完成最终校验。

[候选云端 unit](./deploy/mumu-cloud-go.service) · [候选采集端 unit](./deploy/mumu-cloud-go-agent.service)


## 手动试租

管理员在「平台管理」创建一个「租户」账号，再在「实例池与租约」加入专用实例。新加入的实例处于待清理。完成现场清理后选择「确认清理并回池」，待实例可用后即可选出租户并填写到期时间。

管理员可以在出租中的实例旁选择「修改到期时间」，为生效租约延长或缩短期限。

租户在「我的租约」查看期限或主动归还，在实例列表打开预览。到期与归还会自动撤销访问并把实例转为待清理。管理员清理后再次确认回池。[状态和权限设计](../实例池与租约设计.md)
