# MuMu 云管平台

当前版本运行 Go 服务、PostgreSQL 和云端 ADB 直采。部署机为 `10.0.8.9`，通过 HTTPS 访问看板。[打开看板](https://kldlz.surepi.cn/)

- [Go 版编译和运行说明](./go/README.md)
- [Go 与 PostgreSQL 迁移设计](./Go与PostgreSQL迁移设计.md)
- [实例池与租约设计](./实例池与租约设计.md)
- [首版技术设计与转发端口记录](./首版技术设计.md)
- [旧 Python 版归档说明](./archive/python-legacy-2026-12-12/归档说明.md)

看板共用的 HTML、CSS 和 JavaScript 位于 `mumu_cloud/static`，Go 服务从这个目录提供页面资源。
