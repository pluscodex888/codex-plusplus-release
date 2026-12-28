# Codex 汉化增强版 · 服务器助手

服务器助手为本机客户端提供带鉴权的 HTTP 接口，支持 SSE 流式输出、请求排队、会话复用、工具回调和上下文压缩。公开版基于 `26.1111.21308` 分支。

## Codex 原生网络库出站方案

**模型请求由本机 Codex CLI 的 `app-server` 通过自带的网络库发往上游。** 服务器助手负责本机接入和会话管理，`stdio` 只用于本机进程间通信。

1. **本机接入**　客户端携带 Bearer 令牌，向服务器助手的 `/v1/responses` 接口提交请求。
2. **本机通信**　服务器助手通过标准输入输出（`stdio`）与 `app-server` 交换 JSON-RPC 消息，创建或复用会话并发起对话。
3. **上游出站**　`app-server` 使用 Codex CLI 的登录状态和原生网络库发送模型请求。服务器助手接收返回的事件，再以 JSON 或 SSE 流的形式回复客户端。

相关实现见 [服务入口](service-isolation/src/isolated-service-main.ts)、[stdio 客户端](service-isolation/official-app-server-http-bridge.ts) 和 [响应适配器](service-isolation/official-app-server-responses-adapter.ts)。

## 运行条件

- Node.js 22.12 或更高版本、npm。离线测试使用本地模拟服务。
- 实际使用需自行安装兼容的 Codex CLI，并通过 CLI 正常登录。当前接口适配以支持 `app-server --stdio` 的 CLI 为基准。请指定可直接执行的二进制文件，在 Windows 上使用原生 EXE 路径。
- 仅面向同一用户、同一台机器上的可信客户端。服务只监听 `127.0.0.1`，所有请求都要带 Bearer 令牌。请勿将本机端口直接转发到公网。

## 构建和测试

```sh
git clone --single-branch --branch server-assistant https://github.com/pluscodex888/codex-plusplus-release.git
cd codex-plusplus-release
npm ci --ignore-scripts
npm run build
npm test
```

构建输出为 `dist`。测试会在系统临时目录编译测试文件，使用模拟传输与本机回环连接，无需登录，也不会请求线上模型。

## 本机启动

以下示例在 PowerShell 中运行。将示例路径换成自己的 CLI 绝对路径。令牌仅在本次 PowerShell 会话中生成，客户端需要使用同一个值。

```powershell
$env:SERVER_ASSISTANT_CLI = 'C:\path\to\codex.exe'
$env:SERVER_ASSISTANT_TOKEN = node -p "require('node:crypto').randomBytes(32).toString('hex')"
npm start
```

默认端口为 `17683`，可通过 `SERVER_ASSISTANT_PORT` 修改。程序按需启动 CLI。健康检查通过表示 HTTP 服务已就绪，不能证明 CLI 已登录或模型请求已成功。切换账号后请重启服务。请勿把令牌、登录文件、请求正文或调试日志提交到仓库。

## 接口与源码

| 接口 | 用途 |
| --- | --- |
| `GET /health` | 检查服务是否就绪 |
| `POST /v1/responses` | 发起请求并接收响应或 SSE 流 |
| `POST /v1/responses/compact` | 压缩对话上下文 |
| `GET /codexpp/server-assistant/account/models` | 查询当前登录账号可用的模型 |
| `GET /codexpp/server-assistant/account/quota` | 查询当前登录账号的额度状态 |

从 [启动入口](service-isolation/src/isolated-service-main.ts) 可以追踪到 [HTTP 服务](service-isolation/official-app-server-responses-http-service.ts)、[会话适配器](service-isolation/official-app-server-responses-adapter.ts)、[回调路由](service-isolation/callback-session-router.ts) 和 [stdio 客户端](service-isolation/official-app-server-http-bridge.ts)。

此分支仅包含可独立构建的服务源码与离线测试。宿主程序、原生注入组件、原始通信采集、生产白名单、运维脚本和私有部署配置均未随源码发布。桌面前端见 [frontend 分支](https://github.com/pluscodex888/codex-plusplus-release/tree/frontend)。

本项目为独立社区项目，与 OpenAI 无隶属关系。源码沿用 [MIT 许可证](LICENSE)。
