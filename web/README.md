# MuMu 云管平台前端

[项目首页](../README.md) · [迁移计划和验收范围](../docs/前端开发计划.md) · [Go 主控](../go/README.md)

Vue 3、TypeScript、Vite、Vue Router、Pinia。主机资源使用 Element Plus 的进度条，租户界面使用 Tailwind 布局工具和共享样式。采用 Hash 路由，权限由 Go 主控校验。

## 开发与构建

以下命令在 `web/` 运行。已验证 Node.js 24 与 npm 11。

```sh
npm ci
npm run dev
```

开发服务器入口为终端显示的地址加 `/assets/`。仅将 `/api/v1/` 和预览 WebSocket 转发给本机 `127.0.0.1:8001` 的测试主控。请勿指向生产数据库。

```sh
npm run typecheck
npm test
npm run build
```

从仓库根目录启动 Go 时传入 `--web-root web/dist`。入口为 `dist/index.html`，分包位于 `dist/chunks/`，浏览器请求 `/assets/chunks/` 时 Go 会剥离 `/assets/` 前缀。构建产物和依赖目录均不提交。

## 端到端测试

使用单独的 PostgreSQL 测试库和 Go 主控。脚本会在测试库中创建主机、租户、观看者、实例、月卡和订单，请勿连接正式库。测试使用 Playwright Chromium 和带 libx264 编码器的 FFmpeg。可通过 `CHROME_PATH` 指定已安装的 Chromium，否则先执行 `npx playwright install chromium`。

1. 从仓库根目录编译主控，用测试库的 `MUMU_DATABASE_URL` 和仅用于测试的密码文件创建 `webtester` 管理员。
2. 启动 `go/bin/build/mumu-cloud-linux-amd64 serve --listen 127.0.0.1:18761 --insecure-local --web-root web/dist`。
3. 在 `web/` 设置 `TEST_ADMIN_PASSWORD`，如使用其他测试管理员再设置 `TEST_ADMIN_NAME`，运行 `npm run test:e2e`。

测试通过模拟 Agent 与 FFmpeg 生成 H.264 视频，覆盖三角色、双窗口共享、操控和剪贴板权限、会话下线、月卡开通至换机回收及到期撤权。另用 100 台模拟设备覆盖移动端分页和跨主机筛选。截图位于 `test-results/`，仅用于本地检查。测试会为隔离浏览器上下文授予剪贴板权限并写入测试文本，请使用独立无头浏览器。每轮使用新的隔离库，测试结束后由启动测试环境的脚本或操作者销毁。

## 入口与发布

| 角色 | 路由 |
| --- | --- |
| 管理员 | `/#/admin/hosts`、`/#/admin/instances`、`/#/admin/rentals`、`/#/admin/billing`、`/#/admin/users`、`/#/admin/audit` |
| 租户 | `/#/phones`、`/#/orders` |
| 观看者 | `/#/watch` |

现有主站可继续使用原静态根目录。备份旧入口及资源，先将本次产物的 `chunks/` 增量复制到静态根目录，检查 443 返回内容，再通过同一文件系统上的原子重命名切换 `index.html`。旧资源保留给尚未刷新的浏览器。回退时只需恢复备份入口并刷新页面。不要将前端源码、配置或凭据放入静态目录。

仓库的 `mumu_cloud/static` 仍保留原版供回退。发布后端时保持线上网页目录独立，避免把原版入口覆盖到新站。
