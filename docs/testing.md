# 本地检查

需要 Node.js 22.15 或更高版本、npm 和 Go。各 Go 模块的最低版本见对应的 `go.mod`。首次安装依赖需要访问软件包仓库。依赖就绪后，以下三组测试不需要模型密钥或真实业务账号。

在克隆目录下分别执行以下命令。每组都从仓库根目录开始。

## 桌面端

```sh
cd desktop
npm install --ignore-scripts
npm run test:team
```

检查项目归属、团队与普通请求分流、本机消息和连接生命周期。测试读取 [主程序接入片段](../desktop/integration/packages/runtime/src/main.ts.inc)，使用合成消息和本地模拟服务。

## 网页看板

```sh
cd new-api/web/default
npm install --ignore-scripts
npm test
```

检查项目看板、循环审查、岗位活动、模板升级和用量显示。

## 移动端消息协议

```sh
cd mobile/packages/protocol
npm install --workspaces=false --ignore-scripts
npm test --workspaces=false
```

检查视觉审查、决策目录、操作标识和消息校验。测试向量是合成样例。实际接入需要自己的移动端与主机开发环境。

## 其他验证

- 网关是独立 Go 模块。进入 `gateway`，安装对应版本的 Go 依赖后可执行 `go test ./...`。
- New API 的基础运行方式见 [后端说明](../new-api/README.md)。新增的团队测试覆盖调度、预算、上下文、交付和恢复等场景。部分测试要求隔离的本地数据库、Windows 环境或宿主组件，运行前先查看测试前置条件。
- Windows 原生组件是从宿主工程拆出的模块。它们需要原生宿主接口及构建配置，不能单独用作安装包。集成片段也不应作为独立文件直接运行。

本快照整理时，桌面 29 项、网页 40 项和移动协议 203 项测试在已有依赖环境中通过。Go 文件做了语法检查。尚未验证全部 Go 测试、从空缓存安装、整机安装以及跨端线上联调。
