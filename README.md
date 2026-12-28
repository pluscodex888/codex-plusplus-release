# CPA · CLIProxyAPI 后台服务

本分支基于 [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)，提供 Go 代理服务、SDK、模型目录、请求路由、协议转换与流式响应处理。配套的用户、渠道和计费服务见 [New API 分支](https://github.com/pluscodex888/codex-plusplus-release/tree/new-api)。

这是 2026-12-28 整理的独立源码快照。包含服务端入口、内部实现、SDK 和编译所需的嵌入资源。账号文件、生产配置、私有网络库、独立账号管理项目、历史请求和部署脚本均未随源码分发。

## 构建与测试

需要 Git 和 Go 1.26.0 或更高版本。首次构建需要取得 `go.mod` 中的公共依赖。

```sh
git clone --single-branch --branch cpa https://github.com/pluscodex888/codex-plusplus-release.git cpa
cd cpa
go test -run '^TestPublic' ./internal/egress ./internal/errorregression
go build -o cliproxyapi ./cmd/server
```

Windows 下可将输出文件名改成 `cliproxyapi.exe`。

## 本机配置

1. 将 `config.example.yaml` 复制为 `config.yaml`，保留 `127.0.0.1` 监听地址。模板没有有效访问密钥。启动前必须在 `api-keys` 中填写自行生成的随机密钥，建议使用至少 32 个随机字节。空列表不能用作访问控制。
2. 按需配置自己有权使用的上游，例如在 `openai-compatibility` 中配置服务名、`base-url`、`api-key-entries` 和 `models`。下游访问密钥与上游凭据应分别生成和保管。
3. 执行 `./cliproxyapi -config config.yaml`。使用本机客户端访问 `http://127.0.0.1:8317/v1/models`，在请求头中使用 Bearer 认证。请避免将密钥写入命令历史。
4. 管理端默认关闭远程访问。请限制配置文件和 `auth-dir` 的读写权限，不要提交账号、会话、日志或备份。

## 公开版适配

- 默认构建使用公开的 Go 网络实现。私有 Cronet 和原生 WebSocket 组件未随源码提供。要求这些组件的路由会返回不可用错误，不会自动切换传输方式。请使用支持当前构建的渠道。
- 可选 OAuth 客户端参数从进程环境读取。按需设置 `CODEX_OAUTH_CLIENT_ID`、`CLAUDE_OAUTH_CLIENT_ID`、`KIMI_OAUTH_CLIENT_ID`、`XAI_OAUTH_CLIENT_ID`、`ANTIGRAVITY_CLIENT_ID` 和 `ANTIGRAVITY_CLIENT_SECRET`。这些值需要在启动进程前注入。
- `REGRESSION_WORKER_SECRET` 仅供内部回归工作进程使用。留空或少于 32 字节时禁用此项认证。
- 如需控制台集成，请配置 `PANEL_TRUSTED_ORIGIN` 和 `PANEL_ASSET_HOST`。前者填写完整 HTTPS 来源，后者只填主机名。
- 外部重置通知需要同时提供 `CODEX_RESET_REPORT_URL` 和访问令牌。独立图片路由需要提供 `IMAGE_PROVIDER_ID` 和 `IMAGE_PROVIDER_BASE_URL`，并与配置中的供应商匹配。

## 许可

保留上游 [MIT 许可证和版权声明](LICENSE)。本分支仅包含服务端公开版的修改和构建说明。
