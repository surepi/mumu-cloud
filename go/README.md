# Go 开发与发布

[文档首页](../README.md) · [Windows Agent 安装与运维](../docs/Windows-Agent.md) · [实例池、租约与月卡](../docs/实例池与租约设计.md)

以下命令从**仓库根目录**执行。使用 Go 1.24 或更高版本及 PostgreSQL 16。主控在 Linux 上运行，Agent 在运行 MuMu 的 Windows 用户会话中运行。

## 编译

```sh
go -C go run ./cmd/mumu-build
```

默认输出 `go/bin/build/mumu-cloud-linux-amd64` 和 `go/bin/build/mumu-agent-windows-amd64.exe`。按需只构建一个目标，或用绝对路径指定产物目录。

```sh
go -C go run ./cmd/mumu-build server
go -C go run ./cmd/mumu-build -out /tmp/mumu-build agent
```

[构建工具](./cmd/mumu-build/main.go) 输出可执行文件。网页、Windows 安装脚本、scrcpy 文件和主机配置需分别准备。其他开发平台可用 `go -C go build -o bin/mumu-cloud ./cmd/mumu-cloud` 构建本机主控，运行时将下方命令中的程序路径换成 `go/bin/mumu-cloud`。

## 本机启动

先在 [web 目录](../web/README.md) 执行 `npm ci` 和 `npm run build`。原版静态界面仍可通过 `--web-root mumu_cloud/static` 单独运行。

1. 准备独立的开发数据库。通过 shell 或受保护的环境文件提供 `MUMU_DATABASE_URL`，数据库角色需要有权在应用 schema 内建表和迁移。含凭据的文件权限建议为 `0600`。
2. 在 Linux amd64 上完成默认构建后，执行下方命令。首次创建管理员时，将 12 至 256 个字符的密码写入仅当前用户可读的文件，用环境变量 `ADMIN_PASSWORD_FILE` 指向该文件。已有账号可跳过创建命令。
3. 打开 `http://127.0.0.1:8001/` 登录。若从其他目录启动，给 `--web-root` 传入绝对路径。

```sh
go/bin/build/mumu-cloud-linux-amd64 migrate
go/bin/build/mumu-cloud-linux-amd64 create-admin --username admin --password-file "${ADMIN_PASSWORD_FILE:?请提供密码文件路径}"
go/bin/build/mumu-cloud-linux-amd64 serve --listen 127.0.0.1:8001 --insecure-local --web-root web/dist
```

`serve` 启动时也会应用 [数据库迁移](./internal/store/)。`--insecure-local` 仅供回环地址上的 HTTP 调试使用。[systemd 示例](./deploy/mumu-cloud-go.service) 包含该参数，且使用 `go/bin/mumu-cloud` 作为部署路径。用于 HTTPS 主站时去掉该参数，并核对实际二进制路径、工作目录和服务账号。

## 测试与验收

将 `MUMU_TEST_DATABASE_URL` 指向允许创建和删除独立 schema 的隔离测试库。未设置时相关数据库测试会跳过。竞争检测需要支持的平台和 C 编译器。

```sh
go -C go vet ./...
go -C go test -race -count=1 ./...
```

在测试环境验证三种角色、双窗口共享视频、到期断流、并发发租和订单重复确认。实机重建只使用允许替换的专用实例。整机电源与唤醒在没有生效租约的测试主机上验收。

## 主控部署与迁移

| 配置 | 用途 |
| --- | --- |
| `MUMU_DATABASE_URL` | PostgreSQL 连接配置 |
| `MUMU_AGENT_RELEASE_DIR` | 签名清单和版本化 EXE 所在的绝对路径 |
| `MUMU_WAKE_TARGETS` | 可选，按主机 ID 配置网络唤醒目标 |
| `--web-root` | 与主控配套的网页文件，新构建使用 `web/dist`，已部署主站可将产物发布到现有静态根目录 |

当前部署记录为 `10.0.8.9`，服务名为 `mumu-cloud-go.service`。主站使用域名 `kldlz.surepi.cn` 的 443 端口。反向代理需保留网页、`/api/v1/` 和 `/agent/v1/`，并支持视频路径的 WebSocket 升级。

迁移控制中心时，先备份并试恢复 PostgreSQL、主控配置、静态文件和签名发布目录。核对目标机上的 TLS、反向代理和版本，安排切换窗口，避免两个主控同时处理写入、租约和任务。同步最终数据后切换 DNS，核验主机心跳、租约、预览与更新清单。保留旧机及备份，回退前核对切换后新增的订单和租约。保持域名、主机令牌及绑定不变时，Agent 可沿用原配置。

## 发布 Windows Agent 更新

1. 在 [Agent 版本常量](./internal/collector/runner.go) 中设置递增版本，重新编译。核对 EXE 的 `--version` 与发布版本一致。先确保主控兼容新旧心跳。
2. 在持有签名私钥的机器上使用 Python 3 和 OpenSSL。将下方环境变量分别指向版本号、私钥文件和暂存目录。私钥须与 [安装包公钥](./deploy/agent-update-key.xml) 匹配，私钥保留在签发机。

```sh
python3 go/deploy/sign-agent-release.py \
  --version "${AGENT_VERSION:?例如 go-0.7.1}" \
  --binary go/bin/build/mumu-agent-windows-amd64.exe \
  --key "${SIGNING_KEY:?请提供私钥路径}" \
  --output "${RELEASE_STAGE:?请提供暂存目录}"
```

3. 将生成的版本化 EXE 放入主控发布目录，再原子替换 `release.json`。同一个版本号只对应一个二进制。首次安装用的 ZIP 需要单独更新。
4. 在管理页核对主机当前版本、最新版本和最近心跳。安装失败或回退时查看 [Windows 更新日志与故障排查](../docs/Windows-Agent.md)。

旧系统的一次性迁移步骤见 [SQLite 导入记录](../docs/history/Go与PostgreSQL迁移设计.md)。日常发布无需执行快照导入。
