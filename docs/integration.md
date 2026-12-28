# 架构与接入

## 一次任务如何流转

1. 桌面端通过[项目入口](../desktop/packages/runtime/src/team/team-project-entry.ts)绑定项目和当前用户。团队请求从主程序分流到专用适配器，普通模型请求继续走原有路径。
2. [网关](../gateway/internal/server)核对用户、设备与请求归属，将读取请求和上下文操作交给对应处理器。服务端不应直接信任客户端给出的用户身份。
3. [New API](../new-api/router/team-runtime-router.go)管理角色、任务、执行记录和上下文回执。[调度准入](../new-api/service/team_dispatch_admission.go)在执行前核对当前任务和授权。[桌面执行器](../desktop/packages/runtime/src/team/team-owned-role-executor.ts)在本机准备受限工作环境。
4. 工具执行结果和交接数据关联到原任务。若连接中断，先查询已有结果和确认状态，再决定是否继续。不要对可能已经生效的写入盲目重试。
5. [看板接口](../new-api/router/team-dashboard-router.go)提供项目进度、岗位活动、任务详情、文档版本和循环检查记录。[移动端](../mobile/apps/mobile/lib/terminal-control)可以读取允许查看的视觉材料，提交确认或撤销操作。

## 项目记忆与证据

项目文档保存约束和决策。任务记录保存执行状态、依赖、负责人和最近结果。摘要面向下一次执行，原始记录用于核对。任务更新后，读取端要按当前用户、项目和版本重新核对，不能仅凭旧摘要修改状态。

结合 [上下文存储](../desktop/packages/runtime/src/team/team-context-store.ts)、[文档注册](../desktop/packages/runtime/src/team/team-context-document-registry.ts) 和 [看板文档读取](../new-api/service/team_dashboard_documents.go) 可以追踪一条记录。移动端只应接收被授权的项目元数据、必要内容和针对本次操作的凭据。

## 接入已有宿主

- **桌面**　[主程序接入片段](../desktop/integration/packages/runtime/src/main.ts.inc)保留请求分流、绑定和回调。`.inc` 片段标有原文件行号，应放回对应的函数、类或组件作用域。桌面侧仅保留直接传输和受认证的本机接口。Windows 资源信任表默认留空，未经独立校验的可执行文件不能直接启用。
- **网页**　[路由](../new-api/web/default/src/routes/_authenticated/ai-teams/index.tsx)需要挂到带登录态的管理界面。接入现有会话、请求客户端、翻译资源和路由生成流程。这里不包含其他管理页面，也不会自动把看板编入后端。
- **网关**　从 [配置加载](../gateway/internal/config/config.go) 和 [服务入口](../gateway/cmd/answergata/main.go) 开始。环境变量的取值应来自自己的部署系统。优先验证回环地址、拒绝越权访问和请求超时。
- **移动端**　[主机和手机接入片段](../mobile/integration/apps)展示终端会话中的事件订阅和操作回调。接入自己的终端主机、移动应用和可信项目域名。示例域名 `git.example.invalid` 默认不能用于生产访问。

服务端、网关和客户端需要使用兼容的协议版本。运行前核对功能开关、允许的项目目录、并发上限、调用额度和取消策略。默认不要给模型直接授予部署或任意目录写入权限。
