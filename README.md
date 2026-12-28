# New API 后台服务

本分支提供基于 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 修改的 Go 后端源码，包含用户与渠道管理、模型转发、计费、上下文处理和团队协作接口。配套的上游代理服务见 [CPA 分支](https://github.com/pluscodex888/codex-plusplus-release/tree/cpa)。

这是 2026-12-28 整理的独立源码快照。公开版移除了部署配置、固定管理员密码和内置服务凭据，默认只监听本机。两个主题目录只提供后台入口页，完整管理界面、生产数据库、业务数据和内部运维脚本不随本分支分发。

## 构建与测试

需要 Git 和 Go 1.25.1 或更高版本。首次构建需要取得 `go.mod` 中的公共依赖。

```sh
git clone --single-branch --branch new-api https://github.com/pluscodex888/codex-plusplus-release.git new-api
cd new-api
go test -run '^TestPublic' ./internal/frontend ./pkg/errorregression
go build -o new-api .
```

Windows 下可将输出文件名改成 `new-api.exe`。运行时把 `static/default/index.html` 和 `static/classic/index.html` 保持在可执行文件旁边的对应目录。替换页面时请保留上游署名及源码链接。

## 本机初始化

1. 将 `.env.example` 复制为 `.env`。分别为 `SESSION_SECRET` 和 `CRYPTO_SECRET` 生成独立的随机值，建议每项使用 32 个随机字节的十六进制编码。妥善备份，加密密钥丢失可能导致已保存的配置无法解密。
2. 首次运行可以留空 `SQL_DSN` 使用本地 SQLite。多实例部署请使用持久数据库并统一配置会话密钥和加密密钥。按需配置 `REDIS_CONN_STRING`。
3. 在当前目录启动 `./new-api`，默认监听 `127.0.0.1:3000`。先在本机访问 [初始化状态](http://127.0.0.1:3000/api/setup)。初始化完成前请勿开放监听端口。
4. 如果尚未初始化，在本机向 `POST /api/setup` 提交 JSON。填写 `username`、`password`、`confirmPassword`，后两项使用相同的强密码。可选布尔字段为 `SelfUseModeEnabled` 和 `DemoSiteEnabled`。请勿把密码写入脚本或命令历史。再次查询初始化状态，并通过 [服务状态](http://127.0.0.1:3000/api/status) 核对服务。

## 可选集成

| 环境变量 | 用途 |
| --- | --- |
| `CODEX_OAUTH_CLIENT_ID` | 由部署者提供的 OAuth 应用标识，在启动进程前设置 |
| `IMAGE_PROVIDER_ID` | 独立图片路由的供应商标识，需要与 CPA 侧相同。留空时禁用该路由 |
| `PANEL_TRUSTED_ORIGIN` | 允许执行会话渠道写操作的浏览器来源，填写完整 HTTPS 来源 |
| `REGRESSION_WORKER_SECRET` | 仅供内部回归工作进程使用。留空或少于 32 字节时禁用此项认证 |

需要接入 CPA 时请单独配置渠道、访问凭据和相关签名密钥。公开版没有预连接的上游账户。请将内部接口放在受限网络中，并分别管理数据库、支付、OAuth 和模型供应商凭据。不要把本机配置、备份或日志提交到 Git。

## 许可与署名

遵循 [GNU AGPL v3](LICENSE) 和 [附加声明](NOTICE)。第三方许可见 [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md)。部署修改版供网络用户使用时，请提供对应版本的完整源码。

Frontend design and development by New API contributors. [New API 原项目](https://github.com/QuantumNous/new-api)
