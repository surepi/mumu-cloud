# MuMu 云管平台

Windows 采集端通过本机 ADB 读取 MuMu 实例，再按观看需求上传最新截图。管理员在浏览器登记主机、创建观看账号和分配实例权限。首批 6 个实例只是试点，实例清单会随着 MuMu 多开数量变化。[首版技术设计](../../首版技术设计.md)

## 启动云端

使用 Python 3.11 或更新版本。在项目目录创建环境并初始化管理员。

```sh
python3 -m venv .venv
.venv/bin/python -m pip install -r requirements-cloud.txt
.venv/bin/python -m mumu_cloud create-admin admin
.venv/bin/python -m mumu_cloud serve --insecure-local
```

Linux 系统若没有 `venv` 模块的完整支持，先安装本发行版的 Python venv 软件包。本机联调时打开 `http://127.0.0.1:8000`。浏览器登录后进入「管理」，添加 Windows 主机并复制令牌，然后按需创建观看账号。Windows 主机上报后，在账号的「实例授权」里选择要分配的实例。

试点部署机为 `10.0.8.9`，从这台机联调 Windows 看板。正式试点启动时去掉 `--insecure-local`，保持应用监听回环地址，通过具有有效证书的 HTTPS 反代开放访问。Caddy 配置示例，域名替换为试点实际域名。

```caddyfile
mumu.example.com {
    request_body {
        max_size 2MB
    }
    reverse_proxy 127.0.0.1:8000
}
```

首版使用单应用进程管理内存中的观看会话和截图。运行时保持一个 worker。默认数据库为 `data/mumu.sqlite3`，可通过全局 `--db` 参数或 `MUMU_DB` 指定持久化路径。备份命令使用 SQLite 在线备份，完成后执行完整性检查。请将备份放在受访问控制的位置。

```sh
.venv/bin/python -m mumu_cloud backup /your-backup-directory/mumu.sqlite3
```

## 连接 Windows 采集端

将项目复制到 Windows，使用与 MuMu 安装和本机 ADB 有访问权限的账号运行。以下在 PowerShell 中执行。

```powershell
py -3 -m venv .venv
.venv\Scripts\python.exe -m pip install -r requirements-agent.txt
Copy-Item agent.example.json agent.json
```

编辑 `agent.json`，先填写实际安装目录中的 `adb.exe` 和 `MuMuManager.exe` 路径。需要在 JSON 里用双反斜杠。设置固定的 `installation_id`，它参与实例身份计算。正式接入时再填写云端 HTTPS 根地址和这台主机的接入令牌，并限制配置文件的 Windows ACL，仅运行账号可读。

先查看本机清单，再用 3 号实例做一次试截图。这两条命令可在云端服务启动前执行。

```powershell
.venv\Scripts\python.exe -m mumu_agent --config agent.json --discover
.venv\Scripts\python.exe -m mumu_agent --config agent.json --check 3
```

`--check 3` 只对 3 号实例截一帧，输出实例名称、ADB 序列号、JPEG 尺寸、大小和采集耗时。默认截图只在本机内存中处理。要核对画面，加上 `--output .\mumu-3.jpg` 保存一份，已有文件会保留。

自动发现依赖 `MuMuManager.exe info -v all` 返回实例索引、创建时间戳、启动状态及 ADB 端口。不同版本的安装路径或输出可能有差异。若自动发现不可用，可在配置里删去 `manager_path` 和 `installation_id`，用明确的本机序列号配置任意数量的实例。下面是按旧看板映射填写的 3 号实例示例。

```json
"instances": [
  {"id": "mumu-original-3", "index": "3", "name": "HONOR Magic5 Pro", "serial": "emulator-5560"}
]
```

示例序列号须替换为实际值。手工配置中，改名或更换端口时保留原 `id`。删除并重建实例后使用新的 `id`，再从后台分配授权。切换自动和手工发现会产生不同的实例 ID，需要在后台重新授权。

本机试截图通过后，填好 HTTPS 地址和令牌，再启动持续运行的采集端。

```powershell
.venv\Scripts\python.exe -m mumu_agent --config agent.json
```

采集端默认同时处理两路截图，可按压测调整 `max_parallel`。实例列表只上报状态，打开预览后才触发截图。不同窗口观看同一个实例时共享采集任务。

## 云端 ADB 直采

已验证远程 ADB 的实例可以由部署机采集。部署机使用独立的 ADB 服务，只连接服务配置里列出的端口。网页流程与 Windows 采集模式相同，观看者打开预览时才截图。这个模式的「主机在线」来自云端采集进程心跳，实例是否可用来自 Windows 上对应的 ADB 连接。

部署机需具备 Python 环境和 Google 官方 Linux ADB。参照配置示例，将服务端生成的主机令牌、已验证的 Windows 地址与实例转发端口填入受保护的配置文件。每个实例保留固定的 `id`，端口调整后仍使用原 ID。只把实际存在并已确认映射的实例写入配置。[远程采集配置示例](./remote-agent.example.json)

默认试点 unit 提供回环 HTTP 看板和常驻的云端采集进程。看板和采集端分别用 `mumu-cloud`、`mumu-adb` 运行。SQLite 位于 `/var/lib/mumu-cloud`，采集账户的主目录是 `/var/lib/mumu-adb`，ADB 在该目录保存认证文件。采集配置位于 `/etc/mumu-cloud/remote-adb.json`，由 root 管理，采集账户只读。更新实例清单后重启云端采集服务即可，已有观看授权按实例 ID 保留。[云端 unit](./deploy/mumu-cloud.service) · [采集端 unit](./deploy/mumu-cloud-remote-adb.service)

回环试点可通过 SSH 转发打开。命令执行后，在本机浏览器访问 `http://127.0.0.1:18000`。正式 HTTPS 入口按上文配置反代，并将 systemd 的云端启动命令改为常规 HTTPS 会话模式。

```sh
ssh -N -L 18000:127.0.0.1:8000 root@10.0.8.9
```

## 本地验收

```sh
.venv/bin/python -m pip install -r requirements-test.txt
.venv/bin/python -m unittest discover -s tests -v
```

模拟验收覆盖按需采集、重复查看同一路、图片鉴权和过期、新增第 7 个实例、多主机隔离、撤销权限和凭据，以及采集进程重启。采集端自检测试也覆盖指定实例、JPEG 输出和无效映射。实机验收从实例 3 开始，再验证六路预览和新增实例。运行参数与操作顺序见设计稿。
