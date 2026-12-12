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
