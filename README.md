# Codex 汉化增强版 · AI 团队

把一项需求交给助手，按项目安排设计、开发和独立回归测试。每个岗位读到自己的任务、约束和交接材料，你可以在看板中追踪任务进度、交付记录和返工原因。

![给商品增加收藏功能时的团队分工](docs/ai-team.svg)

**这是 AI 团队的源码快照。** 公开源码与正式客户端开放功能是两件事。这里提供四端模块、集成示例、可公开测试及设计说明。官方桌面宿主、安装包签名、生产配置和真实会话数据不在仓库中。

```sh
git clone --single-branch --branch ai-team https://github.com/pluscodex888/codex-plusplus-release.git
cd codex-plusplus-release
```

## 从哪里开始

| 模块 | 可以查看的实现 |
| --- | --- |
| [桌面执行端](desktop/packages/runtime/src/team) | 项目入口、岗位会话、任务调度、交接、上下文、预算、工具回执与恢复 |
| [桌面交互](desktop/packages/runtime/src/preload) · [Windows 组件](desktop/packages/installer/assets) | 侧栏、项目绑定、任务记录、受限执行、视觉证据处理 |
| [New API](new-api) | 项目、岗位、任务、授权、用量、文档与进度接口，以及 [Git 凭据助手](new-api/cmd/team-git-credential) |
| [网页看板](new-api/web/default/src/features/ai-teams) | 项目总览、岗位活动、任务详情、用量、循环审查和模板升级 |
| [网关](gateway) | 会话归属、团队读取与上下文转发、单次请求、WebSocket 消息 |
| [移动端](mobile) | [手机交互](mobile/apps/mobile)、[主机适配](mobile/apps/host)、[消息协议与测试](mobile/packages/protocol) |

## 阅读与验证

- [从需求到交付](docs/workflow.md) 以商品收藏为例，说明团队模板、岗位边界、交接和返工。
- [架构与接入](docs/integration.md) 介绍数据流、项目记忆、授权边界和主程序接入点。
- [本地检查](docs/testing.md) 提供离线测试入口和需要自行接入的部分。
- [安全说明](SECURITY.md) 说明凭据、网络、执行权限和测试隔离要求。

## 许可

New API 及其派生界面遵循 [AGPL-3.0](new-api/LICENSE)，请同时阅读 [上游声明](new-api/NOTICE) 和 [第三方许可](new-api/THIRD-PARTY-LICENSES.md)。桌面代码保留 [MIT 许可](desktop/LICENSE)。本快照新增的独立网关、移动端项目代码和文档按 [AGPL-3.0](LICENSE) 发布。已有单独许可或版权声明的组件继续适用其原许可。
