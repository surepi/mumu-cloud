# Windows Agent 安装与运维

[文档首页](../README.md) · [构建与签名](../go/README.md) · [租约与回收](./实例池与租约设计.md) · [MuMuManager 官方说明](https://mumu.163.com/help/20240807/40912_1170006.html)

## 安装与日常操作

1. 每台 Windows 主机在管理页独立登记。使用该主机专属安装包，完整解压到固定目录。部署机上的现有包为 `/etc/mumu-cloud-go/mumu-agent-windows-amd64.zip`，内含主机凭据，不能直接复制给另一台主机使用。
2. 确认 `agent.json` 中的 `server_url` 为主站 HTTPS 根地址，允许向站点发起 HTTPS 和 WSS 出站连接。无需对公网开放 5037 或模拟器 ADB 端口。
3. 用运行 MuMu 的 Windows 账号双击 `install-agent.bat`。向导先扫描 MuMu 的安装位置和实例，首次确认接入编号后保存配置并启用后台任务。有效的原有绑定会按索引和创建时间沿用。升级解压时保留原有的 `agent.json`，可继续使用已填写的实例和权限配置。需要重新选安装位置或实例时双击 `configure-agent.bat`。
4. 在主站「管理」核对主机在线、Agent 版本和实例列表。核对实例编号与创建时间，使用专用实例验证预览。发现实例与允许出租是两个独立步骤。

后台任务名为 `MuMu Cloud Agent`。任务直接运行 Agent，随该账号登录启动。Agent 异常退出后约一分钟重试，并每五分钟补查一次。日志在安装目录的 `logs\agent.stderr.log`，上一次运行的日志保存在同目录的 `agent.stderr.log.previous`。双击 `stop-agent.bat` 停止并禁用任务，双击 `start-agent.bat` 恢复任务和自启。

## 更新与回退

Windows 安装包会登记每 15 分钟运行的更新任务 `MuMu Cloud Agent Update`。更新沿用主站 HTTPS 和主机令牌，验证签名与文件哈希。主站在该主机没有观看会话或运维任务时才允许替换程序，更新后未收到新进程心跳会回退。暂停 Agent 时同时停用更新任务。更新日志位于安装目录的 `logs\agent-update.log`。

在「管理」的主机列表查看当前心跳版本、发布版本、最近一次版本变化和最近一次请求更新清单的时间。首次登记或没有历史记录时显示「—」。Windows Agent 0.7.1 起可点击「立即检查更新」，在下一次心跳时触发原有更新计划任务。每台主机每分钟最多请求一次，有人观看或存在运维任务时会推迟安装。更新期间查看「更新中」，结束后核对新版心跳。若未能启动任务、请求超时或回退，查看失败提示和 Windows 的 `logs\agent-update.log`。下载和签名校验阶段的本地错误可在该日志中查找。

自动更新替换 Agent 可执行文件。安装脚本、计划任务或公钥发生变化时，需单独核对已安装的文件和任务。发布步骤见 [Go 构建与签名](../go/README.md)。

## 故障排查

| 页面现象 | 优先检查 |
| --- | --- |
| 主机离线 | Windows 用户是否登录、计划任务、域名解析、HTTPS 证书、令牌和 Agent 日志 |
| 主机扫描失败 | MuMuManager 路径、运行账号和实例枚举结果 |
| 已关机或启动中 | 属于实例运行状态，等待 Android 启动后再验证 ADB |
| 主机 ADB 5037 异常 | 查看最近错误。多台同时异常时先查 Windows 本机 ADB 服务，0.7.1 起采用默认本机地址以便自动启动服务 |
| 单台实例 ADB 异常 | 核对该实例的进程、Android 状态和 MuMu 返回的本机端口 |
| 画面采集失败 | 查看 scrcpy 文件、视频编码和浏览器解码能力，重新打开预览验证恢复 |

管理页的「主机库存与回收」汇总可分配、出租中、待清理和故障数。故障数可以包含出租中的实例。展开记录可查最近错误及恢复时间。关机、启动中不计入故障。画面采集失败后，需成功预览才能确认恢复。Agent 0.7.0 开始区分主机 ADB 清单读取失败与单台设备未就绪。

## 功能开关

在 `agent.json` 中按主机配置，重启 Agent 生效。先在专用实例验收电源、触控和回收操作。

| 配置 | 功能 |
| --- | --- |
| `"auto_discover": true` | 随心跳上报本机新增的 MuMu 实例，按索引和创建时间识别实例，并沿用原有的显式绑定。 |
| `"power_control": true` | 管理员操作已绑定的单个 MuMu 实例。 |
| `"tenant_power": true` | 租户可启动和重启自己租用中的实例。依赖 `power_control`。 |
| `"auto_shutdown_on_expiry": true` | 实例到期后记录停机任务。Agent 离线时任务保留，重连领取前复核租约和实例绑定。依赖 `power_control`。 |
| `"input_control": true` | 租户或管理员可以在实时预览点击、滑动、发送文字以及使用 Android 返回和主页键。文字输入能力受 Android 键盘映射和应用输入框支持。 |
| `"monitor_host": true` | 上报 Windows CPU、内存和 MuMu 安装盘使用率，后台显示离线、发现失败和磁盘占用提示。 |
| `"templates": {"clean": "D:/templates/clean.mumudata"}` | 将经过现场审核的干净 MuMu 导出文件注册为模板。后台可创建或替换实例，新实例通过 Android 和 ADB 就绪检查后进入空闲池。替换时旧实例停机并标记退役，保留给运营核对。 |
| `"host_power_control": true` | 管理员提交 Windows 整机关机或重启。主机仍有生效租约时会拒绝请求。 |

Agent 用本机 MuMuManager 复核索引和创建时间，再执行指定操作。启动确认 Android 已运行，关机确认 MuMu 进程已停止，重启确认进程更换或经过停机后重新启动。未收到确认时，后台显示「待核实」。管理员请求和任务结果写入审计。同一实例同一时间只处理一个电源任务，进程重启跳过旧会话排队的任务。

若要同步名称，在本机配置里启用 `"sync_rental_names": true`。Agent 会按云端租约状态修改它已绑定的实例名称，例如 `MuMu安卓设备 【租约 demo 01-13 23:59 到期】`。时间按北京时间显示。续期后更新日期，到期后保留租户和时间并显示「已到期」，提前归还显示「待清理」，管理员确认回池后恢复原名。

需要远程唤醒时，在主控环境变量 `MUMU_WAKE_TARGETS` 配置主机 ID 到 UDP 地址和网卡 MAC 的映射。示例 `{"<主机ID>":{"address":"10.0.8.255:9","mac":"02:00:00:00:00:01"}}`。真实地址以现场可达的网卡唤醒网络为准。硬件、Windows 关机状态和网络是否支持广播转发需要实机确认。

## 手动配置与视频验收

从源码组装时，准备 `go/bin/build/mumu-agent-windows-amd64.exe` 和官方 `scrcpy-server-v3.3.4`，按发布页校验文件。MuMu 安装路径以现场为准，ADB 使用该 MuMu 安装包自带的版本。[scrcpy v3.3.4](https://github.com/Genymobile/scrcpy/releases/tag/v3.3.4)

```json
{
  "mode": "local_mumu",
  "server_url": "https://kldlz.surepi.cn",
  "token": "替换为此主机的独立令牌",
  "adb_path": "D:/MuMu/nx_main/adb.exe",
  "manager_path": "D:/MuMu/shell/MuMuManager.exe",
  "scrcpy_server": "D:/mumu-agent/scrcpy-server-v3.3.4",
  "adb_state_dir": "D:/mumu-agent/state",
  "max_parallel": 8,
  "local_instances": []
}
```

在运行 MuMu 的 Windows 账号下按需检查。手动前台运行前先停止同目录的后台任务，避免争用锁。先使用独立的测试主机令牌和专用测试实例。正式切换采集端时使用同一主机令牌、逐个沿用已登记的本机 ID，并核对索引和创建时间。这样云端实例 ID、授权和租约可继续使用。同一主机令牌只交给一个运行中的采集端。

1. 用 `mumu-agent-windows-amd64.exe --config agent.json --discover` 获取实际实例索引和创建时间。将试点行登记到 `local_instances`，每项包含 `id`、`index`、`created_timestamp`，均为字符串。限制配置文件的 Windows ACL，只允许 Agent 运行账号读取。遇到重建实例先核对身份再重新绑定。
2. 用 `mumu-agent-windows-amd64.exe --config agent.json --check <索引>` 检查能否收到 H.264 配置和关键帧。
3. 用 `mumu-agent-windows-amd64.exe --config agent.json` 启动。使用最新版 Chrome 或 Edge 打开预览，验收两名观众共享一路视频、最后一名观众离开后停采、租约到期终止播放。Caddy 需要把两个视频路由随原有路径反向代理到新 Go 服务，连接使用标准 WebSocket Upgrade。

视频目标码率为每实例 2 Mbps，最长边 720 像素，最高 24 帧每秒。VPS 入口流量以不同实例的视频数计，出口以在线预览数计。实例空闲时，Go 不保留视频文件。
