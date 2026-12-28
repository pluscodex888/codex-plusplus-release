# Codex 汉化增强版 · 桌面前端

本分支发布 2.10.7 的 Electron 渲染进程源码和 Windows 界面组件。桌面端通过 `preload.js` 加载增强界面，复用宿主已有的本地化资源。这里可以单独编译前端、运行测试和阅读各功能的实现。

## 从哪里开始

| 功能 | 源码 |
| --- | --- |
| 中文界面适配与各模块启动 | [preload/index.ts](packages/runtime/src/preload/index.ts) |
| 设置页、模型接入和账号面板 | [settings-injector.ts](packages/runtime/src/preload/settings-injector.ts) |
| 模型选择与侧栏 | [model-access-sidebar.ts](packages/runtime/src/preload/model-access-sidebar.ts) |
| 会话文件管理 | [conversation-file-manager.ts](packages/runtime/src/preload/conversation-file-manager.ts) |
| 图片预览 | [generated-image-preview.ts](packages/runtime/src/preload/generated-image-preview.ts) |
| 团队项目入口 | [team-project-entry.ts](packages/runtime/src/preload/team-project-entry.ts) |
| 会话通道浮窗 | [channel-floating-panel.ts](packages/runtime/src/preload/channel-floating-panel.ts) |
| Windows 通道与更新面板 | [ChannelPanel.cs](packages/installer/assets/windows-channel-panel/ChannelPanel.cs) |
| 前端模块和测试 | [全部前端模块](packages/runtime/src/preload) · [测试用例](packages/runtime/test) |

## 构建与测试

使用 Node.js 22.12 或更高版本，推荐 Node.js 24。在仓库根目录执行以下命令。

```sh
git clone --single-branch --branch frontend https://github.com/pluscodex888/codex-plusplus-release.git
cd codex-plusplus-release
npm ci --ignore-scripts
npm run typecheck
npm test
npm run build
```

输出文件为 `dist/preload.js`。构建时使用 Electron 的类型定义，运行时由桌面宿主提供 Electron，所以安装依赖时可以跳过 Electron 二进制下载。单元测试使用本地模拟数据，任何意外的 Electron IPC 访问都会导致测试失败。

如需编译 Windows 面板，在 Windows PowerShell 中使用 .NET Framework 自带的 C# 编译器。

```powershell
New-Item -ItemType Directory -Force -Path dist | Out-Null
& "$env:WINDIR\Microsoft.NET\Framework64\v4.0.30319\csc.exe" /nologo /codepage:65001 /target:winexe /platform:x64 /optimize+ /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Web.Extensions.dll /out:dist\ChannelPanel.exe packages\installer\assets\windows-channel-panel\ChannelPanel.cs
```

## 运行范围

前端依赖配套的 Electron 主进程和 IPC 接口。此分支没有提供完整桌面安装包、宿主应用、后端服务或部署凭据。测试和构建不需要填写用户密钥。请勿将真实账号、令牌或私钥写入代码或提交到仓库。

本项目为独立社区项目，与 OpenAI 无隶属关系。源码沿用 [MIT 许可证](LICENSE)。
