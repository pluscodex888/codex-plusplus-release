# Codex 汉化增强版｜Windows 桌面汉化与多模型工具链

**DeepSeek、智谱 GLM、Gemini、Grok、GPT 均已适配 Codex 工具链。** 除了读写代码、运行测试，还能通过 **Codex Computer Use** 操作已授权的桌面应用。

**换模型，接着做。** 在同一条 Codex 会话里，用 GPT 定位问题，换 DeepSeek 改代码，让 GLM 补测试，再切回 GPT 复核。即使长对话已经压缩，也能沿用之前的任务摘要，不用从头交代需求。

**[AI 团队 · 功能预览](#ai-团队)**　你提一次需求，助手拆任务、设计出图、开发写代码、测试独立把关。进度和返工记录在一张看板里查看。

[下载 Windows 安装包](https://github.com/pluscodex888/codex-plusplus-release/releases/latest) · [桌面前端源码](https://github.com/pluscodex888/codex-plusplus-release/tree/frontend) · [AI 团队源码](https://github.com/pluscodex888/codex-plusplus-release/tree/ai-team) · [服务器助手](https://github.com/pluscodex888/codex-plusplus-release/tree/server-assistant) · [New API](https://github.com/pluscodex888/codex-plusplus-release/tree/new-api) · [CPA](https://github.com/pluscodex888/codex-plusplus-release/tree/cpa)

## DeepSeek、GLM、Gemini、Grok、GPT 共用 Codex 工具链

选用 **Gemini 或 Grok** 时，也能让模型在当前项目里搜索代码、修改文件、执行命令，并根据工具返回的报错继续排查。比如，先让 Gemini 找出登录失效后触发跳转的代码，再让 Grok 修改逻辑、运行测试并检查结果。

![DeepSeek、GLM、Gemini、Grok、GPT 共用 Codex 开发工具和 Computer Use 的示意图](assets/codex-model-toolchain.svg)

## Codex Computer Use · 直接操作桌面应用

在支持的接入渠道上，**Gemini 和 Grok 也可以调用 Codex Computer Use**。模型能查看已授权的应用窗口，点击控件、输入文字，再读取界面确认操作结果。

> 打开应用设置，把显示语言切换成简体中文。切换后再看一下菜单，确认设置已经生效。

![Codex Computer Use 操作示意图，模型查看设置窗口、选择简体中文，再核对菜单显示](assets/codex-computer-use.svg)

使用前需在本机启用 Computer Use，并授予对应应用的访问权限。需要确认的操作仍由你决定。

## GPT 与国产模型双向切换，保留已压缩的上下文

长任务最怕换完模型，刚确定的限制和已经做过的改动都得再讲一遍。**通用历史上下文压缩**会把任务目标、关键约束、已完成的修改和待验证项整理成可跨模型使用的摘要。从 GPT 切到 DeepSeek、智谱 GLM，或从国产模型切回 GPT，都可以在原会话里接着做。

![GPT 定位问题，DeepSeek 修改逻辑，GLM 补测试，再切回 GPT 复核，共同沿用一份通用压缩摘要](assets/codex-context-handoff.svg)

**例如，修复登录过期后反复跳转的问题。** 你一开始就说过“只改前端，不动登录接口”。当 DeepSeek 改完 `auth.ts`、GLM 补完测试，再切回 GPT 时，直接说“检查多个请求同时过期的情况”就行。它能从摘要里接上之前的约束和进度。

> 通用摘要保留关键任务信息，并非逐字保存全部历史。可调用的工具取决于模型、接入渠道和本地权限，跨模型续接需要使用支持通用压缩的渠道。

## AI 团队

**[查看 AI 团队源码](https://github.com/pluscodex888/codex-plusplus-release/tree/ai-team)** · [协作流程](https://github.com/pluscodex888/codex-plusplus-release/tree/ai-team/docs/workflow.md) · [架构与接入](https://github.com/pluscodex888/codex-plusplus-release/tree/ai-team/docs/integration.md) · [本地测试](https://github.com/pluscodex888/codex-plusplus-release/tree/ai-team/docs/testing.md)

**一个会话，带一支 AI 开发团队。** 你说清想做什么，AI 助手负责拆分任务、安排岗位、汇总结果。设计、开发和测试各有分工，你不用在多个聊天窗口之间来回复制需求、转发文件、追问进度。

> **功能预览 · 尚未正式开放。** 以下示例展示 AI 团队的协作方式。

![AI 团队协作示意。给商品加上收藏功能，助手拆分任务，设计区分两种状态，开发实现保存与取消，测试独立验证。](assets/codex-ai-team.svg)

做到一半，你又补了一句 **“游客也能收藏，登录后合并到账号里。”** 助手会把变更交给相关岗位。开发处理合并逻辑，测试检查同一件商品会不会出现两次。之前定好的“刷新后保留、再点一次取消”仍然是验收条件。

- **按项目选团队。** 做小功能可选小型精英团队，持续迭代可选中型团队。复杂项目可选重型团队，增加业务架构、技术架构和主美等岗位。部分岗位支持单独选模型。
- **交接时带上项目记忆。** 已确认的需求、做过的决定和验证结果随任务交接。换人接手时，能查到上次为什么这样改、还有哪些问题没解决。
- **打开看板就知道卡在哪。** 按岗位查看谁在做、做到了哪一步、哪些结果通过了测试。遇到反复失败的问题，可交给技术专家排查，再由测试岗位复验。

## Windows 桌面汉化与增强

一键安装 Codex Desktop 简体中文语言包，覆盖常用菜单、设置和插件页面，还支持国产模型接入、多账号切换、跳过官方登录和自动更新。

![Codex 汉化增强版功能概览](assets/codex-plusplus-overview.svg)

### Codex 简体中文语言包

- 一键安装 Codex 汉化能力，覆盖桌面 Codex 常用菜单、设置页、插件页和错误提示。
- 将第三方模型接入、更新状态、服务日志等配置项统一成中文表达。
- 面向普通用户弱化英文技术词，让报错和操作路径更容易理解。

### 多 Codex 账号切换

- 在小白 AI 工具箱中提供“多账号切换”页面。
- 支持查看多个 Codex 原生账号、套餐类型、5 小时额度和周额度。
- 支持切换账号后自动重启桌面 Codex，让桌面端使用目标账号。
- 账号数据保存在桌面 Codex 专用目录，原则上不改 VS Code 的全局配置。

### 国产模型便捷接入

- 支持 DeepSeek、deepseek-v4-pro、阿里千问、智谱 GLM 等国产模型入口。
- 支持自动拉取服务商可用模型列表，用户优先下拉选择，不需要手动记模型名。
- 支持模型接入凭据可用性测试、错误原因中文解释和常见解决方式提示。
- 可以在同一会话里切换 GPT、DeepSeek、智谱 GLM 等模型，继续使用已压缩的上下文。
- 支持跳过 Codex 官方登录，直接配置国产模型并开始使用。

![模型与账号切换](assets/codex-models-accounts.svg)

### 新手自动化引导

- 检测到部署服务器、域名解析、备案、模型开户充值等上下文时，显示轻量引导卡片。
- 可调起小白 AI 工具箱，进入对应页面继续处理。
- 可结合 AiOpenTool 问答站标签推荐已有答案，减少重复问答。
- 引导卡片尽量保持小而弱，不遮挡模型正常回答。

### 自动更新

- 正式发布包是预编译产物，用户机器不需要 Node、Go、NSIS 等构建环境。
- 更新服务会定时检查正式发布版本，并同步到桌面应用更新通道。
- 桌面端按版本号判断是否需要更新，遇到网络异常会自动尝试可用通道。

## 适合谁

- 需要 Codex 汉化、Codex 中文菜单或 Codex 简体中文语言包的用户。
- 想在 Codex 中方便使用 DeepSeek、千问、智谱等国产模型的用户。
- 有多个 Codex 账号，需要查看额度并快速切换的用户。
- 不熟悉服务器、域名、备案、模型接入凭据申请流程的新手用户。

## 发布包说明

GitHub Release 中面向用户的是预编译正式发布资产，配套校验信息和版本元数据会随发布一起提供。用户不需要下载源码，也不需要在本机编译。

## 安全边界

- 不代替用户付款、实名、提交备案或执行不可逆云资源操作。
- 模型接入凭据和账号相关数据应本地加密保存。
- 桌面 Codex 与 VS Code Codex 插件应保持配置隔离，避免互相影响登录态和沙盒设置。

<details>
<summary>关键词</summary>

Windows 版 Codex Desktop 汉化、Codex 简体中文语言包、Codex 中文菜单、ChatGPT 汉化、国产模型接入、DeepSeek、GLM、Gemini、Grok、GPT、千问、Codex Computer Use、电脑操作、工具调用、跨模型切换、通用上下文压缩、API 登录、多账号切换。

</details>

## 维护方

[AiOpenTool](https://aiopentool.com/)
