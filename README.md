# MuMu 云管平台

通过浏览器观看和控制 Windows 主机上的 MuMu 实例，按账号授权或按租约分配云手机。[打开主站](https://kldlz.surepi.cn/)

## 按任务查找

| 我要做什么 | 阅读文档 |
| --- | --- |
| 查看功能进度、优先级和后续验收条件 | [平台开发计划](./docs/开发计划.md) |
| 编译主控和 Agent、初始化数据库、运行测试、发布签名更新 | [Go 开发与发布](./go/README.md) |
| 安装或升级 Agent、排查 5037 异常、配置电源与触控 | [Windows Agent 安装与运维](./docs/Windows-Agent.md) |
| 加入库存、发租、确认月卡收款、续费、配置模板回收 | [实例池、租约与月卡](./docs/实例池与租约设计.md) |
| 开发和发布 Vue 前端、查看验收范围 | [前端运行说明](./web/README.md) · [前端开发计划](./docs/前端开发计划.md) |

## 当前架构

- **主控**。Caddy 提供 HTTPS 和 WSS 入口。Go 处理登录、权限、租约、订单、任务和视频转发，PostgreSQL 保存业务数据。
- **Windows 主机**。Agent 主动连接主控，调用 MuMuManager、本机 ADB 和 scrcpy。观看同一实例的用户共享一路 H.264 视频，最后一名观众退出后停止采集。
- **浏览器**。[Vue 3 前端](./web/) 由 Go 提供静态资源，浏览器通过 WebCodecs 播放视频。[旧版静态界面](./mumu_cloud/static/) 保留供回退。
- **运营**。月卡由管理员核实到账后自动开通或续费。模板回收默认关闭，启用前需用专用实例完成实机验证。

## 历史资料

以下文档记录当时的设计和试验。部署、权限和租约操作以本页上方的现行说明为准。

- [项目立项书](./docs/history/项目立项书.md)
- [首版技术设计与 ADB 转发端口表](./docs/history/首版技术设计.md)
- [Go 与 PostgreSQL 迁移设计、旧 SQLite 导入及 Linux 采集命令](./docs/history/Go与PostgreSQL迁移设计.md)
- [Windows Agent 初期功能规划](./docs/history/Windows%20Agent%20功能规划.md)

功能变更时同步更新现行说明。已结束的试点资料放入 `docs/history/`，保留当时的适用条件。仓库中不保存真实密码、主机令牌、签名私钥或含凭据的安装包。
