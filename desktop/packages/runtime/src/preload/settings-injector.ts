// @ts-nocheck
"use strict";
import { formatAiOpenToolPoints } from "../aiopentool-wallet-points";
import { QWEN_BEIJING, QWEN_HUNIU, QWEN_APP, qwenChatBaseUrl, qwenService } from "../qwen-endpoint";
/**
 * Settings injector for Codex's Settings page.
 *
 * Codex's settings is a routed page (URL stays at `/index.html?hostId=local`)
 * NOT a modal dialog. The sidebar lives inside a `<div class="flex flex-col
 * gap-1 gap-0">` wrapper that holds one or more `<div class="flex flex-col
 * gap-px">` groups of buttons. There are no stable `role` / `aria-label` /
 * `data-testid` hooks on the shell so we identify the sidebar by text-content
 * match against known item labels (General, Appearance, Configuration, …).
 *
 * Layout we inject:
 *
 *   GENERAL                       (uppercase group label)
 *   [Codex's existing items group]
 *   codex汉化增强版             (uppercase group label)
 *   ⓘ Config
 *   ☰ Tweaks
 *   ◇ Tweak Store
 *
 * Clicking Config / Tweaks / Tweak Store hides Codex's content panel children and renders
 * our own `main-surface` panel in their place. Clicking any of Codex's
 * sidebar items restores the original view.
 */
const model_price_multiplier_1 = require("../model-price-multiplier");
const electron_1 = require("electron");
const composer_interaction_1 = require("./composer-interaction-hook");
const composer_model_notice_intent_1 = require("./composer-model-notice-intent");
composer_model_notice_intent_1.installPersistedModelNoticeReader(document, async (pageKey) => {
    // A send immediately following a picker click must observe its committed write.
    await state.composerModelSelectionInFlight;
    return electron_1.ipcRenderer.invoke("codexpp:get-conversation-model-notice", pageKey);
});
const xiaobai_launch_bubble_1 = require("./xiaobai-launch-bubble");
const enhanced_settings_layout_1 = require("./enhanced-settings-layout");
const STORE_TWEAK_ZH = {
    "co.sakushi.add-project-by-path": {
        name: "按路径添加项目",
        description: "在项目菜单中添加一个原生风格入口，可通过输入路径添加工作区。",
    },
    "co.bennett.ui-improvements": {
        name: "Bennett 的界面改进",
        description: "Codex 易用性界面优化：隐藏升级提示，并显示用量和消息指标。",
    },
    "co.bennett.better-browser": {
        name: "增强浏览器",
        description: "增强 Codex 浏览器侧边栏，支持更多标签、内联开发者工具和浏览器导航快捷键。",
    },
    "co.bennett.better-terminal": {
        name: "增强终端",
        description: "升级 Codex 终端，加入分屏、原生弹出窗口、标签控制、快捷键和内存监控。",
    },
    "co.bennett.codex-horizontal-tabs": {
        name: "Codex 横向标签栏",
        description: "为已打开的 Codex 对话添加类似 Chrome 的顶部标签栏。",
    },
    "co.bennett.codex-tab-switcher": {
        name: "Codex 标签切换器",
        description: "使用 Ctrl-Tab 浮层和小预览在最近的 Codex 对话之间切换。",
    },
    "com.jumang.completion-sound": {
        name: "完成提示音",
        description: "播放 Codex 活动提示音，并加宽聊天列。",
    },
    "co.Arconte112.followup": {
        name: "上下文追问",
        description: "在助手消息下方添加可点击的上下文下一步提示，并可同步托管的 AGENTS.md 指令。",
    },
    "co.bennett.custom-keyboard-shortcuts": {
        name: "自定义键盘快捷键",
        description: "发现、重映射或禁用 Codex 的键盘快捷键。",
    },
    "co.qoli.disable-escape": {
        name: "禁用 Escape",
        description: "拦截 Codex 渲染窗口中的 Escape 键，避免中文等输入法组合输入打断正在运行的回复。",
    },
    "me.erkin.codex-plusplus-account-switcher": {
        name: "账号快速切换",
        description: "从账号菜单保存、切换和管理本地 Codex 登录会话，并在设置中缓存用量状态。",
    },
    "co.bennett.file-editor": {
        name: "文件编辑器",
        description: "让 Codex 右侧面板的文件标签可直接编辑，并支持防抖自动保存。",
    },
    "co.bennett.goal": {
        name: "目标",
        description: "把 Codex 的 /goal 命令和活动目标界面加入桌面 App。",
    },
    "co.bennett.ios-simulator": {
        name: "iOS 模拟器",
        description: "在 Codex 右侧面板添加 iOS 模拟器标签，并支持镜像和点击/滑动转发。",
    },
    "co.bennett.computer-use": {
        name: "OpenAI 电脑操控",
        description: "在 codex汉化增强版 中启用 OpenAI Computer Use，包含原生风格设置、启动自修复和功能注册。",
    },
    "me.xtawfik.codex-plusplus-package-run": {
        name: "Package 脚本运行",
        description: "在 Codex 原生文件查看器中显示 package.json 脚本，并把选中的命令发送到终端。",
    },
    "co.bennett.project-home": {
        name: "项目主页",
        description: "添加一个 Project Home 看板，用 Linear 风格管理每个项目的问题。",
    },
    "com.imsakushi.quick-actions": {
        name: "快捷操作",
        description: "为 Codex 的 Git 面板添加自定义工作流操作。",
    },
    "co.shivam94.reasoning-fixes": {
        name: "推理与探索显示修复",
        description: "保持探索面板打开、推理过程可见，并展开工具输出，包含源码补丁和运行时增强。",
    },
    "co.bennett.windows-computer-use": {
        name: "Windows 电脑操控",
        description: "为 codex汉化增强版 提供 Windows Computer Use 的 MCP 界面。",
    },
};
const AGENT_PROVIDER_EXTERNAL_CONFIG_EVENT = "codexpp-agent-provider-external-config";
const AGENT_PROVIDER_EXTERNAL_CONFIG_CHANNEL = "codexpp:agent-provider-external-config";
const COMPOSER_MODEL_CATALOG_RECONCILE_REQUEST = "codexpp:composer-model-catalog-reconcile-request";
const COMPOSER_MODEL_CATALOG_RECONCILE_COMPLETE = "codexpp:composer-model-catalog-reconcile-complete";
const COMPOSER_MODEL_CATALOG_REOPEN_KEY = "codexpp.composer-model-catalog-reopen-v1";
const ACTIVE_AGENT_PROVIDER_MODEL_CHANGED_CHANNEL = "codexpp:active-agent-provider-model-changed";
const COMPOSER_MODEL_MENU_FINGERPRINT = "chatgpt-26.901.6511";
const QUOTA_BENEFIT_RELAY_GUIDE_EVENT = "codexpp:guide-aiopentool-benefit-relay-selection";
const QUOTA_BENEFIT_RELAY_GUIDE_ATTR = "data-codexpp-quota-benefit-relay-guide";
const MANAGED_LOGOUT_MENU_RETRY_DELAYS_MS = [0, 300, 1500];
function composerModelLayoutProfile() {
    const executable = String(process.execPath || "").split(/[\\/]/).pop()?.toLowerCase();
    if (executable === "chatgpt.exe")
        return "modern-chatgpt";
    if (executable === "codex.exe")
        return "legacy-codex";
    return "unknown";
}
const state = {
    sections: new Map(),
    pages: new Map(),
    listedTweaks: [],
    outerWrapper: null,
    nativeNavHeader: null,
    navGroup: null,
    navButtons: null,
    codexPlusPlusUpdateButton: null,
    pagesGroup: null,
    pagesGroupKey: null,
    panelHost: null,
    panelTeardown: null,
    observer: null,
    mutationRefreshTimer: null,
    mutationNeedsFullRefresh: false,
    mutationNeedsComposerModelRefresh: false,
    remoteControlConfigRefreshTimer: null,
    remoteControlConfigPendingStatus: null,
    mutationLocalizationRoots: new Set(),
    fingerprint: null,
    sidebarDumped: false,
    activePage: null,
    sidebarRoot: null,
    sidebarRestoreHandler: null,
    settingsSurfaceVisible: false,
    settingsSurfaceHideTimer: null,
    tweakStore: null,
    tweakStorePromise: null,
    tweakStoreError: null,
    modelSourceLabel: null,
    modelSourceTitle: null,
    modelSourceProvider: null,
    modelSourceLoading: false,
    benefitRelayModelSelectionRevision: 0,
    benefitRelayModelSourceActive: false,
    composerModelCatalogRefreshInFlight: null as Promise<unknown> | null,
    composerModelCatalogRefreshReplayControls: new WeakSet<HTMLElement>(),
    composerModelCatalogRefreshProgressControls: new WeakSet<HTMLElement>(),
    composerModelCatalogRefreshPreviousAriaBusy: new WeakMap<HTMLElement, string | null>(),
    composerModelCatalogRefreshProgressElements: new WeakMap<HTMLElement, HTMLProgressElement>(),
    composerModelCatalogRefreshLastAt: 0,
    composerModelCatalogFallbackReloadScheduled: false,
    composerModelCatalogReopenConsumed: false,
    composerModelCatalogModels: [] as string[],
    composerModelCatalogPrices: [] as unknown[],
    composerTeamLabels: new Map<string, string>(),
    composerModelCatalogSelectedModel: null as string | null,
    composerModelPageKey: "",
    composerModelContextRevision: 0,
    modelSourceRefreshPending: false,
    officialRuntimeFingerprintId: null as string | null,
    composerModelLayoutProfile: composerModelLayoutProfile(),
    composerModelSelectionInFlight: null as Promise<unknown> | null,
    composerModelLabelSyncDeferred: false,
    // 6511 mounts the advanced reasoning controls inside the same React/Radix
    // model portal.  Keep the one-time expansion decision outside the DOM so
    // a hover redraw cannot make us click the Advanced item a second time and
    // collapse the slider while the picker is open.
    composerModelControlsExpandedForOpenMenu: false,
    localizationAuditFingerprint: null,
    localizationAuditAt: 0,
    settingsSidebarMissFingerprint: null,
    settingsNavReadyFingerprint: null,
    quotaBenefitRelayGuidePending: false,
    bootstrapApiLoginPromptTimer: null,
    bootstrapApiLoginPromptArming: false,
    bootstrapApiLoginPromptShown: false,
    bootstrapMainSurfaceReadyReported: false,
    officialFatalErrorRetryTimer: null,
    manualBootstrapLoginSubmitting: false,
    modelSourceSwitchInFlight: null as string | null,
    officialLoginTokenExchangeRestartPromptShown: false,
    apiAuthStatusLabelInFlight: false,
    apiAuthStatusLabelLastAt: 0,
    managedLogoutStatusInFlight: false,
    managedLogoutStatusCheckedAt: 0,
    managedLogoutAvailable: null,
    managedLogoutMenuRetryTimers: new Set(),
    nonOfficialLogoutControls: new WeakSet(),
    nonOfficialLogoutEntryCheckInFlight: false,
    thirdPartyTakeoverInactiveErrorElements: new WeakSet(),
    sessionKeywordSearchInput: null,
    sessionKeywordSearchTimer: null,
    sessionKeywordSearchLastQuery: "",
    sessionKeywordSearchLoading: false,
    sessionImportViewportListenerInstalled: false,
};
const sessionImportDialogOriginalSize = new WeakMap();
const CODEXPP_SOLID_BACKGROUND_STYLE_ID = "codexpp-solid-app-background";
const BOOTSTRAP_API_LOGIN_GUIDE_STYLE_ID = "codexpp-bootstrap-api-login-guide-style";
const CODEXPP_SESSION_KEYWORD_SEARCH_STYLE_ID = "codexpp-session-keyword-search-style";
const CODEXPP_MANUAL_BOOTSTRAP_LOGIN_STYLE_ID = "codexpp-manual-bootstrap-login-style";
const OFFICIAL_LOGIN_TOKEN_EXCHANGE_RESTART_STYLE_ID = "codexpp-official-login-token-exchange-restart-style";
const THIRD_PARTY_TAKEOVER_INACTIVE_TEXT = "尚未激活第三方模型接管";
const BOOTSTRAP_API_LOGIN_GUIDE_DELAY_MS = 1500;
const SETTINGS_STARTUP_RECONCILIATION_ELAPSED_MS = [1000, 5000, 10000, 15000, 30000, 60000];
const CODEXPP_PRELOAD_LOG_MAX_CHARS = 1200;
const CODEXPP_DOCUMENT_TEXT_FALLBACK_MAX_CHARS = 4000;
const CODEXPP_SETTINGS_DOM_DEBUG = false;
const CODEXPP_ELEMENT_TEXT_FALLBACK_MAX_CHARS = 2400;
const BENEFIT_RELAY_SELECTION = "aiopentool-benefit-relay";
const BENEFIT_RELAY_LABEL = "AiOpenTool";
const CODEX_NATIVE_MODEL_SOURCE_DISPLAY_LABEL = "GPT官方模型（需要网络支持，需要GPT账号）";
// This settings-picker copy is a product contract. It is intentionally
// independent from the AiOpenTool source label shown in the main composer.
const BENEFIT_RELAY_MODEL_SOURCE_DISPLAY_LABEL = "GTP原生模型（推荐）";
const AGENT_PROVIDERS = [
    {
        id: "deepseek",
        label: "DeepSeek",
        title: "DeepSeek",
        description: "配置 DeepSeek Chat Completions 接入，并发送测试请求。",
        docsUrl: "https://api-docs.deepseek.com/api/create-chat-completion",
    },
    {
        id: "qwen",
        label: "阿里千问",
        title: "阿里千问",
        description: "选择阿里云百炼、虎牛或自定义兼容服务，连接千问模型。",
        docsUrl: "https://help.aliyun.com/zh/model-studio/compatibility-of-openai-with-dashscope",
        keyUrl: "https://help.aliyun.com/zh/model-studio/get-api-key",
    },
    {
        id: "zhipu",
        label: "智谱 GLM",
        title: "智谱 GLM",
        description: "配置智谱开放平台 GLM 的 OpenAI 兼容接口，并发送测试请求。",
        docsUrl: "https://docs.bigmodel.cn/cn/guide/develop/openai/introduction",
        keyUrl: "https://open.bigmodel.cn/usercenter/apikeys",
    },
    {
        id: "relay",
        label: "中转站",
        title: "中转站",
        description: "读取 BigPizzaV3 或 cc-switch 的本机中转站配置，并转换为 codex汉化增强版 可用配置。",
        docsUrl: "https://example.invalid/",
    },
];
const DEFAULT_AGENT_TEST_PROMPT = "用一句话介绍你是谁，并说明当前接入是否可用。";
const AGENT_PROVIDER_RELOAD_WAIT_MS = 7_000;
const DEEPSEEK_DEFAULT_MODEL = "deepseek-v4-flash";
const ZHIPU_NORMAL_MODEL = "glm-5.3";
const ZHIPU_CODING_PLAN_MODEL = "glm-5.3";
const ZHIPU_INTERNATIONAL_NORMAL_BASE_URL = "https://api.z.ai/api/paas/v4";
const ZHIPU_INTERNATIONAL_CODING_PLAN_BASE_URL = "https://api.z.ai/api/coding/paas/v4";
const ZHIPU_RETIRED_DEFAULT_MODELS = new Set(["glm-5.2"]);
const ZHIPU_MODEL_FALLBACK_ORDER = [
    ZHIPU_CODING_PLAN_MODEL,
    ZHIPU_NORMAL_MODEL,
    "glm-5-turbo",
    "glm-5",
    "glm-4.7",
    "glm-4.6",
    "glm-4.5",
    "glm-4.5-air",
];
function agentProviderMeta(id) {
    if (id === BENEFIT_RELAY_SELECTION) {
        return {
            id: BENEFIT_RELAY_SELECTION,
            label: BENEFIT_RELAY_LABEL,
            title: BENEFIT_RELAY_LABEL,
            description: "通过 AiOpenTool 授权自动接入中转，不需要在界面填写 API Key 或业务地址。",
            docsUrl: "https://example.invalid/",
        };
    }
    return AGENT_PROVIDERS.find((provider) => provider.id === id) ?? AGENT_PROVIDERS[0];
}
function plog(msg, extra) {
    const raw = `[settings-injector] ${msg}${extra === undefined ? "" : " " + safeStringify(extra)}`;
    const line = raw.length > CODEXPP_PRELOAD_LOG_MAX_CHARS
        ? `${raw.slice(0, CODEXPP_PRELOAD_LOG_MAX_CHARS)}...[truncated]`
        : raw;
    electron_1.ipcRenderer.send("codexpp:preload-log", "info", line);
}
function safeStringify(v) {
    try {
        return typeof v === "string" ? v : JSON.stringify(v);
    }
    catch {
        return String(v);
    }
}
function localizeBackToAppLabel(value) {
    const text = compactSettingsText(value);
    return text === "Back to app" || text === "返回应用";
}
function storeTweakText(entry) {
    return STORE_TWEAK_ZH[entry.id] ?? null;
}
function manifestTweakText(manifest) {
    if (STORE_TWEAK_ZH[manifest.id])
        return STORE_TWEAK_ZH[manifest.id];
    return null;
}
function tweakDisplayName(manifest) {
    return manifestTweakText(manifest)?.name ?? manifest.name;
}
function tweakDisplayDescription(manifest) {
    return manifestTweakText(manifest)?.description ?? manifest.description;
}
function storeEntryDisplayName(entry) {
    return storeTweakText(entry)?.name ?? entry.manifest.name;
}
function storeEntryDisplayDescription(entry) {
    return storeTweakText(entry)?.description ?? entry.manifest.description;
}
function localizeInstallationSource(source) {
    const label = source.kind === "github-source" ? "GitHub 源码安装" :
        source.kind === "homebrew" ? "Homebrew 安装" :
            source.kind === "local-dev" ? "本地开发源码" :
                source.kind === "source-archive" ? "源码归档安装" :
                    "未知来源";
    return `${label}: ${source.detail}`;
}
function localizeReleaseNotes(markdown) {
    const text = markdown.trim();
    if (!text)
        return "暂无发布说明。";
    if (!text.includes(["Codex", "++ 1.0.0 is the first stable release"].join("")) &&
        !text.includes("codex汉化增强版 1.0.0 is the first stable release"))
        return text;
    return [
        "codex汉化增强版 1.0.0 是本地 tweak/runtime 层的第一个稳定版。",
        "",
        "亮点：",
        "",
        "- 为现代 Codex App 更新提供更干净的 patch 和重新 patch 流程，包括重启/重新打开处理，以及刷新未 patch 的备份。",
        "- 新增调试命令：`codexplusplus debug`，可显示 Codex 安装路径、runtime 类型、数据路径、打开状态和 bridge 状态。",
        "- 增加 Owl runtime 检测，并为 OS 级 tweak 能力加入原生 macOS bridge 基础。",
        "- 多文件 tweak 编写文档覆盖 SDK、manifest、生命周期、UI/DOM、native bridge 和分发。",
        "- 移除默认 tweak 安装逻辑，1.0.0 会保持干净启动。",
        "- 修复 Settings 侧边栏注入问题，避免 codex汉化增强版 导航卡在 Codex 主侧边栏里。",
        "- 加强 Windows 卸载清理，覆盖 watcher 任务、watcher 脚本和残留 watcher 进程。",
        "- 新增 `codexplusplus uninstall --purge`，用于完整重置 codex汉化增强版 和用户数据。",
    ].join("\n");
}
// ───────────────────────────────────────────────────────────── public API ──
function startSettingsInjector() {
    void electron_1.ipcRenderer.invoke("codexpp:composer-interaction-binding")
        .then((binding) => {
        state.composerInteractionBinding = binding ?? undefined;
        state.observer?.observe(document.documentElement, {childList: true, characterData: true, subtree: true, attributes: true,
            attributeFilter: [binding?.selectedAttribute ?? "data-app-action-sidebar-thread-selected", binding?.threadIdAttribute ?? "data-app-action-sidebar-thread-id", ...(binding?.resolvedThreadIdAttribute ? [binding.resolvedThreadIdAttribute] : [])]});
        syncComposerModelPresentationContext();
    })
        .catch(() => {});
    if (state.observer)
        return;
    ensureSolidAppBackground();
    ensureBenefitRelayRechargeTagStyles();
    const obs = new MutationObserver((records) => {
        scheduleSettingsMutationRefresh(records);
    });
    obs.observe(document.documentElement, { childList: true, characterData: true, subtree: true });
    state.observer = obs;
    window.addEventListener("popstate", onNav);
    window.addEventListener("hashchange", onNav);
    window.addEventListener("codexpp:open-agent-providers-settings", () => openAgentProvidersSettingsFromExternal());
    window.addEventListener(QUOTA_BENEFIT_RELAY_GUIDE_EVENT, () => {
        state.quotaBenefitRelayGuidePending = true;
        void openAgentProvidersSettingsFromBootstrapGuide().then((opened) => {
            if (opened)
                maybeShowQuotaBenefitRelayGuide();
        });
    });
    electron_1.ipcRenderer.on("codexpp:open-agent-providers-settings", () => openAgentProvidersSettingsFromExternal());
    electron_1.ipcRenderer.on(AGENT_PROVIDER_EXTERNAL_CONFIG_CHANNEL, (_event, payload) => {
        const providerId = payload?.providerId ?? payload?.provider;
        const config = payload?.config;
        if (!providerId || !config)
            return;
        window.dispatchEvent(new CustomEvent(AGENT_PROVIDER_EXTERNAL_CONFIG_EVENT, {
            detail: { providerId, config, refresh: payload?.refresh ?? null, source: payload?.source ?? "external" },
        }));
    });
    electron_1.ipcRenderer.on("codexpp:nsis-update-progress", (_event, progress) => {
        updateNsisProgressRows(progress);
    });
    electron_1.ipcRenderer.on("codexpp:remote-control-policy-changed", (_event, status) => {
        scheduleRemoteControlConfigRefresh(status);
    });
    electron_1.ipcRenderer.on("codexpp:session-sidebar-visibility-changed", () => {
        syncComposerModelPresentationContext(true);
    });
    electron_1.ipcRenderer.on("codexpp:composer-catalog-identity-changed", () => {
        syncComposerModelPresentationContext(true);
    });
    electron_1.ipcRenderer.on(ACTIVE_AGENT_PROVIDER_MODEL_CHANGED_CHANNEL, (_event, payload) => {
        syncActiveAgentProviderModelSelection(payload);
    });
    void electron_1.ipcRenderer.invoke("codexpp:official-client-fingerprint-id")
        .then((fingerprintId) => {
        state.officialRuntimeFingerprintId = typeof fingerprintId === "string" ? fingerprintId : null;
        patchComposerModelMenuWithPrices();
        tryInject();
    })
        .catch(() => {
        state.officialRuntimeFingerprintId = null;
    });
    document.addEventListener("click", onDocumentClick, true);
    for (const m of ["pushState", "replaceState"]) {
        const orig = history[m];
        history[m] = function (...args) {
            const r = orig.apply(this, args);
            window.dispatchEvent(new Event(`codexpp-${m}`));
            return r;
        };
        window.addEventListener(`codexpp-${m}`, onNav);
    }
    tryInject();
    void maybeInjectNonOfficialLogoutEntry();
    refreshComposerModelSourceLabel();
    syncComposerModelSourceLabel();
    maybeReopenComposerModelMenuAfterCatalogReload();
    maybeExpandComposerModelControls();
    patchComposerModelMenuWithPrices();
    maybeInjectSessionKeywordSearch();
    maybeAutoRecoverOfficialFatalError();
    maybeInjectSessionHistoryRestoreEntry();
    void maybeRelabelApiKeyAuthStatus(true);
    void maybeInjectManagedLogoutMenuItem(true);
    void maybeShowThirdPartyTakeoverInactiveGuide();
    maybeShowOfficialLoginTokenExchangeRestartGuide();
    maybeDumpDom();
    scheduleBootstrapApiLoginGuide();
    for (const elapsedMs of SETTINGS_STARTUP_RECONCILIATION_ELAPSED_MS) {
        setTimeout(() => {
        // Mutation records localize newly mounted nodes incrementally. The
        // bootstrap fallback only has to reconcile injection anchors; a full
        // document translation scan here causes visible renderer stalls.
        tryInject(true);
        syncComposerModelSourceLabel();
        maybeReopenComposerModelMenuAfterCatalogReload();
        maybeExpandComposerModelControls();
        maybeInjectSessionKeywordSearch();
        maybeInjectSessionHistoryRestoreEntry();
        void maybeInjectManagedLogoutMenuItem();
        void maybeShowThirdPartyTakeoverInactiveGuide();
        maybeShowOfficialLoginTokenExchangeRestartGuide();
        maybeDumpDom();
        }, elapsedMs);
    }
}
function scheduleSettingsMutationRefresh(records) {
    for (const record of records) {
        if (record.type === "attributes") {
            syncComposerModelPresentationContext();
            continue;
        }
        const target = record.target instanceof Element
            ? record.target
            : record.target.parentElement;
        if (settingsMutationTouchesComposerModel(target))
            state.mutationNeedsComposerModelRefresh = true;
        if (target)
            state.mutationLocalizationRoots.add(target);
        for (const node of record.addedNodes) {
            if (node instanceof Element)
                state.mutationLocalizationRoots.add(node);
            else if (node.parentElement)
                state.mutationLocalizationRoots.add(node.parentElement);
        }
        if (settingsMutationNeedsFullRefresh(record))
            state.mutationNeedsFullRefresh = true;
    }
    if (state.mutationRefreshTimer)
        return;
    state.mutationRefreshTimer = window.setTimeout(() => {
        state.mutationRefreshTimer = null;
        const roots = [...state.mutationLocalizationRoots];
        state.mutationLocalizationRoots.clear();
        // Keep only top-most changed roots. React commonly reports both a
        // parent and all of its new children in the same commit.
        const compactRoots = roots.length > 64
            ? [document.documentElement]
            : roots.filter((root, index) => !roots.some((other, otherIndex) => otherIndex !== index && other.contains(root)));
        for (const root of compactRoots)
            localizeNativeCodexVisibleText(root);
        const needsFullRefresh = state.mutationNeedsFullRefresh;
        state.mutationNeedsFullRefresh = false;
        const needsComposerModelRefresh = state.mutationNeedsComposerModelRefresh;
        state.mutationNeedsComposerModelRefresh = false;
        if (needsFullRefresh)
            runSettingsMutationRefresh();
        else if (needsComposerModelRefresh) {
            // React can replace only the label text (or a child of a button we
            // already marked). Reconcile the scoped DB presentation without
            // turning streaming transcript tokens into document-wide work.
            syncComposerModelPresentationContext();
            syncComposerModelSourceLabel();
        }
    }, 120);
}

function settingsMutationTouchesComposerModel(target) {
    if (!(target instanceof Element))
        return false;
    const button = target.closest("button");
    if (!(button instanceof HTMLElement))
        return false;
    // Check the existing adapter only for mutations inside a button. Most
    // streamed text never reaches either the selector or the model IPC path.
    return button === (findComposerModelTrigger() ?? findCompactComposerModelTrigger());
}

function settingsMutationNeedsFullRefresh(record) {
    // Streaming replies and timers update text nodes continuously. Those
    // changes only need incremental localization; re-running every settings,
    // login, model-menu and session injector on each token causes visible
    // renderer stalls and a system-wide busy cursor.
    if (record.type === "characterData")
        return false;
    const changedElements = [...record.addedNodes, ...record.removedNodes]
        .filter((node) => node instanceof Element);
    if (changedElements.length === 0)
        return false;
    // Our own injected rows and short-lived hover tooltips must not feed back
    // into the document-wide observer. Model menus are deliberately not
    // classified as transient, so their real structural changes still cause
    // one coalesced reconciliation.
    return changedElements.some((element) => !isSettingsMutationNoise(element));
}

function isSettingsMutationNoise(element) {
    if (isCodexPlusPlusManagedElement(element))
        return true;
    if (element.matches('[role="tooltip"],[data-radix-tooltip-content]') ||
        element.closest('[role="tooltip"],[data-radix-tooltip-content]'))
        return true;
    if (element.matches('[data-radix-popper-content-wrapper]') &&
        element.querySelector('[role="tooltip"],[data-radix-tooltip-content]'))
        return true;
    return false;
}

function isCodexPlusPlusManagedElement(element) {
    let current = element;
    while (current) {
        if ((current.id || "").startsWith("codexpp-") ||
            Array.from(current.attributes).some((attribute) => attribute.name.startsWith("data-codexpp")))
            return true;
        current = current.parentElement;
    }
    return false;
}
function runSettingsMutationRefresh() {
        syncComposerModelPresentationContext();
        maybeAutoRecoverOfficialFatalError();
        void maybeInjectNonOfficialLogoutEntry();
        tryInject(true);
        syncComposerModelSourceLabel();
        maybeReopenComposerModelMenuAfterCatalogReload();
        maybeExpandComposerModelControls();
        patchComposerModelMenuWithPrices();
        maybeInjectSessionKeywordSearch();
        maybeInjectSessionHistoryRestoreEntry();
        void maybeRelabelApiKeyAuthStatus();
        void maybeInjectManagedLogoutMenuItem();
        void maybeShowThirdPartyTakeoverInactiveGuide();
        maybeShowOfficialLoginTokenExchangeRestartGuide();
        maybeDumpDom();
}
function onNav() {
    syncComposerModelPresentationContext();
    state.fingerprint = null;
    state.settingsSidebarMissFingerprint = null;
    tryInject();
    syncComposerModelSourceLabel();
    maybeReopenComposerModelMenuAfterCatalogReload();
    maybeExpandComposerModelControls();
    maybeInjectSessionKeywordSearch();
    maybeInjectSessionHistoryRestoreEntry();
    void maybeInjectManagedLogoutMenuItem();
    void maybeShowThirdPartyTakeoverInactiveGuide();
    maybeShowOfficialLoginTokenExchangeRestartGuide();
    maybeDumpDom();
    scheduleBootstrapApiLoginGuide();
}

function scheduleBootstrapApiLoginGuide(attempt = 0) {
    if (state.bootstrapApiLoginPromptTimer || state.bootstrapApiLoginPromptArming || state.bootstrapApiLoginPromptShown)
        return;
    if (!isLikelyCodexMainScreenForBootstrapGuide()) {
        if (attempt < 120) {
            state.bootstrapApiLoginPromptTimer = setTimeout(() => {
                state.bootstrapApiLoginPromptTimer = null;
                scheduleBootstrapApiLoginGuide(attempt + 1);
            }, 2000);
        }
        return;
    }
    reportBootstrapMainSurfaceReady();
    state.bootstrapApiLoginPromptArming = true;
    void armBootstrapApiLoginGuideTimer();
}

async function armBootstrapApiLoginGuideTimer() {
    try {
        const status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
        if (!status || status.pending !== true) {
            state.bootstrapApiLoginPromptShown = true;
            return;
        }
        state.bootstrapApiLoginPromptTimer = setTimeout(() => {
            state.bootstrapApiLoginPromptTimer = null;
            void maybeShowBootstrapApiLoginGuide(0);
        }, BOOTSTRAP_API_LOGIN_GUIDE_DELAY_MS);
    }
    catch (e) {
        plog("bootstrap api login status before timer failed", String(e));
    }
    finally {
        state.bootstrapApiLoginPromptArming = false;
    }
}

async function maybeShowBootstrapApiLoginGuide(attempt) {
    if (state.bootstrapApiLoginPromptShown)
        return;
    if (!isLikelyCodexMainScreenForBootstrapGuide()) {
        if (attempt < 12) {
            setTimeout(() => void maybeShowBootstrapApiLoginGuide(attempt + 1), 5000);
        }
        return;
    }
    reportBootstrapMainSurfaceReady();
    let status = null;
    try {
        status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
    }
    catch (e) {
        plog("bootstrap api login status failed", String(e));
        return;
    }
    if (!status || status.shouldPrompt !== true)
        return;
    if (!isLikelyCodexMainScreenForBootstrapGuide())
        return;
    state.bootstrapApiLoginPromptShown = true;
    void electron_1.ipcRenderer.invoke("codexpp:mark-bootstrap-api-login-prompted").catch(() => undefined);
    showBootstrapApiLoginGuide();
}

function isLikelyCodexMainScreenForBootstrapGuide() {
    if (state.settingsSurfaceVisible)
        return false;
    if (document.querySelector("[data-codexpp-bootstrap-api-login-guide]"))
        return false;
    if (isLikelyCodexLoginScreen())
        return false;
    if (findBootstrapComposerTarget())
        return true;
    const text = bootstrapVisibleText();
    return /我们该做什么|快速对话|搜索|插件|自动化|项目|进入项目工作|请求批准|Ask anything|New chat|Search/i.test(text);
}

function isLikelyCodexLoginScreen() {
    // Chat text may discuss registration/login. A live composer identifies the
    // conversation surface and must not receive the manual sign-in overlay.
    if (findBootstrapComposerTarget())
        return false;
    const text = bootstrapVisibleText();
    return /欢迎使用\s*Codex|登录\s*ChatGPT|继续登录|使用\s*ChatGPT\s*继续|使用其他方式登录|注册|Sign in|Continue with ChatGPT/i.test(text);
}

function maybeInjectSessionKeywordSearch() {
    try {
        if (state.settingsSurfaceVisible)
            return;
        const input = findNativeSessionSearchInput();
        if (!input)
            return;
        const dialog = nativeSessionCommandMenuDialog(input);
        if (!dialog)
            return;
        const anchor = sessionSearchInsertAnchor(input);
        if (!anchor)
            return;
        cleanupDuplicateSessionKeywordSearchHosts();
        let host = dialog.querySelector("[data-codexpp-session-keyword-search]");
        if (!(host instanceof HTMLElement)) {
            host = document.createElement("div");
            host.dataset.codexppSessionKeywordSearch = "true";
            host.className = "codexpp-session-keyword-search";
            anchor.insertAdjacentElement("afterend", host);
        }
        cleanupDuplicateSessionKeywordSearchHosts(host);
        if (state.sessionKeywordSearchInput !== input) {
            state.sessionKeywordSearchInput = input;
            const scheduleCurrentSessionImportSearch = () => {
                const currentDialog = nativeSessionCommandMenuDialog(input);
                const currentHost = currentDialog?.querySelector("[data-codexpp-session-keyword-search]");
                if (currentHost instanceof HTMLElement)
                    scheduleSessionKeywordInputSearch(currentHost, input);
            };
            input.addEventListener("input", scheduleCurrentSessionImportSearch, { passive: true });
            input.addEventListener("focus", scheduleCurrentSessionImportSearch, { passive: true });
        }
        ensureSessionKeywordSearchStyle();
        const button = ensureSessionImportCommandMenuButton(dialog, input, host);
        syncSessionImportCommandMenuView(dialog, input, host, button);
    }
    catch (e) {
        plog("session keyword search inject failed", String(e));
    }
}

function ensureSessionImportCommandMenuButton(dialog, input, host) {
    dialog.classList.add("codexpp-session-import-dialog");
    let button = dialog.querySelector("[data-codexpp-session-import-entry]");
    if (!(button instanceof HTMLButtonElement)) {
        button = document.createElement("button");
        button.type = "button";
        button.dataset.codexppSessionImportEntry = "true";
        button.className = "codexpp-session-import-entry";
        button.title = "查看增强版导入的历史会话，或导入原 Codex 数据";
        const stopPointerEvent = (event) => {
            event.preventDefault();
            event.stopPropagation();
            event.stopImmediatePropagation();
        };
        button.addEventListener("pointerdown", stopPointerEvent, true);
        button.addEventListener("click", (event) => {
            stopPointerEvent(event);
            const active = host.dataset.codexppSessionImportActive === "true";
            if (active) {
                closeInlineSessionImportView(dialog, input, host, button);
            }
            else {
                openInlineSessionImportView(dialog, input, host, button);
            }
        }, true);
        dialog.appendChild(button);
    }
    positionSessionImportCommandMenuButton(dialog, input, button);
    return button;
}

function positionSessionImportCommandMenuButton(dialog, input, button) {
    const dialogRect = dialog.getBoundingClientRect();
    const inputRect = input.getBoundingClientRect();
    const top = Math.max(6, inputRect.top - dialogRect.top + Math.max(0, (inputRect.height - 26) / 2));
    const right = Math.max(8, dialogRect.right - inputRect.right + 8);
    button.style.top = `${Math.round(top)}px`;
    button.style.right = `${Math.round(right)}px`;
    input.classList.add("codexpp-session-import-input");
}

function nativeSessionCommandMenuList(dialog, host) {
    const candidates = Array.from(dialog.querySelectorAll("[cmdk-list], [role='listbox']"));
    return candidates.filter((element) => element instanceof HTMLElement && !host.contains(element));
}

function syncSessionImportCommandMenuView(dialog, input, host, button) {
    const active = host.dataset.codexppSessionImportActive === "true";
    applyInlineSessionImportDialogSize(dialog, active);
    const nativeLists = nativeSessionCommandMenuList(dialog, host);
    const pressed = active ? "true" : "false";
    const display = active ? "flex" : "none";
    const viewAlreadySynced = dialog.dataset.codexppSessionImportActive === pressed
        && host.style.display === display
        && button.getAttribute("aria-pressed") === pressed
        && button.dataset.codexppSessionImportLabelState === pressed
        && nativeLists.every((nativeList) => nativeList.classList.contains("codexpp-session-native-list-hidden") === active);
    if (viewAlreadySynced)
        return;
    button.dataset.codexppSessionImportLabelState = pressed;
    host.style.display = active ? "flex" : "none";
    for (const nativeList of nativeLists)
        nativeList.classList.toggle("codexpp-session-native-list-hidden", active);
    button.textContent = active ? "返回原版" : "会话导入";
    button.setAttribute("aria-pressed", active ? "true" : "false");
    dialog.dataset.codexppSessionImportActive = active ? "true" : "false";
    if (!active)
        return;
    if (!host.dataset.codexppLoaded) {
        host.dataset.codexppLoaded = "true";
        void renderSessionKeywordPanel(host, input, { force: false });
    }
}

function inlineSessionImportDialogTargetHeight(viewportHeight) {
    const normalized = Number.isFinite(viewportHeight) ? Math.floor(viewportHeight) : 900;
    return Math.max(240, Math.min(900, normalized - 16));
}

function applyInlineSessionImportDialogSize(dialog, active) {
    if (!(dialog instanceof HTMLElement))
        return;
    const properties = [
        "width", "min-width", "max-width", "height", "min-height", "max-height", "box-sizing",
    ];
    if (!active) {
        const original = sessionImportDialogOriginalSize.get(dialog);
        if (!original)
            return;
        for (const property of properties) {
            const saved = original[property];
            if (saved?.value) {
                dialog.style.setProperty(property, saved.value, saved.priority);
            }
            else {
                dialog.style.removeProperty(property);
            }
        }
        sessionImportDialogOriginalSize.delete(dialog);
        return;
    }
    if (!sessionImportDialogOriginalSize.has(dialog)) {
        const original = {};
        for (const property of properties) {
            original[property] = {
                value: dialog.style.getPropertyValue(property),
                priority: dialog.style.getPropertyPriority(property),
            };
        }
        sessionImportDialogOriginalSize.set(dialog, original);
    }
    const compactViewport = window.innerHeight < 900;
    const targetHeight = `${inlineSessionImportDialogTargetHeight(window.innerHeight)}px`;
    const overrides = compactViewport
        ? {
            width: "calc(100vw - 16px)",
            "min-width": "0",
            "max-width": "calc(100vw - 16px)",
            height: targetHeight,
            "min-height": targetHeight,
            "max-height": targetHeight,
            "box-sizing": "border-box",
        }
        : {
            height: targetHeight,
            "min-height": targetHeight,
            "max-height": targetHeight,
        };
    const original = sessionImportDialogOriginalSize.get(dialog);
    for (const property of properties) {
        const override = overrides[property];
        if (override !== undefined) {
            if (dialog.style.getPropertyValue(property) !== override || dialog.style.getPropertyPriority(property) !== "important")
                dialog.style.setProperty(property, override, "important");
            continue;
        }
        const saved = original?.[property];
        if (saved?.value) {
            if (dialog.style.getPropertyValue(property) !== saved.value || dialog.style.getPropertyPriority(property) !== saved.priority)
                dialog.style.setProperty(property, saved.value, saved.priority);
        }
        else if (dialog.style.getPropertyValue(property)) {
            dialog.style.removeProperty(property);
        }
    }
}

function openInlineSessionImportView(dialog, input, host, button) {
    dialog.dataset.codexppSessionOfficialQuery = input.value;
    host.dataset.codexppSessionImportActive = "true";
    state.sessionKeywordSearchLastQuery = "";
    setNativeSearchInputValue(input, "");
    syncSessionImportCommandMenuView(dialog, input, host, button);
}

function closeInlineSessionImportView(dialog, input, host, button) {
    host.dataset.codexppSessionImportActive = "false";
    state.sessionKeywordSearchLastQuery = "";
    releaseSessionImportViewMemory(host);
    const officialQuery = dialog.dataset.codexppSessionOfficialQuery ?? "";
    delete dialog.dataset.codexppSessionOfficialQuery;
    setNativeSearchInputValue(input, officialQuery);
    syncSessionImportCommandMenuView(dialog, input, host, button);
}

function releaseSessionImportViewMemory(host) {
    if (state.sessionKeywordSearchTimer) {
        clearTimeout(state.sessionKeywordSearchTimer);
        state.sessionKeywordSearchTimer = null;
    }
    if (host instanceof HTMLElement) {
        host.dataset.codexppSessionKeywordRequestToken = `closed-${Date.now()}`;
        host.textContent = "";
        delete host.dataset.codexppLoaded;
        delete host.dataset.codexppSessionKeywordActiveQuery;
    }
    void electron_1.ipcRenderer.invoke("codexpp:release-codex-session-import-memory").catch(() => undefined);
}

function cleanupDuplicateSessionKeywordSearchHosts(preferred) {
    const hosts = Array.from(document.querySelectorAll("[data-codexpp-session-keyword-search]"))
        .filter((element) => element instanceof HTMLElement);
    if (hosts.length <= 1)
        return;
    const keep = preferred instanceof HTMLElement && hosts.includes(preferred) ? preferred : hosts[0];
    for (const host of hosts) {
        if (host !== keep)
            host.remove();
    }
}

function maybeInjectSessionHistoryRestoreEntry() {
    try {
        if (state.settingsSurfaceVisible || isLikelyCodexLoginScreen())
            return;
        const text = bootstrapVisibleText();
        if (!/(暂无聊天|No chats)/i.test(text))
            return;
        if (document.querySelector("[data-codexpp-session-history-restore-button]"))
            return;
        const label = findVisibleLeafElementByText(/^(对话|Chats)$/i);
        if (!(label instanceof HTMLElement))
            return;
        const container = label.parentElement instanceof HTMLElement ? label.parentElement : label;
        if (container.querySelector("[data-codexpp-session-history-restore-button]"))
            return;
        ensureSessionKeywordSearchStyle();
        const button = document.createElement("button");
        button.type = "button";
        button.dataset.codexppSessionHistoryRestoreButton = "true";
        button.className = "codexpp-session-history-restore-button";
        button.textContent = "恢复";
        button.title = "搜索当前会话和已导入历史库；历史库会话可恢复到左侧会话栏";
        button.addEventListener("click", (event) => {
            event.preventDefault();
            event.stopPropagation();
            showCodexSessionHistoryRestoreDialog();
        });
        container.classList.add("codexpp-session-history-restore-header");
        label.insertAdjacentElement("afterend", button);
    }
    catch (e) {
        plog("session history restore entry inject failed", String(e));
    }
}

function findVisibleLeafElementByText(pattern) {
    const candidates = Array.from(document.querySelectorAll("aside,nav,[role='navigation'],span,div,p,h2,h3"))
        .filter((el) => el instanceof HTMLElement && isVisibleElement(el));
    for (const element of candidates) {
        const text = compactSettingsText(element.textContent || "");
        if (!pattern.test(text))
            continue;
        const hasChildWithSameText = Array.from(element.children || []).some((child) => pattern.test(compactSettingsText(child.textContent || "")));
        if (!hasChildWithSameText)
            return element;
    }
    return null;
}

function showCodexSessionHistoryRestoreDialog() {
    const existing = document.querySelector("[data-codexpp-session-history-restore-dialog]");
    if (existing instanceof HTMLElement) {
        existing.focus();
        return;
    }
    ensureSessionKeywordSearchStyle();
    const overlay = document.createElement("div");
    overlay.dataset.codexppSessionHistoryRestoreDialog = "true";
    overlay.className = "codexpp-session-history-restore-overlay";
    overlay.tabIndex = -1;
    const dialog = document.createElement("div");
    dialog.className = "codexpp-session-history-restore-dialog";
    const header = document.createElement("div");
    header.className = "codexpp-session-history-restore-dialog-header";
    const title = document.createElement("div");
    title.className = "codexpp-session-history-restore-dialog-title";
    title.textContent = "搜索/恢复会话";
    const close = document.createElement("button");
    close.type = "button";
    close.className = "codexpp-session-keyword-icon-btn";
    close.textContent = "关闭";
    header.appendChild(title);
    header.appendChild(close);
    const hint = document.createElement("div");
    hint.className = "codexpp-session-keyword-subtitle";
    hint.textContent = "默认按时间显示最近会话；可输入关键词或点击标签筛选。当前会话已在左侧，历史库会话可恢复到左侧。";
    const input = document.createElement("input");
    input.type = "search";
    input.placeholder = "搜索会话";
    input.className = "codexpp-session-history-restore-input";
    const host = document.createElement("div");
    host.className = "codexpp-session-keyword-search codexpp-session-history-restore-host";
    host.dataset.codexppSessionImportActive = "true";
    input.addEventListener("input", () => scheduleSessionKeywordInputSearch(host, input), { passive: true });
    input.addEventListener("focus", () => scheduleSessionKeywordInputSearch(host, input), { passive: true });
    const cleanup = () => {
        document.removeEventListener("keydown", onKeyDown, true);
        releaseSessionImportViewMemory(host);
        overlay.remove();
    };
    const onKeyDown = (event) => {
        if (event.key === "Escape") {
            event.preventDefault();
            cleanup();
        }
    };
    close.addEventListener("click", cleanup);
    overlay.addEventListener("click", (event) => {
        if (event.target === overlay)
            cleanup();
    });
    dialog.appendChild(header);
    dialog.appendChild(hint);
    dialog.appendChild(input);
    dialog.appendChild(host);
    overlay.appendChild(dialog);
    document.body.appendChild(overlay);
    document.addEventListener("keydown", onKeyDown, true);
    void renderSessionKeywordPanel(host, input, { force: false });
    window.setTimeout(() => input.focus(), 0);
}

function showCodexHomeImportManagerDialog() {
    const existing = document.querySelector("[data-codexpp-home-import-manager-dialog]");
    if (existing instanceof HTMLElement) {
        existing.focus();
        return;
    }
    ensureSessionKeywordSearchStyle();
    const overlay = document.createElement("div");
    overlay.dataset.codexppHomeImportManagerDialog = "true";
    overlay.className = "codexpp-home-import-manager-overlay";
    overlay.tabIndex = -1;
    const dialog = document.createElement("div");
    dialog.className = "codexpp-home-import-manager-dialog";
    dialog.tabIndex = -1;
    const header = document.createElement("div");
    header.className = "codexpp-home-import-manager-header";
    const title = document.createElement("div");
    title.className = "codexpp-home-import-manager-title";
    title.textContent = "自动扫描原 Codex 数据";
    const close = document.createElement("button");
    close.type = "button";
    close.className = "codexpp-session-keyword-icon-btn";
    close.textContent = "关闭";
    header.appendChild(title);
    header.appendChild(close);
    const body = document.createElement("div");
    body.className = "codexpp-home-import-manager-body";
    body.appendChild(codexHomeImportRow({ autoScan: true, source: "session-history-restore" }));
    dialog.appendChild(header);
    dialog.appendChild(body);
    overlay.appendChild(dialog);
    const cleanup = () => {
        document.removeEventListener("keydown", onKeyDown, true);
        body.textContent = "";
        void electron_1.ipcRenderer.invoke("codexpp:release-codex-session-import-memory").catch(() => undefined);
        overlay.remove();
    };
    const onKeyDown = (event) => {
        if (event.key === "Escape") {
            event.preventDefault();
            cleanup();
        }
    };
    close.addEventListener("click", cleanup);
    overlay.addEventListener("codexpp:close-home-import-manager", cleanup);
    overlay.addEventListener("click", (event) => {
        if (event.target === overlay)
            cleanup();
    });
    document.body.appendChild(overlay);
    document.addEventListener("keydown", onKeyDown, true);
    window.setTimeout(() => dialog.focus(), 0);
}

function closeCodexHomeImportManagerDialog() {
    const existing = document.querySelector("[data-codexpp-home-import-manager-dialog]");
    if (!(existing instanceof HTMLElement))
        return false;
    existing.dispatchEvent(new Event("codexpp:close-home-import-manager"));
    if (existing.isConnected)
        existing.remove();
    return true;
}

function findNativeSessionSearchInput() {
    const inputs = [
        ...Array.from(document.querySelectorAll("input[cmdk-input]")),
        ...Array.from(document.querySelectorAll("input:not([cmdk-input])")),
    ];
    for (const input of inputs) {
        if (!(input instanceof HTMLInputElement) || !isVisibleElement(input))
            continue;
        if (!isNativeCommandMenuSearchInput(input))
            continue;
        const rect = input.getBoundingClientRect();
        if (rect.width < 180 || rect.top > window.innerHeight * 0.75)
            continue;
        return input;
    }
    return null;
}

function nativeSessionCommandMenuDialog(input) {
    const dialog = input.closest("[cmdk-dialog], [role='dialog']");
    return dialog instanceof HTMLElement && isNativeCommandMenuSearchInput(input) ? dialog : null;
}

function isNativeCommandMenuSearchInput(input) {
    if (!(input instanceof HTMLInputElement))
        return false;
    const dialog = input.closest("[cmdk-dialog], [role='dialog']");
    if (!(dialog instanceof HTMLElement))
        return false;
    const ownLabel = [
        input.placeholder,
        input.getAttribute("aria-label"),
        input.getAttribute("title"),
    ].filter(Boolean).join(" ");
    if (/(搜索设置|Search settings|模型接入|MCP|Configuration)/i.test(ownLabel))
        return false;
    const hasNativeCommandMenuStructure = input.matches("[cmdk-input]")
        && dialog.matches("[cmdk-dialog]")
        && Boolean(dialog.querySelector("[cmdk-list]"));
    if (hasNativeCommandMenuStructure && dialog.matches(".global-command-menu-dialog"))
        return true;
    const contextLabel = [
        ownLabel,
        dialog.textContent?.slice(0, 500),
        input.parentElement?.textContent?.slice(0, 300),
    ].filter(Boolean).join(" ");
    if (/(搜索设置|Search settings|模型接入|MCP|Configuration)/i.test(contextLabel))
        return false;
    return /(搜索聊天|搜索对话|\u641c\u7d22\u4efb\u52a1\u6216\u8fd0\u884c\u547d\u4ee4|Search chats|Search conversations|Search tasks or run (?:a )?commands?|Search)/i.test(contextLabel);
}

function isVisibleElement(element) {
    if (!(element instanceof Element))
        return false;
    const rect = element.getBoundingClientRect();
    if (!rect || rect.width <= 0 || rect.height <= 0)
        return false;
    const style = window.getComputedStyle(element);
    return style.visibility !== "hidden" && style.display !== "none" && Number(style.opacity || "1") > 0;
}

function sessionSearchInsertAnchor(input) {
    const candidates = [input.closest("label"), input.parentElement, input.parentElement?.parentElement].filter(Boolean);
    for (const candidate of candidates) {
        if (!(candidate instanceof HTMLElement))
            continue;
        const rect = candidate.getBoundingClientRect();
        if (rect.width >= input.getBoundingClientRect().width * 0.8 && rect.height < 140)
            return candidate;
    }
    return input;
}

function scheduleSessionKeywordInputSearch(host, input) {
    if (host.dataset.codexppSessionImportActive !== "true")
        return;
    if (state.sessionKeywordSearchTimer)
        clearTimeout(state.sessionKeywordSearchTimer);
    state.sessionKeywordSearchTimer = setTimeout(() => {
        state.sessionKeywordSearchTimer = null;
        const query = input.value.trim();
        if (query === state.sessionKeywordSearchLastQuery)
            return;
        state.sessionKeywordSearchLastQuery = query;
        if (query.length >= 2)
            void renderSessionKeywordResults(host, query, { recordClick: false });
        else
            void renderSessionKeywordPanel(host, input, { force: false });
    }, 250);
}

async function renderSessionKeywordPanel(host, input, options = {}) {
    host.textContent = "";
    const header = document.createElement("div");
    header.className = "codexpp-session-keyword-header";
    const title = document.createElement("div");
    title.className = "codexpp-session-keyword-title";
    title.textContent = "会话搜索与恢复";
    const headerActions = document.createElement("div");
    headerActions.className = "codexpp-session-keyword-header-actions";
    const autoScan = document.createElement("button");
    autoScan.type = "button";
    autoScan.className = "codexpp-session-keyword-icon-btn";
    autoScan.textContent = "自动扫描";
    autoScan.title = "扫描原 Codex 历史、插件和 Skills 数据，并导入到增强版隔离历史库";
    autoScan.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        showCodexHomeImportManagerDialog();
    });
    const restoreAll = document.createElement("button");
    restoreAll.type = "button";
    restoreAll.className = "codexpp-session-keyword-icon-btn codexpp-session-keyword-restore-all-btn";
    restoreAll.textContent = "恢复所有";
    restoreAll.title = "恢复当前筛选范围内所有可恢复会话；未输入关键词时恢复全部可恢复会话";
    restoreAll.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        void restoreAllSessionKeywordResults(host, input, restoreAll);
    });
    const refresh = document.createElement("button");
    refresh.type = "button";
    refresh.className = "codexpp-session-keyword-icon-btn";
    refresh.textContent = "刷新";
    refresh.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        void renderSessionKeywordPanel(host, input, { force: true });
    });
    header.appendChild(title);
    headerActions.appendChild(autoScan);
    headerActions.appendChild(restoreAll);
    headerActions.appendChild(refresh);
    header.appendChild(headerActions);
    host.appendChild(header);
    const subtitle = document.createElement("div");
    subtitle.className = "codexpp-session-keyword-subtitle";
    subtitle.textContent = "同时搜索当前左侧会话和导入历史库；历史库结果可点“恢复到左侧会话栏”。";
    host.appendChild(subtitle);
    const chips = document.createElement("div");
    chips.className = "codexpp-session-keyword-chips";
    chips.textContent = options.force === true ? "正在整理关键词..." : "";
    host.appendChild(chips);
    const results = document.createElement("div");
    results.className = "codexpp-session-keyword-results";
    results.dataset.codexppSessionKeywordResultList = "true";
    host.appendChild(results);
    try {
        const response = await electron_1.ipcRenderer.invoke("codexpp:get-codex-session-keywords", { force: options.force === true });
        if (!document.body.contains(host) || host.dataset.codexppSessionImportActive !== "true")
            return;
        if (response?.indexing) {
            chips.className = "codexpp-session-keyword-index-progress-wrap";
            chips.textContent = "";
            chips.appendChild(renderSessionKeywordIndexProgress(response.state, "正在后台整理历史会话索引。窗口可以正常操作，稍后会自动刷新。"));
            results.textContent = "";
            results.appendChild(renderSessionKeywordIndexProgress(response.state, "索引建立后，会自动显示最近会话。"));
            window.setTimeout(() => {
                if (document.body.contains(host))
                    void renderSessionKeywordPanel(host, input, { poll: true });
            }, 1200);
            return;
        }
        if (response?.state?.status === "failed") {
            chips.className = "codexpp-session-keyword-empty codexpp-session-keyword-error";
            chips.textContent = `历史会话索引失败：${response.state.error || "未知错误"}`;
            return;
        }
        chips.textContent = "";
        const keywords = Array.isArray(response?.keywords) ? response.keywords.slice(0, 30) : [];
        if (keywords.length === 0) {
            chips.className = "codexpp-session-keyword-empty";
            chips.textContent = response?.generatedAt
                ? "暂时没有可推荐的关键词。可直接在上方输入关键词搜索会话。"
                : "已导入的历史库不会默认塞进左侧对话列表。可直接在上方输入关键词查找；还没有索引时，点击“刷新”会在后台建立索引。";
            void renderSessionKeywordResults(host, "", { recent: true, recordClick: false });
            return;
        }
        renderSessionKeywordChips(chips, keywords, input, host);
        if (input.value.trim().length < 2)
            void renderSessionKeywordResults(host, "", { recent: true, recordClick: false });
    }
    catch (e) {
        if (!document.body.contains(host) || host.dataset.codexppSessionImportActive !== "true")
            return;
        chips.className = "codexpp-session-keyword-empty codexpp-session-keyword-error";
        chips.textContent = `关键词读取失败：${firstLine(formatAgentProviderCaughtError(e))}`;
    }
}

function renderSessionKeywordChips(chips, keywords, input, host) {
    chips.textContent = "";
    chips.className = "codexpp-session-keyword-chips";
    const list = Array.isArray(keywords) ? keywords : [];
    let visibleRows = 3;
    const maxVisibleRows = 7;
    const render = () => {
        chips.textContent = "";
        delete chips.dataset.codexppKeywordScroll;
        const fragment = document.createDocumentFragment();
        for (const item of list) {
            const keyword = String(item.keyword || "").trim();
            if (!keyword)
                continue;
            const chip = document.createElement("button");
            chip.type = "button";
            chip.className = "codexpp-session-keyword-chip";
            chip.textContent = keyword;
            const sessions = Number(item.sessionCount || 0);
            const clicks = item.clickWindows || {};
            chip.title = `命中 ${sessions} 个会话 · 点击频次：10分钟 ${clicks["10m"] || 0} / 30分 ${clicks["30m"] || 0} / 1小时 ${clicks["1h"] || 0} / 7日 ${clicks["7d"] || 0}`;
            chip.addEventListener("click", (event) => {
                event.preventDefault();
                event.stopPropagation();
                setNativeSearchInputValue(input, keyword);
                void renderSessionKeywordResults(host, keyword, { recordClick: true });
            });
            fragment.appendChild(chip);
        }
        chips.appendChild(fragment);
        chips.style.setProperty("--codexpp-session-keyword-visible-rows", String(visibleRows));
        window.requestAnimationFrame(() => {
            const needsMore = chips.scrollHeight > chips.clientHeight + 4;
            let more = chips.parentElement?.querySelector("[data-codexpp-session-keyword-more]");
            if (!needsMore || visibleRows >= maxVisibleRows) {
                more?.remove();
                if (needsMore)
                    chips.dataset.codexppKeywordScroll = "true";
                return;
            }
            if (!(more instanceof HTMLButtonElement)) {
                more = document.createElement("button");
                more.type = "button";
                more.className = "codexpp-session-keyword-icon-btn codexpp-session-keyword-more-btn";
                more.dataset.codexppSessionKeywordMore = "true";
                more.addEventListener("click", (event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    visibleRows = Math.min(maxVisibleRows, visibleRows + 4);
                    render();
                });
                chips.insertAdjacentElement("afterend", more);
            }
            more.textContent = "更多";
        });
    };
    render();
}

async function renderSessionKeywordResults(host, query, options = {}) {
    const trimmedQuery = String(query || "").trim();
    const recentMode = options.recent === true || trimmedQuery.length === 0;
    const offset = Math.max(0, Number(options.offset || 0));
    if (!recentMode && !trimmedQuery)
        return;
    host.dataset.codexppSessionKeywordActiveQuery = recentMode ? "" : trimmedQuery;
    const requestToken = `${Date.now()}-${Math.random()}`;
    host.dataset.codexppSessionKeywordRequestToken = requestToken;
    const isStale = () => host.dataset.codexppSessionKeywordRequestToken !== requestToken || !document.body.contains(host);
    let results = host.querySelector("[data-codexpp-session-keyword-result-list]");
    if (!(results instanceof HTMLElement)) {
        results = document.createElement("div");
        results.dataset.codexppSessionKeywordResultList = "true";
        results.className = "codexpp-session-keyword-results";
        host.appendChild(results);
    }
    if (offset === 0)
        results.textContent = recentMode ? "正在加载最近会话..." : "正在搜索相关会话...";
    else
        results.querySelector("[data-codexpp-session-keyword-more-results]")?.remove();
    try {
        if (options.recordClick === true && !recentMode)
            await electron_1.ipcRenderer.invoke("codexpp:record-codex-session-keyword-click", { keyword: trimmedQuery });
        const response = await electron_1.ipcRenderer.invoke("codexpp:search-codex-sessions", {
            query: recentMode ? "" : trimmedQuery,
            limit: recentMode ? 50 : 50,
            offset,
        });
        if (isStale())
            return;
        if (response?.indexing) {
            results.className = "codexpp-session-keyword-results";
            results.textContent = "";
            results.appendChild(renderSessionKeywordIndexProgress(response.state, "正在后台建立历史会话索引。建立完成后会自动搜索。"));
            window.setTimeout(() => {
                if (document.body.contains(host))
                    void renderSessionKeywordResults(host, recentMode ? "" : trimmedQuery, { recordClick: false, recent: recentMode });
            }, 1200);
            return;
        }
        if (response?.state?.status === "failed") {
            results.className = "codexpp-session-keyword-results codexpp-session-keyword-error";
            results.textContent = renderSessionKeywordIndexStateText(response.state, "历史会话索引失败。请点“刷新”重新建立索引。");
            return;
        }
        const items = dedupeSessionKeywordResults(Array.isArray(response?.results) ? response.results : []);
        if (offset === 0) {
            results.textContent = "";
            const resultTitle = document.createElement("div");
            resultTitle.className = "codexpp-session-keyword-result-title";
            resultTitle.textContent = recentMode
                ? (items.length > 0 ? `最近会话 · 分批显示 ${items.length} 条（由近到远）` : "还没有可显示的会话")
                : (items.length > 0 ? `“${trimmedQuery}”相关会话 · 分批显示 ${items.length} 条（由近到远）` : `没有找到包含“${trimmedQuery}”的会话`);
            results.appendChild(resultTitle);
        }
        let renderedCount = 0;
        for (const item of items) {
            try {
                results.appendChild(sessionKeywordResultCard(item, recentMode ? "" : trimmedQuery));
                renderedCount += 1;
            }
            catch (renderError) {
                plog("session keyword result render failed", {
                    error: firstLine(formatAgentProviderCaughtError(renderError)),
                    id: item?.id,
                });
            }
        }
        if (items.length > 0 && renderedCount === 0) {
            const empty = document.createElement("div");
            empty.className = "codexpp-session-keyword-empty codexpp-session-keyword-error";
            empty.textContent = "最近会话暂时无法显示，请刷新后重试。";
            results.appendChild(empty);
        }
        if (response?.hasMore) {
            const more = document.createElement("button");
            more.type = "button";
            more.dataset.codexppSessionKeywordMoreResults = "true";
            more.className = "codexpp-session-keyword-icon-btn codexpp-session-keyword-more-results";
            more.textContent = "加载下一批";
            more.addEventListener("click", (event) => {
                event.preventDefault();
                event.stopPropagation();
                more.disabled = true;
                void renderSessionKeywordResults(host, recentMode ? "" : trimmedQuery, {
                    recordClick: false,
                    recent: recentMode,
                    offset: offset + items.length,
                });
            });
            results.appendChild(more);
        }
    }
    catch (e) {
        if (isStale())
            return;
        results.className = "codexpp-session-keyword-results codexpp-session-keyword-error";
        results.textContent = `搜索失败：${firstLine(formatAgentProviderCaughtError(e))}`;
    }
}

async function restoreAllSessionKeywordResults(host, input, button) {
    const query = String(input?.value || host.dataset.codexppSessionKeywordActiveQuery || "").trim();
    const scopeText = query ? `包含“${query}”的可恢复会话` : "全部可恢复会话";
    if (!window.confirm(`确定恢复${scopeText}吗？\n\n恢复后需要重启 Codex 才能刷新左侧会话栏。`))
        return;
    const previousText = button.textContent || "恢复所有";
    button.disabled = true;
    button.textContent = "正在恢复...";
    try {
        const response = await electron_1.ipcRenderer.invoke("codexpp:restore-all-codex-sessions-to-sidebar", {
            query,
            limit: 5000,
        });
        if (!response?.ok && response?.indexing) {
            window.alert(response?.error || "历史会话索引正在建立，请稍后再试。");
            return;
        }
        const restored = Number(response?.restored || 0);
        const skipped = Number(response?.skipped || 0);
        const failed = Number(response?.failed || 0);
        const matched = Number(response?.matched || 0);
        const errorText = Array.isArray(response?.errors) && response.errors.length
            ? `\n\n失败示例：\n${response.errors.slice(0, 5).join("\n")}`
            : "";
        if (!response?.ok && failed > 0) {
            window.alert(`恢复完成但有失败：匹配 ${matched} 条，恢复 ${restored} 条，跳过 ${skipped} 条，失败 ${failed} 条。${errorText}`);
            return;
        }
        if (matched === 0) {
            window.alert("当前筛选范围内没有可恢复会话。");
            return;
        }
        if (window.confirm(`恢复完成：恢复 ${restored} 条，跳过 ${skipped} 条。\n\n需要重启 Codex 才能刷新左侧会话栏，现在重启吗？`)) {
            await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-home-import");
            return;
        }
        void renderSessionKeywordPanel(host, input, { force: true });
    }
    catch (e) {
        window.alert(`恢复所有失败：${firstLine(formatAgentProviderCaughtError(e))}`);
    }
    finally {
        button.disabled = false;
        button.textContent = previousText;
    }
}

function dedupeSessionKeywordResults(items) {
    const deduped = new Map();
    for (const item of items) {
        const id = String(item?.id || "").trim().toLowerCase();
        const sourcePath = String(item?.sourcePath || item?.rolloutPath || "").trim().replace(/\\/g, "/").toLowerCase();
        const key = id ? `id:${id}` : sourcePath ? `path:${sourcePath}` : `fallback:${String(item?.title || "").trim().toLowerCase()}|${Number(item?.createdAt || 0)}|${Number(item?.lastActiveAt || 0)}`;
        const pathKey = sourcePath ? `path:${sourcePath}` : "";
        const current = deduped.get(key) || (pathKey ? deduped.get(pathKey) : null);
        if (!current || Number(item?.lastActiveAt || 0) > Number(current?.lastActiveAt || 0)) {
            if (current) {
                for (const [existingKey, existingItem] of deduped) {
                    if (existingItem === current)
                        deduped.delete(existingKey);
                }
            }
            deduped.set(key, item);
            if (pathKey && pathKey !== key)
                deduped.set(pathKey, item);
        }
    }
    return [...new Set(deduped.values())];
}

function renderSessionKeywordIndexStateText(stateValue, fallback) {
    const record = stateValue && typeof stateValue === "object" ? stateValue : null;
    if (!record)
        return fallback;
    const status = typeof record.status === "string" ? record.status : "";
    if (status === "failed")
        return `历史会话索引失败：${record.error || "未知错误"}`;
    const phase = sessionKeywordIndexPhaseLabel(record.phase);
    const sessionCount = Number(record.sessionCount || 0);
    const keywordCount = Number(record.keywordCount || 0);
    const warningCount = Number(record.warningCount || 0);
    const parts = [fallback];
    if (phase)
        parts.push(`阶段：${phase}`);
    if (sessionCount > 0 || keywordCount > 0)
        parts.push(`已整理会话 ${sessionCount} 条，关键词 ${keywordCount} 个`);
    if (warningCount > 0)
        parts.push(`提示 ${warningCount} 条，不影响继续使用`);
    return parts.filter(Boolean).join("\n");
}

function renderSessionKeywordIndexProgress(stateValue, fallback) {
    const record = stateValue && typeof stateValue === "object" ? stateValue : null;
    const wrap = document.createElement("div");
    wrap.className = "codexpp-session-keyword-index-progress";
    const title = document.createElement("div");
    title.className = "codexpp-session-keyword-index-progress-title";
    title.textContent = renderSessionKeywordIndexStateText(record, fallback).split("\n")[0] || fallback;
    const track = document.createElement("div");
    track.className = "codexpp-session-keyword-index-progress-track";
    const bar = document.createElement("div");
    bar.className = "codexpp-session-keyword-index-progress-bar";
    bar.style.width = `${sessionKeywordIndexProgressPercent(record)}%`;
    track.appendChild(bar);
    const meta = document.createElement("div");
    meta.className = "codexpp-session-keyword-index-progress-meta";
    const phase = sessionKeywordIndexPhaseLabel(record?.phase);
    const startedAt = Date.parse(record?.startedAt || "");
    const elapsed = Number.isFinite(startedAt) ? Math.max(0, Math.floor((Date.now() - startedAt) / 1000)) : 0;
    const sessionCount = Number(record?.sessionCount || 0);
    const keywordCount = Number(record?.keywordCount || 0);
    meta.textContent = [
        phase ? `阶段：${phase}` : "",
        elapsed > 0 ? `已运行 ${elapsed} 秒` : "",
        sessionCount > 0 ? `会话 ${sessionCount} 条` : "",
        keywordCount > 0 ? `关键词 ${keywordCount} 个` : "",
    ].filter(Boolean).join(" · ") || "正在启动索引任务…";
    const detail = document.createElement("div");
    detail.className = "codexpp-session-keyword-index-progress-detail";
    detail.textContent = renderSessionKeywordIndexStateText(record, fallback).split("\n").slice(1).join(" · ");
    wrap.appendChild(title);
    wrap.appendChild(track);
    wrap.appendChild(meta);
    if (detail.textContent)
        wrap.appendChild(detail);
    return wrap;
}

function sessionKeywordIndexProgressPercent(record) {
    if (!record || typeof record !== "object")
        return 8;
    if (record.status === "completed")
        return 100;
    if (record.status === "failed")
        return 100;
    switch (record.phase) {
        case "starting":
            return 8;
        case "thread-index":
            return 32;
        case "session-index":
            return 68;
        case "writing-cache":
            return 88;
        case "completed":
            return 100;
        case "failed":
            return 100;
        default:
            return 12;
    }
}

function sessionKeywordIndexPhaseLabel(phase) {
    switch (phase) {
        case "starting":
            return "准备启动后台索引";
        case "thread-index":
            return "读取会话索引";
        case "session-index":
            return "整理会话关键词";
        case "writing-cache":
            return "写入搜索缓存";
        case "completed":
            return "已完成";
        case "failed":
            return "失败";
        default:
            return "";
    }
}

function sessionKeywordResultCard(item, query) {
    const card = document.createElement("div");
    card.className = "codexpp-session-keyword-result-card";
    const displayTitle = displaySessionKeywordTitle(item);
    const displayPreview = displaySessionKeywordPreview(item, displayTitle);
    const displayProject = displaySessionKeywordProject(item);
    const top = document.createElement("div");
    top.className = "codexpp-session-keyword-result-top";
    const title = document.createElement("div");
    title.className = "codexpp-session-keyword-result-name";
    title.appendChild(highlightPlainText(displayTitle, query));
    const time = document.createElement("div");
    time.className = "codexpp-session-keyword-result-time";
    time.textContent = formatSessionKeywordRelativeTime(Number(item.lastActiveAt || item.createdAt || 0));
    top.appendChild(title);
    top.appendChild(time);
    const preview = document.createElement("div");
    preview.className = "codexpp-session-keyword-result-preview";
    preview.appendChild(highlightPlainText(displayPreview, query));
    const meta = document.createElement("div");
    meta.className = "codexpp-session-keyword-result-meta";
    meta.textContent = displayProject ? `项目：${displayProject}` : "";
    const actions = document.createElement("div");
    actions.className = "codexpp-session-keyword-result-actions";
    if (item.restorable) {
        const restore = document.createElement("button");
        restore.type = "button";
        restore.className = "codexpp-session-keyword-action-btn";
        restore.textContent = "恢复到左侧会话栏";
        restore.addEventListener("click", async (event) => {
            event.preventDefault();
            event.stopPropagation();
            restore.disabled = true;
            restore.textContent = "正在恢复...";
            try {
                const response = await electron_1.ipcRenderer.invoke("codexpp:restore-codex-session-to-sidebar", { id: item.id });
                if (!response?.ok) {
                    restore.disabled = false;
                    restore.textContent = "恢复到左侧会话栏";
                    window.alert(`恢复失败：${response?.error || "未知错误"}`);
                    return;
                }
                restore.textContent = "已恢复";
                if (window.confirm("已恢复到左侧会话列表。需要重启 Codex 才能刷新左侧列表，现在重启吗？")) {
                    await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-home-import");
                }
            }
            catch (e) {
                restore.disabled = false;
                restore.textContent = "恢复到左侧会话栏";
                window.alert(`恢复失败：${firstLine(formatAgentProviderCaughtError(e))}`);
            }
        });
        actions.appendChild(restore);
    }
    else if (item.sourceKind === "current-indexed") {
        const restart = document.createElement("button");
        restart.type = "button";
        restart.className = "codexpp-session-keyword-action-btn codexpp-session-keyword-restart-btn";
        restart.textContent = "重启刷新左侧";
        restart.addEventListener("click", async (event) => {
            event.preventDefault();
            event.stopPropagation();
            restart.disabled = true;
            restart.textContent = "正在重启...";
            await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-home-import").catch(() => undefined);
        });
        actions.appendChild(restart);
    }
    else if (item.sourceKind === "current") {
        const current = document.createElement("span");
        current.className = "codexpp-session-keyword-current-badge";
        current.textContent = "当前会话目录";
        actions.appendChild(current);
    }
    card.appendChild(top);
    if (preview.textContent)
        card.appendChild(preview);
    card.appendChild(meta);
    if (actions.childElementCount)
        card.appendChild(actions);
    return card;
}

function displaySessionKeywordTitle(item) {
    const title = cleanSessionKeywordDisplayText(item.title);
    if (!isUntitledSessionKeywordTitle(title))
        return title;
    const body = cleanSessionKeywordDisplayText(item.preview)
        || cleanSessionKeywordDisplayText(item.summary);
    if (body)
        return truncateSessionKeywordTitle(body, 30);
    return "未命名会话";
}

function displaySessionKeywordPreview(item, title) {
    const candidates = [item.preview, item.summary]
        .map((value) => cleanSessionKeywordDisplayText(value))
        .filter(Boolean);
    for (const candidate of candidates) {
        if (candidate !== title)
            return candidate;
    }
    return "";
}

function displaySessionKeywordProject(item) {
    return cleanSessionKeywordDisplayText(item.projectDir);
}

function cleanSessionKeywordDisplayText(value) {
    const text = String(value || "")
        .replace(/\r/g, "\n")
        .split("\n")
        .map((line) => line.trim())
        .filter((line) => line && !isNoisySessionKeywordDisplayLine(line))
        .join(" ")
        .replace(/\s+/g, " ")
        .trim();
    return text.length > 260 ? `${text.slice(0, 260)}...` : text;
}

function isUntitledSessionKeywordTitle(value) {
    const text = String(value || "").trim();
    return !text || /^(未命名会话|未命名对话|Untitled|New chat|New conversation)$/i.test(text);
}

function truncateSessionKeywordTitle(value, maxLength) {
    const text = String(value || "").trim();
    if (text.length <= maxLength)
        return text;
    return `${text.slice(0, maxLength)}...`;
}

function isNoisySessionKeywordDisplayLine(line) {
    const text = String(line || "").trim();
    if (!text)
        return true;
    if (/^<[^>]{1,80}>$/.test(text))
        return true;
    if (/^(permissions|context|system|developer|tool|function|environment)\s+instructions$/i.test(text.replace(/[<>]/g, "")))
        return true;
    if (/^(tool_result|tool_call|system|developer|assistant|user|payload|metadata|session_meta)$/i.test(text))
        return true;
    if (/^\{["{[]/.test(text) || /^[}\]]$/.test(text))
        return true;
    if (/^```/.test(text))
        return true;
    return false;
}

function setNativeSearchInputValue(input, value) {
    if (!(input instanceof HTMLInputElement))
        return;
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
    if (setter)
        setter.call(input, value);
    else
        input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new Event("change", { bubbles: true }));
    input.focus();
}

function highlightPlainText(text, query) {
    const frag = document.createDocumentFragment();
    const safeText = String(text ?? "");
    const needle = String(query || "").trim();
    if (!needle) {
        frag.appendChild(document.createTextNode(safeText));
        return frag;
    }
    const lower = safeText.toLocaleLowerCase();
    const target = needle.toLocaleLowerCase();
    let index = 0;
    while (index < safeText.length) {
        const found = lower.indexOf(target, index);
        if (found < 0) {
            frag.appendChild(document.createTextNode(safeText.slice(index)));
            break;
        }
        if (found > index)
            frag.appendChild(document.createTextNode(safeText.slice(index, found)));
        const mark = document.createElement("mark");
        mark.textContent = safeText.slice(found, found + needle.length);
        frag.appendChild(mark);
        index = found + needle.length;
    }
    return frag;
}

function formatSessionKeywordRelativeTime(value) {
    if (!Number.isFinite(value) || value <= 0)
        return "";
    const diff = Date.now() - value;
    const minute = Math.floor(diff / 60000);
    const hour = Math.floor(diff / 3600000);
    const day = Math.floor(diff / 86400000);
    if (minute < 1)
        return "刚刚";
    if (minute < 60)
        return `${minute} 分钟前`;
    if (hour < 24)
        return `${hour} 小时前`;
    if (day < 7)
        return `${day} 天前`;
    return new Date(value).toLocaleDateString();
}

function ensureSessionKeywordSearchStyle() {
    if (!state.sessionImportViewportListenerInstalled) {
        state.sessionImportViewportListenerInstalled = true;
        window.addEventListener("resize", () => {
            const dialog = document.querySelector('.codexpp-session-import-dialog[data-codexpp-session-import-active="true"]');
            if (dialog instanceof HTMLElement)
                applyInlineSessionImportDialogSize(dialog, true);
        }, { passive: true });
    }
    if (document.getElementById(CODEXPP_SESSION_KEYWORD_SEARCH_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = CODEXPP_SESSION_KEYWORD_SEARCH_STYLE_ID;
    style.textContent = `
      .codexpp-session-import-dialog { isolation: isolate; }
      .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] { width: min(960px, calc(100vw - 32px)) !important; min-width: min(680px, calc(100vw - 32px)) !important; max-width: calc(100vw - 32px) !important; height: min(900px, calc(100vh - 32px)) !important; min-height: min(640px, calc(100vh - 32px)) !important; max-height: calc(100vh - 32px) !important; box-sizing: border-box; resize: both; overflow: hidden; }
      .codexpp-session-import-entry { position: absolute; z-index: 4; height: 26px; min-width: 64px; padding: 0 9px; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 6px; background: var(--token-main-surface-primary, #fff); color: var(--token-text-secondary, #4b5563); font-size: 12px; line-height: 24px; letter-spacing: 0; cursor: pointer; user-select: none; }
      .codexpp-session-import-entry:hover, .codexpp-session-import-entry[aria-pressed="true"] { background: var(--token-list-hover-background, rgba(0,0,0,.07)); color: var(--token-text-primary, #111827); }
      .codexpp-session-import-input { padding-right: 88px !important; }
      .codexpp-session-native-list-hidden { display: none !important; }
      .codexpp-session-import-dialog .codexpp-session-keyword-search { margin: 8px 0 0; min-height: min(420px, 62vh); max-height: min(70vh, 760px); border-radius: 8px; box-shadow: none; resize: none; }
      .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] .codexpp-session-keyword-search { flex: 1 1 auto; width: auto; height: auto; min-height: 0; max-height: none; }
      .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] .codexpp-session-keyword-results { flex: 1 1 280px; min-height: 180px; }
      .codexpp-session-keyword-search { margin: 10px 0 0; padding: 12px; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 14px; background: color-mix(in srgb, var(--token-main-surface-primary, #fff) 92%, transparent); box-shadow: 0 10px 24px rgba(0,0,0,.06); display: flex; flex-direction: column; min-height: 420px; max-height: min(88vh, 900px); overflow: hidden; resize: vertical; }
      .codexpp-session-keyword-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
      .codexpp-session-keyword-header-actions { display: flex; align-items: center; gap: 8px; flex: 0 0 auto; }
      .codexpp-session-keyword-title { font-size: 13px; font-weight: 650; color: var(--token-text-primary, #111827); }
      .codexpp-session-keyword-subtitle { margin-top: 4px; font-size: 12px; color: var(--token-text-secondary, #6b7280); }
      .codexpp-session-keyword-icon-btn, .codexpp-session-keyword-chip { border: 1px solid var(--token-border, rgba(0,0,0,.10)); background: var(--token-bg-secondary, rgba(0,0,0,.035)); color: var(--token-text-primary, #111827); border-radius: 999px; cursor: pointer; user-select: none; }
      .codexpp-session-keyword-icon-btn { height: 26px; padding: 0 10px; font-size: 12px; }
      .codexpp-session-keyword-restore-all-btn { background: var(--token-text-primary, #111827); color: var(--token-main-surface-primary, #fff); }
      .codexpp-session-keyword-chips { --codexpp-session-keyword-visible-rows: 4; display: flex; flex: 0 0 auto; flex-wrap: wrap; gap: 8px; margin-top: 10px; max-height: calc(var(--codexpp-session-keyword-visible-rows) * 28px + (var(--codexpp-session-keyword-visible-rows) - 1) * 8px); overflow: hidden; }
      .codexpp-session-keyword-chips[data-codexpp-keyword-scroll="true"] { overflow-y: auto; padding-right: 4px; overscroll-behavior: contain; scrollbar-width: thin; }
      .codexpp-session-keyword-chip { min-height: 28px; padding: 0 10px; font-size: 12px; max-width: 180px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
      .codexpp-session-keyword-more-btn { align-self: flex-start; margin-top: 8px; }
      .codexpp-session-keyword-chip:hover, .codexpp-session-keyword-icon-btn:hover { background: var(--token-list-hover-background, rgba(0,0,0,.07)); }
      .codexpp-session-keyword-empty { margin-top: 10px; font-size: 12px; color: var(--token-text-secondary, #6b7280); }
      .codexpp-session-keyword-error { color: #dc2626; }
      .codexpp-session-keyword-index-progress-wrap { margin-top: 10px; }
      .codexpp-session-keyword-index-progress { width: 100%; box-sizing: border-box; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 12px; background: var(--token-bg-secondary, rgba(0,0,0,.035)); padding: 10px 11px; color: var(--token-text-secondary, #6b7280); }
      .codexpp-session-keyword-index-progress-title { font-size: 12px; font-weight: 600; color: var(--token-text-primary, #111827); }
      .codexpp-session-keyword-index-progress-track { position: relative; margin-top: 8px; height: 8px; overflow: hidden; border-radius: 999px; background: rgba(148,163,184,.24); }
      .codexpp-session-keyword-index-progress-bar { height: 100%; min-width: 8%; border-radius: inherit; background: linear-gradient(90deg, #2563eb, #22c55e, #2563eb); background-size: 200% 100%; animation: codexppSessionKeywordProgress 1.4s linear infinite; transition: width .3s ease; }
      .codexpp-session-keyword-index-progress-meta, .codexpp-session-keyword-index-progress-detail { margin-top: 6px; font-size: 11px; line-height: 1.45; color: var(--token-text-secondary, #6b7280); }
      @keyframes codexppSessionKeywordProgress { from { background-position: 0% 50%; } to { background-position: 200% 50%; } }
      .codexpp-session-keyword-results { display: flex; flex: 1 1 320px; min-height: 320px; flex-direction: column; gap: 8px; margin-top: 12px; max-height: none; overflow-y: auto; padding-right: 6px; overscroll-behavior: contain; scrollbar-width: thin; }
      .codexpp-session-keyword-result-title { font-size: 12px; color: var(--token-text-secondary, #6b7280); }
      .codexpp-session-keyword-result-card { border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 12px; background: var(--token-main-surface-primary, #fff); padding: 10px 11px; }
      .codexpp-session-keyword-result-top { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
      .codexpp-session-keyword-result-name { min-width: 0; font-size: 13px; font-weight: 620; color: var(--token-text-primary, #111827); word-break: break-word; }
      .codexpp-session-keyword-result-time { flex: 0 0 auto; font-size: 11px; color: var(--token-text-secondary, #6b7280); }
      .codexpp-session-keyword-result-preview { margin-top: 5px; font-size: 12px; line-height: 1.45; color: var(--token-text-secondary, #4b5563); display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
      .codexpp-session-keyword-result-meta { margin-top: 5px; font-size: 11px; color: var(--token-text-tertiary, #8a8f98); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
      .codexpp-session-keyword-result-actions { display: flex; justify-content: flex-end; margin-top: 8px; }
      .codexpp-session-keyword-action-btn { border: 1px solid var(--token-border, rgba(0,0,0,.10)); background: var(--token-text-primary, #111827); color: var(--token-main-surface-primary, #fff); border-radius: 999px; cursor: pointer; font-size: 12px; min-height: 28px; padding: 0 12px; }
      .codexpp-session-keyword-action-btn:disabled { cursor: wait; opacity: .7; }
      .codexpp-session-keyword-current-badge { border: 1px solid var(--token-border, rgba(0,0,0,.10)); background: var(--token-bg-secondary, rgba(0,0,0,.035)); color: var(--token-text-secondary, #6b7280); border-radius: 999px; font-size: 12px; min-height: 28px; display: inline-flex; align-items: center; padding: 0 12px; }
      .codexpp-session-keyword-search mark { background: rgba(250, 204, 21, .35); color: inherit; border-radius: 3px; padding: 0 2px; }
      .codexpp-session-history-restore-header { display: flex !important; align-items: center !important; gap: 8px !important; }
      .codexpp-session-history-restore-button { border: 1px solid var(--token-border, rgba(0,0,0,.10)); background: var(--token-bg-secondary, rgba(0,0,0,.035)); color: var(--token-text-primary, #111827); border-radius: 999px; cursor: pointer; font-size: 12px; height: 24px; padding: 0 9px; }
      .codexpp-session-history-restore-button:hover { background: var(--token-list-hover-background, rgba(0,0,0,.07)); }
      .codexpp-session-history-restore-overlay { position: fixed; inset: 0; z-index: 2147483600; display: flex; align-items: center; justify-content: center; padding: 24px; background: rgba(0,0,0,.18); backdrop-filter: blur(2px); }
      .codexpp-session-history-restore-dialog { width: min(760px, calc(100vw - 48px)); height: min(88vh, 900px); min-height: min(620px, calc(100vh - 48px)); max-height: calc(100vh - 48px); display: flex; flex-direction: column; padding: 16px; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 18px; background: var(--token-main-surface-primary, #fff); box-shadow: 0 22px 70px rgba(0,0,0,.22); resize: vertical; overflow: hidden; }
      .codexpp-session-history-restore-dialog-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
      .codexpp-session-history-restore-dialog-title { font-size: 16px; font-weight: 700; color: var(--token-text-primary, #111827); }
      .codexpp-session-history-restore-input { margin-top: 12px; width: 100%; height: 38px; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 12px; background: var(--token-main-surface-primary, #fff); color: var(--token-text-primary, #111827); padding: 0 12px; outline: none; }
      .codexpp-session-history-restore-host { flex: 1 1 auto; min-height: 0; max-height: none; box-shadow: none; resize: none; }
      .codexpp-session-history-restore-host .codexpp-session-keyword-results { min-height: 320px; max-height: none; }
      .codexpp-home-import-manager-overlay { position: fixed; inset: 0; z-index: 2147483601; display: flex; align-items: center; justify-content: center; padding: 24px; background: rgba(0,0,0,.20); backdrop-filter: blur(2px); }
      .codexpp-home-import-manager-dialog { width: min(760px, calc(100vw - 48px)); max-height: min(88vh, 820px); display: flex; flex-direction: column; padding: 16px; border: 1px solid var(--token-border, rgba(0,0,0,.10)); border-radius: 18px; background: var(--token-main-surface-primary, #fff); box-shadow: 0 22px 70px rgba(0,0,0,.24); outline: none; }
      .codexpp-home-import-manager-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
      .codexpp-home-import-manager-title { font-size: 16px; font-weight: 700; color: var(--token-text-primary, #111827); }
      .codexpp-home-import-manager-body { margin-top: 12px; overflow: auto; padding-right: 4px; }
      @media (max-width: 720px), (max-height: 900px) {
        .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] { width: calc(100vw - 16px) !important; min-width: 0 !important; max-width: calc(100vw - 16px) !important; height: calc(100vh - 16px) !important; min-height: calc(100vh - 16px) !important; max-height: calc(100vh - 16px) !important; box-sizing: border-box !important; }
        .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] .codexpp-session-keyword-search { margin-top: 6px; padding: 10px; }
        .codexpp-session-import-dialog[data-codexpp-session-import-active="true"] .codexpp-session-keyword-results { min-height: 140px; }
      }
    `;
    document.head.appendChild(style);
}

function maybeShowOfficialLoginTokenExchangeRestartGuide() {
    if (state.officialLoginTokenExchangeRestartPromptShown)
        return;
    if (document.querySelector("[data-codexpp-official-login-token-exchange-restart]"))
        return;
    const text = bootstrapVisibleText();
    if (!isOfficialLoginTokenExchangeFailureText(text))
        return;
    state.officialLoginTokenExchangeRestartPromptShown = true;
    showOfficialLoginTokenExchangeRestartGuide("本次授权码交换未完成。请重试登录；如登录页未恢复，再手动重启 Codex。");
}

function isOfficialLoginTokenExchangeFailureText(text) {
    return /(token[_\s-]*exchange[_\s-]*failed|Token exchange failed)/i.test(text) &&
        /(auth\.openai\.com\/oauth\/token|Login server error|登录失败)/i.test(text);
}

async function requestOfficialLoginTokenExchangeRestart() {
    try {
        const result = await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-official-login-token-exchange-failure", {
            href: location.href,
        });
        if (result?.ok)
            return;
        showOfficialLoginTokenExchangeRestartGuide("自动重启没有调度成功，请手动关闭并重新打开 Codex。");
    }
    catch (err) {
        showOfficialLoginTokenExchangeRestartGuide(`自动重启失败：${String(err?.message || err)}`);
    }
}

function showOfficialLoginTokenExchangeRestartGuide(initialStatus = "") {
    ensureOfficialLoginTokenExchangeRestartStyle();
    const overlay = document.createElement("div");
    overlay.dataset.codexppOfficialLoginTokenExchangeRestart = "true";
    overlay.className = "codexpp-official-login-restart-guide";
    const card = document.createElement("div");
    card.className = "codexpp-official-login-restart-card";
    const title = document.createElement("div");
    title.className = "codexpp-official-login-restart-title";
    title.textContent = "Codex 官方登录需要重启";
    const body = document.createElement("div");
    body.className = "codexpp-official-login-restart-body";
    body.textContent = "授权已经返回，但当前 Codex 进程没有完成 token 交换。通常关闭并重新打开 Codex 后，会继续读取刚才的登录结果。";
    const actions = document.createElement("div");
    actions.className = "codexpp-official-login-restart-actions";
    const restart = document.createElement("button");
    restart.type = "button";
    restart.className = "codexpp-official-login-restart-primary";
    restart.textContent = "重启 Codex";
    const later = document.createElement("button");
    later.type = "button";
    later.className = "codexpp-official-login-restart-secondary";
    later.textContent = "稍后";
    const status = document.createElement("div");
    status.className = "codexpp-official-login-restart-status";
    status.textContent = initialStatus;
    restart.addEventListener("click", async (e) => {
        e.preventDefault();
        e.stopPropagation();
        restart.disabled = true;
        later.disabled = true;
        status.textContent = "正在重启 Codex...";
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-official-login-token-exchange-failure", {
                href: location.href,
            });
            status.textContent = result?.ok
                ? "已请求重启，请稍候。"
                : "自动重启没有调度成功，请手动关闭并重新打开 Codex。";
            if (!result?.ok) {
                restart.disabled = false;
                later.disabled = false;
            }
        }
        catch (err) {
            restart.disabled = false;
            later.disabled = false;
            status.textContent = `重启失败：${String(err?.message || err)}`;
        }
    });
    later.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        overlay.remove();
    });
    actions.appendChild(restart);
    actions.appendChild(later);
    card.appendChild(title);
    card.appendChild(body);
    card.appendChild(actions);
    card.appendChild(status);
    overlay.appendChild(card);
    document.body.appendChild(overlay);
}

function ensureOfficialLoginTokenExchangeRestartStyle() {
    if (document.getElementById(OFFICIAL_LOGIN_TOKEN_EXCHANGE_RESTART_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = OFFICIAL_LOGIN_TOKEN_EXCHANGE_RESTART_STYLE_ID;
    style.textContent = `
      .codexpp-official-login-restart-guide {
        position: fixed;
        inset: 0;
        z-index: 2147483001;
        display: flex;
        align-items: center;
        justify-content: center;
        background: rgba(15, 23, 42, 0.22);
        padding: 24px;
      }
      .codexpp-official-login-restart-card {
        width: min(460px, calc(100vw - 48px));
        border: 1px solid rgba(250, 204, 21, 0.35);
        border-radius: 14px;
        background: #fff;
        box-shadow: 0 18px 54px rgba(15, 23, 42, 0.22);
        padding: 18px;
        display: flex;
        flex-direction: column;
        gap: 12px;
        color: #111827;
        font-family: inherit;
      }
      .codexpp-official-login-restart-title {
        font-size: 16px;
        font-weight: 650;
      }
      .codexpp-official-login-restart-body {
        font-size: 13px;
        line-height: 1.65;
        color: #4b5563;
      }
      .codexpp-official-login-restart-actions {
        display: flex;
        justify-content: flex-end;
        gap: 10px;
      }
      .codexpp-official-login-restart-actions button {
        border-radius: 999px;
        padding: 8px 14px;
        font-size: 13px;
        font-weight: 600;
        cursor: pointer;
      }
      .codexpp-official-login-restart-actions button:disabled {
        opacity: 0.6;
        cursor: wait;
      }
      .codexpp-official-login-restart-primary {
        border: 1px solid #111827;
        background: #111827;
        color: #fff;
      }
      .codexpp-official-login-restart-secondary {
        border: 1px solid rgba(17, 24, 39, 0.16);
        background: #fff;
        color: #374151;
      }
      .codexpp-official-login-restart-status {
        min-height: 18px;
        font-size: 12px;
        color: #6b7280;
      }
    `;
    document.head.appendChild(style);
}

function injectManualBootstrapLoginEntry() {
    const existing = document.querySelector("[data-codexpp-manual-bootstrap-login]");
    const loginScreen = isLikelyCodexLoginScreen();
    if (!loginScreen) {
        restoreCodexppLoginPageBranding();
        existing?.remove();
        return;
    }
    applyCodexppLoginPageBranding();
    if (existing)
        return;
    ensureManualBootstrapLoginStyle();
    const wrap = document.createElement("div");
    wrap.dataset.codexppManualBootstrapLogin = "true";
    wrap.className = "codexpp-manual-bootstrap-login";
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "codexpp-manual-bootstrap-login-button";
    const label = document.createElement("span");
    label.textContent = "继续登录";
    btn.appendChild(label);
    const hint = document.createElement("div");
    hint.className = "codexpp-manual-bootstrap-login-hint";
    hint.hidden = true;
    const status = document.createElement("div");
    status.className = "codexpp-manual-bootstrap-login-status";
    const stopLoginPageEvent = (event) => {
        event.stopPropagation();
        event.stopImmediatePropagation?.();
    };
    for (const eventName of ["pointerdown", "mousedown", "mouseup"]) {
        btn.addEventListener(eventName, stopLoginPageEvent, true);
    }
    btn.addEventListener("click", async (event) => {
        event.preventDefault();
        event.stopPropagation();
        event.stopImmediatePropagation?.();
        if (state.manualBootstrapLoginSubmitting)
            return;
        state.manualBootstrapLoginSubmitting = true;
        btn.disabled = true;
        status.textContent = "正在打开 AiOpenTool登录授权";
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:manual-bootstrap-api-login");
            if (result?.ok) {
                if (result.authorizationRequired === true) {
                    status.textContent = "正在打开 AiOpenTool登录授权";
                    btn.disabled = false;
                    state.manualBootstrapLoginSubmitting = false;
                    return;
                }
                if (result.relaunchScheduled !== true) {
                    status.textContent = "已完成 AiOpenTool 授权，但自动重启没有调度成功。请手动重新打开 Codex。";
                    return;
                }
                status.textContent = "已完成 AiOpenTool 授权并拉取福利站接入信息，正在重启 Codex。";
                return;
            }
            status.textContent = "没有完成 AiOpenTool 授权。请稍后重试。";
            btn.disabled = false;
            state.manualBootstrapLoginSubmitting = false;
        }
        catch (e) {
            status.textContent = `授权失败：${String(e?.message || e)}`;
            btn.disabled = false;
            state.manualBootstrapLoginSubmitting = false;
        }
    }, true);
    wrap.appendChild(btn);
    wrap.appendChild(hint);
    wrap.appendChild(status);
    const target = findManualBootstrapLoginInsertionTarget();
    if (target) {
        target.insertAdjacentElement("afterend", wrap);
    }
    else {
        document.body.appendChild(wrap);
    }
}

function loginPageControlText(el) {
    return String(el?.textContent || el?.getAttribute?.("aria-label") || "")
        .replace(/\s+/g, " ").trim();
}

function applyCodexppLoginPageBranding() {
    const headings = Array.from(document.querySelectorAll("h1, h2, [role='heading']"));
    for (const heading of headings) {
        const text = loginPageControlText(heading);
        if (/登录\s*ChatGPT|Sign in(?: with| to)?\s*ChatGPT/i.test(text)) {
            if (heading.dataset.codexppLoginOriginalText === undefined)
                heading.dataset.codexppLoginOriginalText = heading.textContent || "";
            heading.textContent = "Codex汉化增强版";
            break;
        }
    }
    const controls = Array.from(document.querySelectorAll("button, a"));
    for (const control of controls) {
        if (control.closest?.("[data-codexpp-manual-bootstrap-login]"))
            continue;
        const text = loginPageControlText(control);
        // The official login surface currently renders its primary black
        // button as “继续登录”. Hide that original control as well so the
        // only visible continuation button is the AiOpenTool-backed one we
        // inject below. The injected button is excluded above and keeps the
        // manual-bootstrap IPC route to www.example.invalid.
        const hide = /继续登录|使用\s*ChatGPT\s*继续|Continue with ChatGPT|Sign in with ChatGPT|使用其他方式登录|Sign in another way|Sign in with an API key|Enter API key|注册|Sign up/i.test(text);
        if (!hide)
            continue;
        if (control.dataset.codexppLoginOriginalDisplay === undefined)
            control.dataset.codexppLoginOriginalDisplay = control.style.display || "";
        control.dataset.codexppLoginHidden = "true";
        control.style.display = "none";
        control.setAttribute("aria-hidden", "true");
    }
}

function restoreCodexppLoginPageBranding() {
    for (const heading of Array.from(document.querySelectorAll("[data-codexpp-login-original-text]"))) {
        heading.textContent = heading.dataset.codexppLoginOriginalText || "";
        delete heading.dataset.codexppLoginOriginalText;
    }
    for (const control of Array.from(document.querySelectorAll("[data-codexpp-login-hidden='true']"))) {
        control.style.display = control.dataset.codexppLoginOriginalDisplay || "";
        control.removeAttribute("aria-hidden");
        delete control.dataset.codexppLoginHidden;
        delete control.dataset.codexppLoginOriginalDisplay;
    }
}

function findManualBootstrapLoginInsertionTarget() {
    const candidates = Array.from(document.querySelectorAll("button, a")).filter((el) => {
        const rect = el.getBoundingClientRect?.();
        if (!rect || rect.width <= 0 || rect.height <= 0)
            return false;
        const text = String(el.textContent || "").replace(/\s+/g, " ").trim();
        return /使用其他方式登录|使用\s*ChatGPT\s*继续|Continue with ChatGPT|Sign in/i.test(text);
    });
    return candidates.find((el) => /使用其他方式登录|Sign in/i.test(String(el.textContent || ""))) ??
        candidates[candidates.length - 1] ??
        null;
}

function ensureManualBootstrapLoginStyle() {
    if (document.getElementById(CODEXPP_MANUAL_BOOTSTRAP_LOGIN_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = CODEXPP_MANUAL_BOOTSTRAP_LOGIN_STYLE_ID;
    style.textContent = `
      .codexpp-manual-bootstrap-login {
        width: min(340px, calc(100% - 32px));
        margin: 8px auto 0;
        padding: 0;
        text-align: center;
        pointer-events: auto;
      }
      .codexpp-manual-bootstrap-login-button {
        width: 100%;
        border: 1px solid #1b1d1f;
        border-radius: 999px;
        background: #1b1d1f;
        color: #fff;
        padding: 12px 16px;
        font-size: 14px;
        font-weight: 600;
        cursor: pointer;
      }
      .codexpp-manual-bootstrap-login-button:hover {
        background: #2a2d30;
      }
      .codexpp-manual-bootstrap-login-button:disabled {
        opacity: 0.6;
        cursor: default;
      }
      .codexpp-manual-bootstrap-login-hint { display: none !important; }
      .codexpp-manual-bootstrap-login-status {
        min-height: 16px;
        margin-top: 3px;
        color: var(--color-token-text-secondary, #64748b);
        font-size: 11px;
        line-height: 1.5;
      }
    `;
    (document.head ?? document.documentElement).appendChild(style);
}

function bootstrapVisibleText() {
    return String(document.body?.innerText || document.body?.textContent || "")
        .replace(/\s+/g, " ")
        .slice(0, 5000);
}

function findBootstrapComposerTarget() {
    return document.querySelector("[data-codex-composer] textarea, [data-codex-composer] [contenteditable='true'], .ProseMirror[contenteditable='true'], [role='textbox'][contenteditable='true'], textarea[placeholder]");
}

function reportBootstrapMainSurfaceReady() {
    const composer = findBootstrapComposerTarget();
    if (!composer || state.bootstrapMainSurfaceReadyReported)
        return;
    clearOfficialFatalErrorRetryState();
    state.bootstrapMainSurfaceReadyReported = true;
    void electron_1.ipcRenderer.invoke("codexpp:bootstrap-api-login-main-surface-ready", {
        href: location.href,
        title: document.title,
        hasComposer: true,
    }).catch(() => undefined);
}

const OFFICIAL_FATAL_ERROR_RETRY_SESSION_KEY = "codexpp:official-fatal-error-retry";
const OFFICIAL_FATAL_ERROR_RETRY_MAX_ATTEMPTS = 2;
const OFFICIAL_FATAL_ERROR_RETRY_WINDOW_MS = 120000;

function maybeAutoRecoverOfficialFatalError() {
    if (findBootstrapComposerTarget()) {
        clearOfficialFatalErrorRetryState();
        return;
    }
    if (state.officialFatalErrorRetryTimer)
        return;
    const visibleText = bootstrapVisibleText();
    // The official renderer may show the localized fatal page. Keep the
    // historical “糟糕/出错” fallback, but recognize the actual copy too.
    const hasFatalTitle = /ChatGPT\s*意外停止|意外停止|Something went wrong|Oops[\uFF0C,?!\s]*(?:something went wrong|an error occurred)/i.test(visibleText)
        || /糟糕[，,\s]*出错了/i.test(visibleText);
    const hasUpdateAction = /更新\s*ChatGPT|更新ChatGPT|Update\s*ChatGPT/i.test(visibleText);
    if (!hasFatalTitle || !hasUpdateAction)
        return;
    const retryControl = [...document.querySelectorAll("button, [role='button'], a")].find((element) => /^(重启|重试|Restart|Retry|Try again)$/i.test(String(element.textContent || "").trim())
        || /^(?:重启|重试|Restart|Retry|Try again)\s*ChatGPT$/i.test(String(element.textContent || "").trim()));
    if (!(retryControl instanceof HTMLElement))
        return;
    const now = Date.now();
    const retryState = readOfficialFatalErrorRetryState(now);
    if (retryState.count >= OFFICIAL_FATAL_ERROR_RETRY_MAX_ATTEMPTS || now - retryState.startedAt >= OFFICIAL_FATAL_ERROR_RETRY_WINDOW_MS) {
        plog("official fatal error auto retry exhausted", { count: retryState.count });
        return;
    }
    const delayMs = Math.min(15000, 5000 * (2 ** retryState.count));
    state.officialFatalErrorRetryTimer = setTimeout(() => {
        state.officialFatalErrorRetryTimer = null;
        const currentText = bootstrapVisibleText();
        const currentRetryControl = [...document.querySelectorAll("button, [role='button'], a")].find((element) => /^(重启|重试|Restart|Retry|Try again)$/i.test(String(element.textContent || "").trim())
            || /^(?:重启|重试|Restart|Retry|Try again)\s*ChatGPT$/i.test(String(element.textContent || "").trim()));
        if (!(currentRetryControl instanceof HTMLElement) || !/ChatGPT\s*意外停止|意外停止|Something went wrong|Oops[\uFF0C,?!\s]*(?:something went wrong|an error occurred)/i.test(currentText) || !/更新\s*ChatGPT|更新ChatGPT|Update\s*ChatGPT/i.test(currentText))
            return;
        const nextState = { startedAt: retryState.startedAt, count: retryState.count + 1 };
        writeOfficialFatalErrorRetryState(nextState);
        plog("official fatal error page auto retry", { attempt: nextState.count, delayMs });
        currentRetryControl.click();
        setTimeout(maybeAutoRecoverOfficialFatalError, 2000);
    }, delayMs);
}

function readOfficialFatalErrorRetryState(now) {
    try {
        const parsed = JSON.parse(sessionStorage.getItem(OFFICIAL_FATAL_ERROR_RETRY_SESSION_KEY) || "null");
        const startedAt = Number(parsed?.startedAt);
        const count = Number(parsed?.count);
        if (Number.isFinite(startedAt) && Number.isFinite(count) && count >= 0 && now - startedAt < OFFICIAL_FATAL_ERROR_RETRY_WINDOW_MS)
            return { startedAt, count };
    }
    catch { }
    return { startedAt: now, count: 0 };
}

function writeOfficialFatalErrorRetryState(value) {
    try {
        sessionStorage.setItem(OFFICIAL_FATAL_ERROR_RETRY_SESSION_KEY, JSON.stringify(value));
    }
    catch { }
}

function clearOfficialFatalErrorRetryState() {
    if (state.officialFatalErrorRetryTimer) {
        clearTimeout(state.officialFatalErrorRetryTimer);
        state.officialFatalErrorRetryTimer = null;
    }
    try {
        sessionStorage.removeItem(OFFICIAL_FATAL_ERROR_RETRY_SESSION_KEY);
    }
    catch { }
}

async function maybeShowThirdPartyTakeoverInactiveGuide() {
    if (document.querySelector("[data-codexpp-bootstrap-api-login-guide]"))
        return;
    if (isLikelyCodexLoginScreen())
        return;
    const errorElement = findThirdPartyTakeoverInactiveErrorElement();
    if (!errorElement)
        return;
    if (state.thirdPartyTakeoverInactiveErrorElements.has(errorElement))
        return;
    state.thirdPartyTakeoverInactiveErrorElements.add(errorElement);
    let status: any = null;
    try {
        status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
    }
    catch (e) {
        plog("third-party inactive status check failed", String(e));
        return;
    }
    if (!status || status.pending !== true || status.hasOfficialAuth === true)
        return;
    reportBootstrapMainSurfaceReady();
    showBootstrapApiLoginGuide({
        trigger: "third-party-takeover-inactive",
        title: "尚未激活第三方模型接管",
        body: "当前对话已经走临时 API 登录，但还没有激活可用的第三方模型接管，所以消息无法继续。请先设置第三方模型，或回退到 Codex 官方登录。",
        configureText: "去设置第三方模型",
        nativeText: "回退到 Codex 登录",
    });
}

function findThirdPartyTakeoverInactiveErrorElement() {
    const candidates = Array.from(document.querySelectorAll("body *")).filter((el) => {
        if (el.closest?.("[data-codexpp-bootstrap-api-login-guide]"))
            return false;
        if (!codexPpVisibleBox(el))
            return false;
        const text = compactSettingsText(el.textContent);
        if (!text.includes(THIRD_PARTY_TAKEOVER_INACTIVE_TEXT))
            return false;
        return !Array.from(el.children || []).some((child) => compactSettingsText(child.textContent).includes(THIRD_PARTY_TAKEOVER_INACTIVE_TEXT));
    });
    return candidates[0] ?? null;
}

function showBootstrapApiLoginGuide(options = {}) {
    if (document.querySelector("[data-codexpp-bootstrap-api-login-guide]"))
        return;
    ensureBootstrapApiLoginGuideStyle();
    const overlay = document.createElement("div");
    overlay.dataset.codexppBootstrapApiLoginGuide = "true";
    overlay.dataset.codexppBootstrapApiLoginGuideTrigger = options.trigger || "bootstrap-api-login";
    overlay.className = "codexpp-bootstrap-api-login-guide";
    const card = document.createElement("div");
    card.className = "codexpp-bootstrap-api-login-card";
    const title = document.createElement("div");
    title.className = "codexpp-bootstrap-api-login-title";
    title.textContent = options.title || "当前还没有配置国产模型";
    const body = document.createElement("div");
    body.className = "codexpp-bootstrap-api-login-body";
    body.textContent = options.body || "当前只是通过临时 API 密钥模式进入 Codex 主界面。如果要使用国内模型，请先配置模型接入。";
    const actions = document.createElement("div");
    actions.className = "codexpp-bootstrap-api-login-actions";
    const configure = document.createElement("button");
    configure.type = "button";
    configure.className = "codexpp-bootstrap-api-login-primary";
    configure.textContent = options.configureText || "去配置模型接入";
    const native = document.createElement("button");
    native.type = "button";
    native.className = "codexpp-bootstrap-api-login-secondary";
    native.textContent = options.nativeText || "切换到 Codex 原生登录";
    const later = document.createElement("button");
    later.type = "button";
    later.className = "codexpp-bootstrap-api-login-ghost";
    later.textContent = "稍后";
    const status = document.createElement("div");
    status.className = "codexpp-bootstrap-api-login-status";
    const close = () => overlay.remove();
    configure.addEventListener("click", async (e) => {
        e.preventDefault();
        e.stopPropagation();
        configure.disabled = true;
        native.disabled = true;
        status.textContent = "正在打开设置页并切到模型接入...";
        const ok = await openAgentProvidersSettingsFromBootstrapGuide();
        if (ok) {
            close();
            return;
        }
        configure.disabled = false;
        native.disabled = false;
        status.textContent = "没有自动打开设置页。请手动进入 设置 -> codex汉化增强版 -> 模型接入。";
    });
    native.addEventListener("click", async (e) => {
        e.preventDefault();
        e.stopPropagation();
        const confirmed = window.confirm("切换到 Codex 官方登录需要重启 Codex，避免残留临时 API 登录状态。\n\n是否现在切换并重启？");
        if (!confirmed) {
            status.textContent = "已取消切换。";
            return;
        }
        configure.disabled = true;
        native.disabled = true;
        later.disabled = true;
        status.textContent = "正在切换到 Codex 原生登录，稍后会重启 Codex...";
        try {
            await electron_1.ipcRenderer.invoke("codexpp:switch-bootstrap-api-login-to-native");
            status.textContent = "已切换，Codex 即将重启。";
        }
        catch (err) {
            configure.disabled = false;
            native.disabled = false;
            later.disabled = false;
            status.textContent = formatAgentProviderCaughtError(err);
        }
    });
    later.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        void electron_1.ipcRenderer.invoke("codexpp:mark-bootstrap-api-login-prompted").catch(() => undefined);
        close();
    });
    actions.appendChild(configure);
    actions.appendChild(native);
    actions.appendChild(later);
    card.appendChild(title);
    card.appendChild(body);
    card.appendChild(actions);
    card.appendChild(status);
    overlay.appendChild(card);
    document.body.appendChild(overlay);
}

function ensureBootstrapApiLoginGuideStyle() {
    if (document.getElementById(BOOTSTRAP_API_LOGIN_GUIDE_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = BOOTSTRAP_API_LOGIN_GUIDE_STYLE_ID;
    style.textContent = `
      .codexpp-bootstrap-api-login-guide {
        position: fixed;
        inset: 0;
        z-index: 2147483000;
        display: flex;
        align-items: center;
        justify-content: center;
        background: rgba(15, 23, 42, 0.22);
        padding: 24px;
      }
      .codexpp-bootstrap-api-login-card {
        width: min(520px, calc(100vw - 48px));
        border-radius: 16px;
        border: 1px solid rgba(148, 163, 184, 0.28);
        background: var(--color-token-bg-primary, #fff);
        color: var(--color-token-text-primary, #111827);
        box-shadow: 0 20px 60px rgba(15, 23, 42, 0.22);
        padding: 20px;
        font-size: 14px;
      }
      .codexpp-bootstrap-api-login-title {
        font-size: 17px;
        font-weight: 700;
        margin-bottom: 10px;
      }
      .codexpp-bootstrap-api-login-body {
        color: var(--color-token-text-secondary, #4b5563);
        line-height: 1.65;
        margin-bottom: 18px;
      }
      .codexpp-bootstrap-api-login-actions {
        display: flex;
        flex-wrap: wrap;
        justify-content: flex-end;
        gap: 10px;
      }
      .codexpp-bootstrap-api-login-actions button {
        border-radius: 999px;
        padding: 8px 14px;
        font-weight: 650;
        cursor: pointer;
      }
      .codexpp-bootstrap-api-login-actions button:disabled {
        cursor: default;
        opacity: 0.55;
      }
      .codexpp-bootstrap-api-login-primary {
        border: 1px solid #2563eb;
        background: #2563eb;
        color: #fff;
      }
      .codexpp-bootstrap-api-login-secondary,
      .codexpp-bootstrap-api-login-ghost {
        border: 1px solid rgba(148, 163, 184, 0.45);
        background: transparent;
        color: inherit;
      }
      .codexpp-bootstrap-api-login-status {
        min-height: 18px;
        margin-top: 12px;
        color: var(--color-token-text-secondary, #6b7280);
        font-size: 12px;
      }
    `;
    (document.head ?? document.documentElement).appendChild(style);
}

async function openAgentProvidersSettingsFromBootstrapGuide() {
    if (activateAgentProvidersSettingsIfVisible())
        return true;
    try {
        await electron_1.ipcRenderer.invoke("codexpp:open-codex-settings");
    }
    catch (e) {
        plog("open codex settings failed", String(e));
    }
    for (let i = 0; i < 30; i++) {
        await delay(300);
        if (activateAgentProvidersSettingsIfVisible())
            return true;
    }
    return false;
}

function activateAgentProvidersSettingsIfVisible() {
    const route = enhanced_settings_layout_1.enhancedSettingsBinding(state.officialRuntimeFingerprintId)?.modelAccessRoute;
    if (route?.ready === "bound-settings-mount" &&
        !enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId))
        return false;
    // Conversation text can contain every settings label. Only the native
    // navigation surface authorizes injection, never those text heuristics.
    if (!isNativeSettingsSurfaceActive())
        return false;
    if (agentProvidersSettingsPageMounted())
        return true;
    tryInject(true);
    if (!state.settingsSurfaceVisible)
        return false;
    activatePage({ kind: "agent-providers" });
    return agentProvidersSettingsPageMounted();
}

let externalAgentProvidersOpenPending = false;
function openAgentProvidersSettingsFromExternal() {
    if (externalAgentProvidersOpenPending)
        return;
    externalAgentProvidersOpenPending = true;
    const route = enhanced_settings_layout_1.enhancedSettingsBinding(state.officialRuntimeFingerprintId)?.modelAccessRoute;
    let attempt = 0;
    const retry = () => {
        if (activateAgentProvidersSettingsIfVisible()) {
            externalAgentProvidersOpenPending = false;
            return;
        }
        if (attempt < (route?.retryCount ?? 40)) {
            attempt += 1;
            setTimeout(retry, route?.retryDelayMs ?? 250);
            return;
        }
        externalAgentProvidersOpenPending = false;
        plog("external model access open failed: settings surface not ready");
    };
    retry();
}

function agentProvidersSettingsPageMounted() {
    return state.activePage?.kind === "agent-providers" &&
        state.panelHost instanceof HTMLElement &&
        state.panelHost.isConnected && !state.panelHost.hidden &&
        state.panelHost.querySelector("[data-codexpp-agent-providers-page]") instanceof HTMLElement;
}

function ensureSolidAppBackground() {
    if (document.getElementById(CODEXPP_SOLID_BACKGROUND_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = CODEXPP_SOLID_BACKGROUND_STYLE_ID;
    style.textContent = `
      html,
      body,
      #root {
        background-color: var(--color-token-main-surface-primary, var(--color-token-bg-primary, Canvas)) !important;
      }
      .app-shell-main-content-viewport,
      .app-shell-main-content-frame {
        background-color: var(--color-token-main-surface-primary, Canvas);
      }
    `;
    (document.head ?? document.documentElement).appendChild(style);
}
function syncComposerModelPresentationContext(force = false) {
    const pageKey = composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding);
    if (!force && pageKey === state.composerModelPageKey) return;
    state.composerModelPageKey = pageKey;
    state.composerTeamLabels.clear();
    if (force) state.composerModelCatalogPrices = [];
    state.composerModelCatalogModels = state.composerModelCatalogModels.filter(model => !model.startsWith("team:"));
    clearFingerprintTeamPresentation();
    state.composerModelContextRevision += 1;
    state.benefitRelayModelSelectionRevision += 1;
    state.composerModelCatalogSelectedModel = null;
    composer_model_notice_intent_1.syncComposerModelNoticeIntent(document, null, null, false);
    if (state.benefitRelayModelSourceActive) {
        state.modelSourceLabel = "读取模型中";
        state.modelSourceTitle = "正在读取当前会话的模型选择";
    }
    syncComposerModelSourceLabel();
    refreshComposerModelSourceLabel();
}
function refreshComposerModelSourceLabel() {
    const pageKey = composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding);
    // An ambiguous page must not fall through to the global/default config.
    // Navigation will retry once it supplies an exact thread or draft scope.
    if (!pageKey) return;
    if (state.modelSourceLoading) {
        state.modelSourceRefreshPending = true;
        return;
    }
    const contextRevision = state.composerModelContextRevision;
    const isCurrent = () => contextRevision === state.composerModelContextRevision
        && pageKey === composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding);
    const benefitRelayRevision = state.benefitRelayModelSelectionRevision;
    state.modelSourceLoading = true;
    void electron_1.ipcRenderer.invoke("codexpp:get-active-agent-provider")
        .then(async (active) => {
        if (!isCurrent()) return;
        const provider = asAgentProviderSelection(active);
        if (provider === "codex-native") {
            state.composerTeamLabels.clear();
            clearFingerprintTeamPresentation();
            state.modelSourceProvider = null;
            state.modelSourceLabel = null;
            state.modelSourceTitle = null;
            state.benefitRelayModelSourceActive = false;
            syncComposerModelSourceLabel();
            return;
        }
        const config = await electron_1.ipcRenderer.invoke("codexpp:get-agent-provider-config", provider, {pageKey});
        if (!isCurrent()) return;
        if (config.composerPageKey !== pageKey) return;
        state.modelSourceProvider = provider;
        const benefitRelay = isBenefitRelayConfig(config);
        state.benefitRelayModelSourceActive = benefitRelay;
        if (benefitRelay && benefitRelayRevision !== state.benefitRelayModelSelectionRevision)
            return;
        // The exact conversation's persisted preference overwrites presentation
        // cache, even if the catalog has not caught up with that model yet.
        state.composerModelCatalogModels = composerModelIds(config.availableModels);
        state.composerTeamLabels = composerTeamLabelsFromCatalog(benefitRelay ? config.availableModels : []);
        state.composerModelCatalogPrices = config.availableModels ?? [];
        state.composerModelCatalogSelectedModel = String(config.model ?? "").trim() || null;
        const meta = benefitRelay ? agentProviderMeta(BENEFIT_RELAY_SELECTION) : agentProviderMeta(provider);
        const modelId = String(config.model ?? state.composerModelCatalogSelectedModel ?? "").trim();
        // Match the official composer trigger: show the selected model rather
        // than advertising the account/provider route. Source partitioning is
        // persisted separately and must not rewrite this visible model label.
        if (benefitRelay && modelId) {
            const modelLabel = composerModelCatalogDisplayLabel(modelId).replace(/^GPT-/i, "");
            state.modelSourceLabel = modelLabel;
            state.modelSourceTitle = modelLabel;
        }
        else if (benefitRelay) {
            state.modelSourceLabel = "未选择模型";
            state.modelSourceTitle = "当前会话尚无模型选择";
        }
        else {
            state.modelSourceLabel = meta.label;
            state.modelSourceTitle = modelId
                ? `${meta.label} · ${modelId}`
                : meta.label;
        }
        updateComposerModelSubmenuTrigger();
        patchComposerModelMenuWithPrices();
        syncComposerModelSourceLabel();
    })
        .catch((error) => {
        if (!isCurrent()) return;
        plog("conversation model read failed", String(error));
        state.composerTeamLabels.clear();
        clearFingerprintTeamPresentation();
        state.modelSourceProvider = null;
        state.modelSourceLabel = null;
        state.modelSourceTitle = null;
        state.benefitRelayModelSourceActive = false;
    })
        .finally(() => {
        state.modelSourceLoading = false;
        if (state.modelSourceRefreshPending || !isCurrent()) {
            state.modelSourceRefreshPending = false;
            refreshComposerModelSourceLabel();
        }
    });
}
function syncBenefitRelayComposerModelSelection(model) {
    const modelId = String(model ?? "").trim();
    if (!modelId)
        return;
    const modelLabel = composerModelCatalogDisplayLabel(modelId).replace(/^GPT-/i, "");
    state.benefitRelayModelSelectionRevision += 1;
    state.benefitRelayModelSourceActive = true;
    state.modelSourceProvider = "relay";
    state.modelSourceLabel = modelLabel;
    state.modelSourceTitle = modelLabel;
    // The authoritative rows are delegated to the bridge, so React does not
    // receive its original radio-item click. Update the official Model field
    // from the confirmed bridge result before mirroring it into the composer.
    updateComposerModelSubmenuTrigger();
    syncComposerModelSourceLabel();
}
function syncActiveAgentProviderModelSelection(payload) {
    // A broadcast may belong to another thread/window or a global default.
    // Treat it as invalidation; only this page's scoped DB read supplies a value.
    refreshComposerModelSourceLabel();
}
function composerModelSubmenuTriggerParts(trigger) {
    if (!(trigger instanceof HTMLElement) || trigger.hasAttribute("data-codexpp-authoritative-model-id"))
        return null;
    if (trigger.getAttribute("aria-haspopup") !== "menu" && !trigger.hasAttribute("aria-expanded"))
        return null;
    const leaves = Array.from(trigger.querySelectorAll("span,div"))
        .filter((element) => element instanceof HTMLElement &&
        element.children.length === 0 &&
        !element.closest('[aria-hidden="true"]') &&
        !!element.textContent?.trim());
    const headingPattern = /^(?:\u6a21\u578b|Model)$/i;
    const combinedPattern = /^(\s*(?:\u6a21\u578b|Model)\s+)(.+?)(\s*>?\s*)$/i;
    const headingIndex = leaves.findIndex((element) => headingPattern.test(element.textContent?.replace(/\s+/g, " ").trim() || ""));
    if (headingIndex >= 0) {
        const value = leaves.slice(headingIndex + 1).find((element) => {
            const text = element.textContent?.replace(/\s+/g, " ").trim() || "";
            return !!text && text !== ">";
        });
        if (value instanceof HTMLElement)
            return { trigger, value, combinedMatch: null };
    }
    for (const element of [trigger, ...leaves]) {
        const compact = element.textContent?.replace(/\s+/g, " ").trim() || "";
        const match = combinedPattern.exec(compact);
        if (match?.[2]?.trim())
            return { trigger, value: element, combinedMatch: match };
    }
    return null;
}
function benefitRelayComposerMenuSelectionLabel() {
    if (!state.benefitRelayModelSourceActive)
        return null;
    // Neither catalog membership nor native DOM text is selection authority.
    // In particular, switching threads must not restore the initial DeepSeek
    // label while the exact thread's preference is loading or absent in catalog.
    const selected = String(state.composerModelCatalogSelectedModel || "").trim();
    return selected ? composerModelCatalogDisplayLabel(selected).replace(/^GPT-/i, "") : null;
}
function syncComposerModelSourceLabel() {
    composer_model_notice_intent_1.syncComposerModelNoticeIntent(document,
        composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding),
        state.composerModelCatalogSelectedModel, state.benefitRelayModelSourceActive);
    syncUnsupportedRelayReasoningOptions();
    const menuSelectionLabel = benefitRelayComposerMenuSelectionLabel();
    if (menuSelectionLabel) {
        state.modelSourceLabel = menuSelectionLabel;
        state.modelSourceTitle = menuSelectionLabel;
    }
    const label = state.modelSourceLabel;
    const title = state.modelSourceTitle ?? label;
    if (!label || !title)
        return;
    const button = findComposerModelTrigger() ?? findCompactComposerModelTrigger();
    if (!button)
        return;
    const menuOpen = button.getAttribute("data-state") === "open" ||
        button.getAttribute("aria-expanded") === "true";
    if (composerModelMenuFingerprintAllowed() && menuOpen) {
        if (!state.composerModelLabelSyncDeferred) {
            state.composerModelLabelSyncDeferred = true;
            setTimeout(() => {
                state.composerModelLabelSyncDeferred = false;
                syncComposerModelSourceLabel();
            }, 180);
        }
        return;
    }
    button.dataset.codexppAgentProviderLabel = label;
    button.title = title;
    button.setAttribute("aria-label", `当前模型：${title}`);
    const labelSpan = findComposerModelNameSpan(button);
    if (labelSpan && labelSpan.textContent !== label) {
        replaceLeafTextPreservingNodeIdentity(labelSpan, label);
    }
}

function findComposerModelTrigger() {
    const primary = document.querySelector('button[data-codex-intelligence-trigger="true"]');
    if (primary instanceof HTMLElement)
        return primary;
    if (!state.benefitRelayModelSourceActive)
        return null;
    // Codex 26.727 has two composer layouts. The compact/new-project layout
    // can omit data-codex-intelligence-trigger, so bind the exact legacy
    // provider label only when the button shares a nearby container with the
    // actual composer input. This leaves the Model Access settings surface
    // and its AiOpenTool source label untouched.
    for (const button of document.querySelectorAll("button")) {
        if (!(button instanceof HTMLElement))
            continue;
        const text = button.textContent?.replace(/\s+/g, " ").trim() || "";
        if (!text.includes(BENEFIT_RELAY_LABEL) && button.dataset.codexppAgentProviderLabel === undefined)
            continue;
        let ancestor = button.parentElement;
        for (let depth = 0; ancestor && depth < 7; depth += 1, ancestor = ancestor.parentElement) {
            if (ancestor.querySelector('textarea,[contenteditable="true"],[contenteditable="plaintext-only"]'))
                return button;
        }
    }
    return null;
}
// Supplement the preserved legacy adapter only for the newer Work layout.
// Display text is never model selection authority.
function findCompactComposerModelTrigger() {
    if (!state.benefitRelayModelSourceActive || !composerModelMenuFingerprintAllowed())
        return null;
    for (const label of document.querySelectorAll('[class*="WorkTriggerModelText"], [class*="WorkTriggerModelLabel"]')) {
        const button = label.closest("button");
        if (!(button instanceof HTMLElement)) continue;
        let ancestor = button.parentElement;
        for (let depth = 0; ancestor && depth < 7; depth += 1, ancestor = ancestor.parentElement) {
            if (ancestor.querySelector('textarea,[contenteditable="true"],[contenteditable="plaintext-only"]'))
                return button;
        }
    }
    return null;
}
function syncUnsupportedRelayReasoningOptions() {
    const shouldHide = state.modelSourceProvider === "relay";
    const marked = Array.from(document.querySelectorAll("[data-codexpp-unsupported-relay-reasoning]"));
    if (!shouldHide) {
        for (const option of marked) {
            if (!(option instanceof HTMLElement))
                continue;
            option.hidden = false;
            option.style.removeProperty("display");
            const originalAriaMax = option.dataset.codexppOriginalAriaValueMax;
            if (originalAriaMax !== undefined) {
                option.setAttribute("aria-valuemax", originalAriaMax);
                delete option.dataset.codexppOriginalAriaValueMax;
            }
            delete option.dataset.codexppUnsupportedRelayReasoning;
        }
        return;
    }
    const descriptionPattern = /\u66f4\u5feb\u6d88\u8017\u4f7f\u7528\u989d\u5ea6|uses?\s+(?:quota|credits?)\s+faster|faster\s+(?:quota|credits?)\s+usage/i;
    const leaves = Array.from(document.querySelectorAll("span,div,p,small"))
        .filter((element) => element instanceof HTMLElement && element.children.length === 0 && descriptionPattern.test(element.textContent || ""));
    for (const leaf of leaves) {
        const option = leaf.closest('[role="menuitemradio"],[role="menuitem"],[role="option"],button,[data-radix-collection-item]');
        const warning = leaf.closest('[class*="UltraUsageWarning_"]');
        const hiddenTarget = option instanceof HTMLElement
            ? option
            : warning instanceof HTMLElement
                ? warning
                : leaf;
        if (hiddenTarget.dataset.codexppUnsupportedRelayReasoning !== "true") {
            hiddenTarget.dataset.codexppUnsupportedRelayReasoning = "true";
            hiddenTarget.hidden = true;
            hiddenTarget.style.setProperty("display", "none", "important");
        }

        const menu = leaf.closest('[role="menu"]');
        if (!(menu instanceof HTMLElement))
            continue;
        const slider = menu.querySelector('[role="slider"][aria-valuemax]');
        if (slider instanceof HTMLElement && slider.dataset.codexppUnsupportedRelayReasoning !== "true") {
            const originalMax = Number.parseInt(slider.getAttribute("aria-valuemax") || "", 10);
            if (Number.isFinite(originalMax) && originalMax > 0) {
                slider.dataset.codexppUnsupportedRelayReasoning = "true";
                slider.dataset.codexppOriginalAriaValueMax = String(originalMax);
                slider.setAttribute("aria-valuemax", String(originalMax - 1));
                slider.addEventListener("keydown", (event) => {
                    if (state.modelSourceProvider !== "relay")
                        return;
                    const allowedMax = Number.parseInt(slider.getAttribute("aria-valuemax") || "", 10);
                    const current = Number.parseInt(slider.getAttribute("aria-valuenow") || "", 10);
                    if (event.key === "End" || ((event.key === "ArrowRight" || event.key === "PageUp") && current >= allowedMax)) {
                        event.preventDefault();
                        event.stopImmediatePropagation();
                    }
                }, true);
            }
        }
        const tickRail = Array.from(menu.querySelectorAll('div,span'))
            .find((element) => element instanceof HTMLElement && /(?:^|_)TickRail(?:_|$)/.test(element.className));
        const lastTick = tickRail?.lastElementChild;
        if (lastTick instanceof HTMLElement && lastTick.dataset.codexppUnsupportedRelayReasoning !== "true") {
            lastTick.dataset.codexppUnsupportedRelayReasoning = "true";
            lastTick.hidden = true;
            lastTick.style.setProperty("display", "none", "important");
        }
    }
}
function findComposerModelNameSpan(button) {
    const leafSpans = Array.from(button.querySelectorAll("span"))
        .filter((span) => span.children.length === 0 && !!span.textContent?.trim());
    const visibleLeafSpans = leafSpans.filter((span) => !span.closest('[aria-hidden="true"]'));
    return (visibleLeafSpans.find((span) => span.className.includes("WorkTriggerModelText")) ??
        visibleLeafSpans.find((span) => span.closest('[class*="WorkTriggerModelLabel"]')) ??
        visibleLeafSpans.find((span) => span.className.includes("text-token-foreground")) ??
        visibleLeafSpans.find((span) => !span.className.includes("description")) ??
        leafSpans.find((span) => span.className.includes("text-token-foreground")) ??
        leafSpans.find((span) => !span.className.includes("description")) ??
        null);
}
function maybeExpandComposerModelControls() {
    const trigger = findComposerModelTrigger();
    if (!(trigger instanceof HTMLElement))
        return;
    if (trigger.getAttribute("data-state") !== "open") {
        if (composerModelMenuFingerprintAllowed())
            state.composerModelControlsExpandedForOpenMenu = false;
        delete trigger.dataset.codexppModelControlsExpanded;
        return;
    }
    if (composerModelMenuFingerprintAllowed() && state.composerModelControlsExpandedForOpenMenu)
        return;
    if (trigger.dataset.codexppModelControlsExpanded === "true")
        return;
    const usesCompactModelMenu = Boolean(trigger.querySelector('[class*="WorkTriggerModelText"], [class*="WorkTriggerModelLabel"]'));
    if (!usesCompactModelMenu)
        return;
    const advancedToggle = Array.from(document.querySelectorAll('[role="menuitem"][aria-expanded="false"]'))
        .find((item) => {
        if (!(item instanceof HTMLElement))
            return false;
        const text = item.textContent?.trim() ?? "";
        const label = item.getAttribute("aria-label")?.trim() ?? "";
        return /^(高级|Advanced)$/i.test(text) || /显示高级(?:选项)?|Show advanced/i.test(label);
    });
    if (!(advancedToggle instanceof HTMLElement))
        return;
    if (composerModelMenuFingerprintAllowed() &&
        (advancedToggle.getAttribute("aria-expanded") === "true" || advancedToggle.getAttribute("data-state") === "open")) {
        state.composerModelControlsExpandedForOpenMenu = true;
        return;
    }
    trigger.dataset.codexppModelControlsExpanded = "true";
    if (composerModelMenuFingerprintAllowed())
        state.composerModelControlsExpandedForOpenMenu = true;
    advancedToggle.click();
}
function reconcileComposerModelCatalogAfterRefresh() {
    const requestId = `${Date.now()}-${Math.random().toString(16).slice(2)}`;
    return new Promise((resolve) => {
        let settled = false;
        const finish = (detail) => {
            if (settled)
                return;
            settled = true;
            clearTimeout(timer);
            window.removeEventListener(COMPOSER_MODEL_CATALOG_RECONCILE_COMPLETE, onComplete);
            resolve(detail);
        };
        const onComplete = (event) => {
            const detail = event instanceof CustomEvent ? event.detail : null;
            if (detail?.requestId !== requestId)
                return;
            finish(detail);
        };
        const timer = setTimeout(() => finish(null), 1500);
        window.addEventListener(COMPOSER_MODEL_CATALOG_RECONCILE_COMPLETE, onComplete);
        window.dispatchEvent(new CustomEvent(COMPOSER_MODEL_CATALOG_RECONCILE_REQUEST, {
            detail: { requestId },
        }));
    });
}
function composerModelIds(value) {
    if (!Array.isArray(value))
        return [];
    const result = [];
    const seen = new Set();
    for (const item of value) {
        const id = typeof item === "string"
            ? item.trim()
            : String(item?.id ?? item?.model ?? item?.slug ?? "").trim();
        const key = id.toLowerCase();
        if (!id || seen.has(key))
            continue;
        seen.add(key);
        result.push(id);
    }
    return result;
}
function composerModelIdIsHiddenLegacy(model) {
    // The server-owned catalog is authoritative. The client must never hide a
    // returned model, including legacy-looking GPT/Codex IDs and GLM Flash.
    return false;
}
function composerModelMenuFingerprintAllowed() {
    // Nearest compatible menu adapter: 6511 and later use the new two-panel
    // structure. Earlier fingerprints retain the published 1.9.7 path.
    const version = /^chatgpt-(\d+)\.(\d+)\.(\d+)(?:\.|$)/.exec(state.officialRuntimeFingerprintId || "");
    const baseline = /^chatgpt-(\d+)\.(\d+)\.(\d+)$/.exec(COMPOSER_MODEL_MENU_FINGERPRINT);
    if (!version || !baseline)
        return false;
    for (let index = 1; index <= 3; index += 1) {
        const difference = Number(version[index]) - Number(baseline[index]);
        if (difference !== 0)
            return difference > 0;
    }
    return true;
}
function composerModelMenuItemIsHiddenLegacy(item) {
    const modelId = String(item?.dataset?.codexppAuthoritativeModelId || "").trim();
    const text = String(item?.textContent || "").replace(/\s+/g, " ").trim();
    return composerModelIdIsHiddenLegacy(modelId || text);
}
function hideRetiredComposerModelRowsFor6511() {
    if (!composerModelMenuFingerprintAllowed())
        return 0;
    let hiddenRows = 0;
    // Some 6511 portal revisions omit the data-model-picker-view marker and
    // hashed ModelList class. Keep the adapter local to selectable menu rows
    // so the 1.9.7 handler and surrounding controls remain untouched.
    const rows = document.querySelectorAll('[role="menuitemradio"],[role="option"],[role="menuitem"],[data-radix-collection-item]');
    for (const row of Array.from(rows)) {
        if (!(row instanceof HTMLElement) || !composerModelMenuItemIsHiddenLegacy(row))
            continue;
        row.remove();
        hiddenRows += 1;
    }
    // A few native revisions omit both role and radix markers on the visible
    // row wrapper. In that case find a text leaf inside an open menu and climb
    // only to that menu's direct child; never remove the menu itself.
    for (const menu of Array.from(document.querySelectorAll('[role="menu"]'))) {
        for (const leaf of Array.from(menu.querySelectorAll('span,div'))) {
            if (leaf.children.length > 0 || !composerModelMenuItemIsHiddenLegacy(leaf))
                continue;
            let row = leaf;
            while (row.parentElement && row.parentElement !== menu)
                row = row.parentElement;
            if (row === menu || !row.isConnected || !composerModelMenuItemIsHiddenLegacy(row))
                continue;
            row.remove();
            hiddenRows += 1;
        }
    }
    return hiddenRows;
}
function composerTeamLabelsFromCatalog(models) {
    const labels = new Map();
    for (const entry of Array.isArray(models) ? models : []) {
        if (typeof entry?.id !== "string" || !/^team:[0-9]+$/.test(entry.id) || typeof entry.label !== "string") continue;
        const name = entry.label.trim();
        if (name && name.length <= 1024 && !/[\u0000-\u001f\u007f]/.test(name)) labels.set(entry.id, name);
    }
    return labels;
}
function composerModelDisplayLabel(model) {
    const normalized = String(model || "").trim();
    const knownLabels = {
        "gpt-5.6-sol": "GPT-5.6 Sol",
        "gpt-5.6-terra": "GPT-5.6 Terra",
        "gpt-5.5": "GPT-5.5",
        "gpt-5.4": "GPT-5.4",
        "gpt-5.4-mini": "GPT-5.4 Mini",
        "codex-auto-review": "Codex Auto Review",
        "gpt-5.3-codex-spark": "GPT-5.3 Codex Spark",
        "gpt-6-astra": "GPT-6 Astra",
        "gpt-image-1.5": "GPT Image 1.5",
        "gpt-image-2": "GPT Image 2",
    };
    return knownLabels[normalized.toLowerCase()] ?? normalized;
}
function composerModelCatalogDisplayLabel(model) {
    const normalized = String(model || "").trim();
    if (normalized.startsWith("team:")) return (state.benefitRelayModelSourceActive && state.modelSourceProvider && state.composerTeamLabels.get(normalized)) || normalized;
    return composerModelDisplayLabel(model);
}
function ensureComposerModelMenuStyles() {
    if (document.getElementById("codexpp-authoritative-model-menu-style"))
        return;
    const style = document.createElement("style");
    style.id = "codexpp-authoritative-model-menu-style";
    style.textContent = `
      [data-codexpp-authoritative-model-id] svg,
      [data-codexpp-authoritative-model-id] [data-codexpp-native-model-indicator="true"],
      [data-codexpp-authoritative-model-id] [data-codexpp-authoritative-model-check="true"] {
        display: none !important;
      }
      [data-codexpp-authoritative-model-id] {
        position: relative !important;
        padding-inline-end: 34px !important;
      }
      [data-codexpp-authoritative-model-id][data-codexpp-authoritative-selected="true"]::after {
        content: "✓";
        position: absolute;
        inset-inline-end: 12px;
        top: 50%;
        transform: translateY(-50%);
        margin: 0;
        padding: 0;
        line-height: 1;
        pointer-events: none;
      }
    `;
    document.head.appendChild(style);
}
function ensureBenefitRelayRechargeTagStyles() {
    if (document.getElementById("codexpp-benefit-relay-recharge-tag-style"))
        return;
    const style = document.createElement("style");
    style.id = "codexpp-benefit-relay-recharge-tag-style";
    style.textContent = `
      a[href$="#codexpp-recharge"] {
        display: inline-flex !important;
        align-items: center;
        justify-content: center;
        min-height: 28px;
        padding: 4px 12px;
        border-radius: 9999px;
        background: #2563eb;
        color: #ffffff !important;
        font-weight: 600;
        line-height: 1.25;
        text-decoration: none !important;
        cursor: pointer;
      }
      a[href$="#codexpp-recharge"]:hover {
        background: #1d4ed8;
      }
    `;
    document.head.appendChild(style);
}
function isBenefitRelayRechargeAnchor(anchor) {
    if ((anchor.textContent || "").trim() !== "充值")
        return false;
    try {
        const url = new URL(anchor.href, window.location.href);
        const path = url.pathname.replace(/\/+$/, "");
        const host = url.hostname.toLowerCase();
        // Historical response cards still use the old URL; route them through
        // the same IPC handler, which always opens the current recharge page.
        const rechargePage = ((host === "www.example.invalid" || host === "example.invalid") && path === "/panel") ||
            (host === "panel.example.invalid" && path === "/sign-in");
        return url.protocol === "https:" &&
            !url.username && !url.password && (!url.port || url.port === "443") &&
            rechargePage &&
            url.hash === "#codexpp-recharge";
    }
    catch {
        return false;
    }
}
function composerModelMenuTextLooksLikeModel(item) {
    const text = (item.textContent || "").trim();
    return !!text && text.length <= 120 && (/(?:^|\b)(?:gpt|codex|deepseek|qwen|qwq|glm)[-_ .\d]/i.test(text) ||
        (state.benefitRelayModelSourceActive && /^(?:gpt\s+)?image[-_ .\d]/i.test(text)) ||
        /^(?:\d+(?:\.\d+)+(?:\s+\S+)?|通义\S*|千问\S*|智谱\S*)$/i.test(text));
}
function composerModelMenuItemIsSelectableRow(item) {
    if (!(item instanceof HTMLElement))
        return false;
    if (item.hasAttribute("aria-expanded") ||
        item.getAttribute("aria-haspopup") === "menu")
        return false;
    const role = item.getAttribute("role");
    return role === "menuitemradio" || role === "option" || role === "menuitem" ||
        item.hasAttribute("data-radix-collection-item");
}
function composerModelMenuItemIsAuthoritativeCatalogRow(item, list = null) {
    if (!state.benefitRelayModelSourceActive ||
        state.composerModelCatalogModels.length === 0 ||
        !composerModelMenuItemIsSelectableRow(item))
        return false;
    if (list instanceof HTMLElement)
        return item.closest('[class*="_ModelList_"]') === list;
    const picker = item.closest("[data-model-picker-view]");
    if (!(picker instanceof HTMLElement))
        return false;
    const modelList = picker.querySelector('[class*="_ModelList_"]');
    return modelList instanceof HTMLElement && modelList.contains(item);
}
function legacyComposerModelMenuItemLooksLikeModel(item) {
    // The outer intelligence menu contains a model-shaped submenu trigger
    // (for example "gpt-5.6-sol >"). It is not a selectable model row. Treating
    // it as a row clones the backend catalog into both the outer menu and the
    // real model submenu.
    if (!composerModelMenuItemIsSelectableRow(item))
        return false;
    if (composerModelMenuItemIsAuthoritativeCatalogRow(item))
        return true;
    return composerModelMenuTextLooksLikeModel(item);
}
function modernComposerModelMenuItemLooksLikeModel(item) {
    if (!composerModelMenuItemIsSelectableRow(item))
        return false;
    if (composerModelMenuItemIsAuthoritativeCatalogRow(item))
        return true;
    const role = item.getAttribute("role");
    if (role === "menuitem")
        return false;
    return composerModelMenuTextLooksLikeModel(item);
}
function composerModelMenuItemLooksLikeModel(item) {
    return state.composerModelLayoutProfile === "legacy-codex"
        ? legacyComposerModelMenuItemLooksLikeModel(item)
        : modernComposerModelMenuItemLooksLikeModel(item);
}
function composerModelMenuLabelTarget(item) {
    const leaves = Array.from(item.querySelectorAll("span,div"))
        .filter((element) => element instanceof HTMLElement &&
        element.children.length === 0 &&
        !element.closest('[aria-hidden="true"]') &&
        !!element.textContent?.trim());
    return leaves.find((element) => composerModelMenuItemLooksLikeModel(element)) ??
        leaves.find((element) => !/^[✓✔]$/.test(element.textContent?.trim() || "")) ??
        null;
}
function updateComposerModelMenuItem(item, model, selected, fingerprintLabel = null) {
    ensureComposerModelMenuStyles();
    const displayLabel = composerModelDisplayLabel(model);
    if (item.hidden)
        item.hidden = false;
    if (item.style.getPropertyValue("display"))
        item.style.removeProperty("display");
    if (item.dataset.codexppAuthoritativeModelId !== model)
        item.dataset.codexppAuthoritativeModelId = model;
    if (item.getAttribute("aria-label") !== model)
        item.setAttribute("aria-label", model);
    const checked = selected ? "true" : "false";
    if (item.getAttribute("aria-checked") !== checked)
        item.setAttribute("aria-checked", checked);
    const radixState = selected ? "checked" : "unchecked";
    if (item.getAttribute("data-state") !== radixState)
        item.setAttribute("data-state", radixState);
    item.dataset.codexppAuthoritativeSelected = selected ? "true" : "false";
    for (const indicator of item.querySelectorAll('[data-state="checked"],[data-state="unchecked"]')) {
        if (indicator.getAttribute("data-state") !== radixState)
            indicator.setAttribute("data-state", radixState);
        if (indicator instanceof HTMLElement &&
            !indicator.hasAttribute("data-codexpp-authoritative-model-check")) {
            indicator.dataset.codexppNativeModelIndicator = "true";
            indicator.style.setProperty("display", "none", "important");
        }
    }
    for (const staleCheck of item.querySelectorAll('[data-codexpp-authoritative-model-check="true"]'))
        staleCheck.remove();
    const label = fingerprintLabel ?? composerModelMenuLabelTarget(item);
    if (label && label.textContent !== displayLabel)
        label.textContent = displayLabel;
    else if (!label && item.textContent !== displayLabel)
        item.textContent = displayLabel;
}
function selectComposerModelFromMenuItem(item) {
    const selectedModel = item.dataset.codexppAuthoritativeModelId;
    if (!selectedModel)
        return;
    if (state.composerModelSelectionInFlight)
        return;
    item.setAttribute("aria-busy", "true");
    state.composerModelSelectionInFlight = electron_1.ipcRenderer
        .invoke("codexpp:set-active-agent-provider-model", selectedModel)
        .then((result) => {
        if (!result?.ok)
            throw new Error(String(result?.error || "模型切换失败"));
        const confirmedModel = String(result.model || "").trim();
        if (confirmedModel.toLowerCase() !== selectedModel.toLowerCase())
            throw new Error(`模型切换返回不一致：请求 ${selectedModel}，实际 ${confirmedModel || "空"}`);
        state.composerModelCatalogSelectedModel = confirmedModel;
        if (result.modelSource === "aiopentool-benefit")
            syncBenefitRelayComposerModelSelection(confirmedModel);
        state.composerModelCatalogModels = composerModelIds(result.models).length > 0
            ? composerModelIds(result.models)
            : state.composerModelCatalogModels;
        refreshComposerModelSourceLabel();
        maybePatchComposerModelMenu();
        const trigger = findComposerModelTrigger();
        if (trigger instanceof HTMLElement && trigger.getAttribute("data-state") === "open")
            trigger.click();
    })
        .catch((error) => {
        plog("composer model selection failed", String(error));
        window.alert(`模型切换失败：${String(error?.message || error)}`);
    })
        .finally(() => {
        item.removeAttribute("aria-busy");
        state.composerModelSelectionInFlight = null;
    });
}

// Thread-scoped persistence is separate from the immutable legacy menu adapter.
function selectThreadScopedComposerModelFromMenuItem(item) {
    const selectedModel = item.dataset.codexppAuthoritativeModelId;
    if (!selectedModel)
        return;
    if (state.composerModelSelectionInFlight)
        return;
    const pageKey = composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding);
    const contextRevision = state.composerModelContextRevision;
    item.setAttribute("aria-busy", "true");
    state.composerModelSelectionInFlight = electron_1.ipcRenderer
        .invoke("codexpp:set-active-agent-provider-model", {
        model: selectedModel,
        pageKey,
    })
        .then((result) => {
        if (!result?.ok)
            throw new Error(String(result?.error || "模型切换失败"));
        const confirmedModel = String(result.model || "").trim();
        if (confirmedModel.toLowerCase() !== selectedModel.toLowerCase())
            throw new Error(`模型切换返回不一致：请求 ${selectedModel}，实际 ${confirmedModel || "空"}`);
        if (contextRevision !== state.composerModelContextRevision
            || pageKey !== composer_interaction_1.readComposerPresentationKey(document, state.composerInteractionBinding)) return;
        state.composerModelCatalogSelectedModel = confirmedModel;
        if (result.modelSource === "aiopentool-benefit")
            syncBenefitRelayComposerModelSelection(confirmedModel);
        if (Array.isArray(result.models)) state.composerModelCatalogPrices = result.models;
        state.composerModelCatalogModels = composerModelIds(result.models).length > 0
            ? composerModelIds(result.models)
            : state.composerModelCatalogModels;
        refreshComposerModelSourceLabel();
        patchComposerModelMenuWithPrices();
        const trigger = findComposerModelTrigger();
        if (trigger instanceof HTMLElement && trigger.getAttribute("data-state") === "open")
            trigger.click();
    })
        .catch((error) => {
        plog("composer model selection failed", String(error));
        window.alert(`模型切换失败：${String(error?.message || error)}`);
    })
        .finally(() => {
        item.removeAttribute("aria-busy");
        state.composerModelSelectionInFlight = null;
    });
}
function updateComposerModelSubmenuTrigger() {
    const selectedModel = String(state.composerModelCatalogSelectedModel || "").trim();
    if (!selectedModel)
        return;
    const displayLabel = composerModelDisplayLabel(selectedModel);
    const triggers = document.querySelectorAll('[aria-haspopup="menu"],[aria-expanded]');
    for (const trigger of triggers) {
        const parts = composerModelSubmenuTriggerParts(trigger);
        if (!parts)
            continue;
        if (parts.combinedMatch) {
            const next = `${parts.combinedMatch[1]}${displayLabel}${parts.combinedMatch[3]}`;
            if (parts.value.textContent !== next)
                parts.value.textContent = next;
        }
        else if (parts.value.textContent !== displayLabel) {
            parts.value.textContent = displayLabel;
        }
    }
}
function fingerprintComposerModelLabelTarget(item) {
    // The native advanced panel is mounted with aria-hidden=true while the
    // slider is visible. Only ignore hidden indicators INSIDE the row; an
    // inactive ancestor must not make us replace the whole React-owned row.
    return Array.from(item.querySelectorAll("span,div")).find((element) => {
        const hidden = element.closest('[aria-hidden="true"]');
        return element.children.length === 0 && element.childNodes.length === 1 &&
            element.firstChild?.nodeType === 3 && !!element.textContent?.trim() &&
            (!hidden || !item.contains(hidden));
    }) ?? null;
}
function writeFingerprintComposerModelLabel(label, text) {
    if (label?.childNodes.length === 1 && label.firstChild?.nodeType === 3 &&
        label.firstChild.nodeValue !== text)
        label.firstChild.nodeValue = text;
}
function clearFingerprintTeamPresentation() {
    for (const picker of document.querySelectorAll('[data-model-picker-view]')) {
        for (const row of picker.querySelectorAll('[data-codexpp-authoritative-model-id]')) {
            if (!row.dataset.codexppAuthoritativeModelId?.startsWith("team:")) continue;
            row.hidden = true;
            row.style.setProperty("display", "none", "important");
            delete row.dataset.codexppAuthoritativeModelId;
            delete row.dataset.codexppAuthoritativeSelected;
            row.removeAttribute("aria-label");
            row.setAttribute("aria-checked", "false");
            row.setAttribute("data-state", "unchecked");
            row.dataset.codexppVacantTeamRow = "true";
            writeFingerprintComposerModelLabel(fingerprintComposerModelLabelTarget(row), "模型");
        }
        const toggle = picker.querySelector('[class*="_ViewToggleModelLabel_"]');
        if (toggle?.dataset.codexppTeamCaption) {
            const label = toggle.children.length ? fingerprintComposerModelLabelTarget(toggle) : toggle;
            if (label?.textContent === toggle.dataset.codexppTeamCaption) writeFingerprintComposerModelLabel(label, "模型");
            delete toggle.dataset.codexppTeamCaption;
        }
    }
}
function patchFingerprintComposerModelMenu() {
    const models = state.composerModelCatalogModels.filter((model) => !composerModelIdIsHiddenLegacy(model));
    // 6511+ can briefly mount the native list before the active provider
    // promise resolves. Hide retired 5.3/5.4 rows during that gap as well;
    // otherwise the native rows flash back into the menu and remain selectable.
    if (!state.modelSourceProvider) {
        let hiddenRows = hideRetiredComposerModelRowsFor6511();
        for (const picker of document.querySelectorAll('[data-model-picker-view]')) {
            const list = picker.querySelector('[class*="_ModelList_"]');
            if (!list)
                continue;
            for (const item of Array.from(list.querySelectorAll('[role="menuitemradio"],[role="option"],[role="menuitem"]'))) {
                if (!composerModelMenuItemIsHiddenLegacy(item))
                    continue;
                item.remove();
                hiddenRows += 1;
            }
        }
        return hiddenRows;
    }
    if (models.length === 0)
        return 0;
    let patchedRows = 0;
    for (const picker of document.querySelectorAll('[data-model-picker-view]')) {
        // Both native panels share role=menu. The simple-panel view-toggle is
        // role=menuitem without aria-haspopup/expanded; the slider is another
        // textless menuitem. Neither is a selectable model or a stale row.
        const list = picker.querySelector('[class*="_ModelList_"]');
        if (!list)
            continue; // Unknown future structure: leave native controls usable.
        // Remove retired rows before classifying current model rows. Some
        // native 6511 labels do not match the model-text heuristic, so a
        // late filter would otherwise leave 5.3 visible indefinitely.
        for (const staleRow of Array.from(list.querySelectorAll('[role="menuitemradio"],[role="option"],[role="menuitem"]'))) {
            if (composerModelMenuItemIsHiddenLegacy(staleRow))
                staleRow.remove();
        }
        const items = Array.from(list.querySelectorAll('[role="menuitemradio"]'))
            .filter((item) => item.closest('[data-model-picker-view]') === picker &&
            !item.hasAttribute("aria-expanded") && item.getAttribute("aria-haspopup") !== "menu" &&
            (item.hasAttribute("data-codexpp-authoritative-model-id") ||
                composerModelMenuItemIsAuthoritativeCatalogRow(item, list) ||
                composerModelMenuTextLooksLikeModel(item) || /^(?:GPT[- ]?)?6\s+Astra\s*[✓✔]?$/i.test(item.textContent?.trim() || "")))
            .filter((item) => {
            return fingerprintComposerModelLabelTarget(item) !== null;
        });
        const template = items[items.length - 1];
        while (items.length < models.length && template?.parentElement) {
            const clone = template.cloneNode(true);
            template.parentElement.insertBefore(clone, items[items.length - 1]?.nextSibling ?? null);
            items.push(clone);
        }
        for (let index = 0; index < items.length; index += 1) {
            const item = items[index];
            const model = models[index];
            if (!model) {
                item.remove();
                continue;
            }
            const label = fingerprintComposerModelLabelTarget(item);
            if (!label)
                continue;
            writeFingerprintComposerModelLabel(label, composerModelDisplayLabel(model));
            updateComposerModelMenuItem(item, model, model.toLowerCase() === state.composerModelCatalogSelectedModel?.toLowerCase(), label);
            patchedRows += 1;
        }
        const selectedModel = state.composerModelCatalogSelectedModel;
        const toggleModel = picker.querySelector('[class*="_ViewToggleModelLabel_"]');
        if (selectedModel && toggleModel) {
            const label = toggleModel.children.length === 0 ? toggleModel : fingerprintComposerModelLabelTarget(toggleModel);
            writeFingerprintComposerModelLabel(label, composerModelDisplayLabel(selectedModel).replace(/^GPT-/i, ""));
        }
    }
    return patchedRows + hideRetiredComposerModelRowsFor6511();
}
function patchTeamComposerModelLabels() {
    if (!state.benefitRelayModelSourceActive || !state.modelSourceProvider) return;
    for (const row of document.querySelectorAll('[data-codexpp-authoritative-model-id^="team:"]')) {
        const model = row.dataset.codexppAuthoritativeModelId;
        if (!model) continue;
        const label = fingerprintComposerModelLabelTarget(row);
        if (label) writeFingerprintComposerModelLabel(label, composerModelCatalogDisplayLabel(model));
        row.setAttribute("aria-label", composerModelCatalogDisplayLabel(model));
    }
    const selected = String(state.composerModelCatalogSelectedModel || "").trim();
    if (!selected.startsWith("team:")) return;
    for (const picker of document.querySelectorAll('[data-model-picker-view]')) {
        const toggle = picker.querySelector('[class*="_ViewToggleModelLabel_"]');
        if (!toggle) continue;
        const label = toggle.children.length === 0 ? toggle : fingerprintComposerModelLabelTarget(toggle);
        if (label) writeFingerprintComposerModelLabel(label, composerModelCatalogDisplayLabel(selected).replace(/^GPT-/i, ""));
        toggle.dataset.codexppTeamCaption = label?.textContent || composerModelCatalogDisplayLabel(selected);
    }
}
function prepareFingerprintTeamRows() {
    if (!state.modelSourceProvider || !state.composerModelCatalogModels.length) {
        clearFingerprintTeamPresentation();
        return;
    }
    for (const picker of document.querySelectorAll('[data-model-picker-view]')) {
        for (const row of picker.querySelectorAll('[data-codexppVacantTeamRow="true"]')) {
            if (!row.dataset.codexppAuthoritativeModelId) row.dataset.codexppAuthoritativeModelId = 'team:pending';
        }
    }
}
function patchComposerModelMenuWithPrices() {
    prepareFingerprintTeamRows();
    const result = maybePatchComposerModelMenu();
    patchTeamComposerModelLabels();
    model_price_multiplier_1.renderModelPriceMultipliers(document, state.modelSourceProvider ? state.composerModelCatalogPrices : []);
    return result;
}
function maybePatchComposerModelMenu() {
    if (composerModelMenuFingerprintAllowed())
        return patchFingerprintComposerModelMenu();
    const models = state.composerModelCatalogModels;
    if (models.length === 0 || !state.modelSourceProvider)
        return 0;
    let patchedRows = 0;
    const menus = Array.from(document.querySelectorAll('[role="menu"]'));
    for (const menu of menus) {
        if (!(menu instanceof HTMLElement))
            continue;
        const directRows = Array.from(menu.querySelectorAll('[role="menuitemradio"],[role="option"],[role="menuitem"]'))
            .filter((item) => item instanceof HTMLElement &&
            item.closest('[role="menu"]') === menu);
        const items = directRows.filter((item) => item.hasAttribute("data-codexpp-authoritative-model-id") ||
            composerModelMenuItemLooksLikeModel(item));
        if (items.length === 0)
            continue;
        for (const staleRow of directRows) {
            if (items.includes(staleRow))
                continue;
            const text = (staleRow.textContent || "").trim();
            if (!text || /^[✓✔]$/.test(text))
                staleRow.remove();
        }
        const template = items[items.length - 1];
        while (items.length < models.length && template?.parentElement) {
            const clone = template.cloneNode(true);
            template.parentElement.insertBefore(clone, items[items.length - 1]?.nextSibling ?? null);
            items.push(clone);
        }
        for (let index = 0; index < items.length; index += 1) {
            const item = items[index];
            const model = models[index];
            if (!model) {
                item.remove();
                continue;
            }
            updateComposerModelMenuItem(item, model, model.toLowerCase() === state.composerModelCatalogSelectedModel?.toLowerCase());
            patchedRows += 1;
        }
    }
    updateComposerModelSubmenuTrigger();
    return patchedRows;
}
function reloadComposerModelMenuWhenNativeRowsStayEmpty(control) {
    if (state.composerModelCatalogFallbackReloadScheduled ||
        state.composerModelCatalogModels.length === 0)
        return;
    const retryDelays = [0, 50, 150, 300, 600];
    let retryIndex = 0;
    const verify = () => {
        if (!control.isConnected ||
            state.composerModelCatalogFallbackReloadScheduled ||
            state.composerModelCatalogModels.length === 0)
            return;
        if (patchComposerModelMenuWithPrices() > 0)
            return;
        const delayMs = retryDelays[retryIndex++];
        if (delayMs !== undefined) {
            setTimeout(verify, delayMs);
            return;
        }
        state.composerModelCatalogFallbackReloadScheduled = true;
        try {
            window.sessionStorage.setItem(COMPOSER_MODEL_CATALOG_REOPEN_KEY, JSON.stringify({
                requestedAt: Date.now(),
                provider: state.modelSourceProvider,
                modelCount: state.composerModelCatalogModels.length,
            }));
        }
        catch { }
        plog("composer model menu had no native rows after refresh; reloading renderer once", JSON.stringify({
            provider: state.modelSourceProvider,
            modelCount: state.composerModelCatalogModels.length,
        }));
        window.location.reload();
    };
    verify();
}
function maybeReopenComposerModelMenuAfterCatalogReload() {
    if (state.composerModelCatalogReopenConsumed)
        return;
    const storage = availableSessionStorage();
    if (!storage)
        return;
    let pending = null;
    try {
        pending = JSON.parse(storage.getItem(COMPOSER_MODEL_CATALOG_REOPEN_KEY) || "null");
    }
    catch {
        try {
            storage.removeItem(COMPOSER_MODEL_CATALOG_REOPEN_KEY);
        }
        catch { }
        return;
    }
    if (!pending || Date.now() - Number(pending.requestedAt || 0) > 10000) {
        if (pending) {
            try {
                storage.removeItem(COMPOSER_MODEL_CATALOG_REOPEN_KEY);
            }
            catch { }
        }
        return;
    }
    const control = findComposerModelTrigger();
    if (!(control instanceof HTMLElement))
        return;
    state.composerModelCatalogReopenConsumed = true;
    try {
        storage.removeItem(COMPOSER_MODEL_CATALOG_REOPEN_KEY);
    }
    catch { }
    state.composerModelCatalogRefreshReplayControls.add(control);
    setTimeout(() => {
        if (control.isConnected)
            control.click();
    }, 50);
}
function availableSessionStorage() {
    try {
        return window.sessionStorage || null;
    }
    catch {
        return null;
    }
}
function refreshActiveProviderModelsBeforeComposerMenu(control) {
    if (state.composerModelCatalogRefreshReplayControls.has(control)) {
        state.composerModelCatalogRefreshReplayControls.delete(control);
        return false;
    }
    // Keep the stable 1.9.7 ordering. React/Radix tears down the open portal
    // when the authoritative model list arrives, so refreshing after opening
    // makes the 6511 picker flash and disappear.
    if (control.getAttribute("data-state") === "open")
        return false;
    if (state.modelSourceProvider !== "deepseek" && state.modelSourceProvider !== "qwen" && state.modelSourceProvider !== "zhipu" && state.modelSourceProvider !== "relay")
        return false;
    if (state.composerModelCatalogRefreshInFlight)
        return true;
    plog("model-catalog.refresh.request", {
        provider: state.modelSourceProvider,
        selectedModel: state.composerModelCatalogSelectedModel,
        cachedCount: state.composerModelCatalogModels.length,
    });
    control.setAttribute("aria-busy", "true");
    let refreshed = null;
    const refreshRevision = state.composerModelContextRevision;
    state.composerModelCatalogRefreshInFlight = electron_1.ipcRenderer
        .invoke("codexpp:refresh-active-agent-provider-models")
        .then((result) => {
        if (refreshRevision !== state.composerModelContextRevision) return null;
        plog("model-catalog.refresh.ipc-result", {
            ok: Boolean(result?.ok),
            model: result?.model ?? null,
            count: Array.isArray(result?.models) ? result.models.length : 0,
            models: composerModelIds(result?.models),
        });
        if (!result?.ok)
            return null;
        refreshed = result;
        return reconcileComposerModelCatalogAfterRefresh();
    })
        .catch((error) => {
        plog("composer model catalog refresh failed", String(error));
        return null;
    })
        .then((reconciled) => {
        state.composerModelCatalogRefreshInFlight = null;
        control.removeAttribute("aria-busy");
        if (refreshRevision !== state.composerModelContextRevision) return;
        const models = composerModelIds(reconciled?.models).length > 0
            ? composerModelIds(reconciled.models)
            : composerModelIds(refreshed?.models);
        if (models.length > 0) {
            state.composerModelCatalogModels = models;
            state.composerModelCatalogPrices = composerModelIds(reconciled?.models).length > 0 ? reconciled.models : (refreshed?.models ?? []);
            // Catalog refresh cannot choose a model for the current conversation.
        }
        plog("model-catalog.refresh.reconciled", {
            count: models.length,
            models,
            selectedModel: state.composerModelCatalogSelectedModel,
            reconciled: Boolean(reconciled),
        });
        refreshComposerModelSourceLabel();
        if (!control.isConnected)
            return;
        state.composerModelCatalogRefreshReplayControls.add(control);
        control.click();
        plog("model-catalog.refresh.replay-click", {
            fingerprint: state.officialRuntimeFingerprintId,
            menuCount: document.querySelectorAll('[data-model-picker-view],[role="menu"]').length,
            modelCount: state.composerModelCatalogModels.length,
        });
        // 6511 mounts its Radix portal asynchronously after the replay click.
        // Its MutationObserver will patch the rows when the portal appears;
        // reloading the whole renderer here makes the picker flash/disappear.
        if (!composerModelMenuFingerprintAllowed())
            reloadComposerModelMenuWhenNativeRowsStayEmpty(control);
    });
    return true;
}
function showComposerModelCatalogRefreshProgress(control) {
    if (!(control instanceof HTMLElement) || state.composerModelCatalogRefreshProgressControls.has(control))
        return;
    state.composerModelCatalogRefreshProgressControls.add(control);
    state.composerModelCatalogRefreshPreviousAriaBusy.set(control, control.getAttribute("aria-busy"));
    control.setAttribute("aria-busy", "true");
    const progress = document.createElement("progress");
    progress.dataset.codexppModelCatalogRefreshProgress = "true";
    progress.removeAttribute("value");
    progress.setAttribute("aria-label", "正在刷新模型");
    const rect = control.getBoundingClientRect();
    progress.style.cssText = `display:block;position:fixed;left:${Math.max(0, rect.left)}px;top:${Math.max(0, rect.bottom - 3)}px;width:${Math.max(24, rect.width)}px;height:3px;z-index:2147483647;pointer-events:none;accent-color:#2563eb;`;
    (document.body || control).append(progress);
    state.composerModelCatalogRefreshProgressElements.set(control, progress);
    control.dataset.codexppModelRefreshStartedAt = String(Date.now());
}
function hideComposerModelCatalogRefreshProgress(control) {
    if (!(control instanceof HTMLElement))
        return;
    state.composerModelCatalogRefreshProgressElements.get(control)?.remove();
    control.querySelector('[data-codexpp-model-catalog-refresh-progress="true"]')?.remove();
    state.composerModelCatalogRefreshProgressElements.delete(control);
    delete control.dataset.codexppModelRefreshStartedAt;
    const previousAriaBusy = state.composerModelCatalogRefreshPreviousAriaBusy.get(control);
    state.composerModelCatalogRefreshPreviousAriaBusy.delete(control);
    state.composerModelCatalogRefreshProgressControls.delete(control);
    if (previousAriaBusy === null || previousAriaBusy === undefined)
        control.removeAttribute("aria-busy");
    else
        control.setAttribute("aria-busy", previousAriaBusy);
}
function onDocumentClick(e) {
    const target = e.target instanceof Element ? e.target : null;
    const rechargeAnchor = target?.closest("a[href]");
    if (rechargeAnchor instanceof HTMLAnchorElement && isBenefitRelayRechargeAnchor(rechargeAnchor)) {
        e.preventDefault();
        e.stopImmediatePropagation();
        void electron_1.ipcRenderer.invoke("codexpp:open-aiopentool-benefit-relay-details")
            .catch((error) => plog("open benefit relay recharge page failed", String(error)));
        return;
    }
    const modelItem = target?.closest("[data-codexpp-authoritative-model-id]");
    if (modelItem instanceof HTMLElement) {
        e.preventDefault();
        e.stopImmediatePropagation();
        selectThreadScopedComposerModelFromMenuItem(modelItem);
        return;
    }
    // 6511 switches between the compact slider panel and the model list by
    // changing attributes on an already-mounted portal (no childList record),
    // so the document MutationObserver cannot see the view change. Reconcile
    // once after the native toggle commits to hide retired rows that reappear.
    const modelViewToggle = target?.closest('[data-model-picker-view-toggle]') ??
        target?.closest('[data-model-picker-view]');
    if (modelViewToggle && composerModelMenuFingerprintAllowed()) {
        setTimeout(() => {
            if (composerModelMenuFingerprintAllowed())
                patchComposerModelMenuWithPrices();
        }, 0);
    }
    const control = target?.closest("[role='link'],[role='menuitem'],button,a");
    if (!(control instanceof HTMLElement))
        return;
    if (isLikelyManagedAccountProfileMenuTrigger(control))
        scheduleManagedLogoutMenuReconciliation();
    if (control === findComposerModelTrigger() && refreshActiveProviderModelsBeforeComposerMenu(control)) {
        e.preventDefault();
        e.stopImmediatePropagation();
        return;
    }
    if (isNativeLogoutControl(control)) {
        if (state.nonOfficialLogoutControls.has(control)) {
            state.nonOfficialLogoutControls.delete(control);
            return;
        }
        e.preventDefault();
        e.stopImmediatePropagation();
        const restoreClosingProgress = showLogoutClosingProgress(control);
        void electron_1.ipcRenderer.invoke("codexpp:prepare-non-official-logout")
            .then((result) => {
            if (result?.handled === true)
                return;
            restoreClosingProgress();
            if (!control.isConnected)
                return;
            state.nonOfficialLogoutControls.add(control);
            control.click();
        })
            .catch((error) => {
            restoreClosingProgress();
            plog("non-official logout cleanup failed", String(error));
        });
        return;
    }
    if (!localizeBackToAppLabel(control.textContent || ""))
        return;
    setTimeout(() => {
        setSettingsSurfaceVisible(false, "back-to-app");
    }, 0);
}
async function maybeInjectNonOfficialLogoutEntry() {
    const selector = "[data-codexpp-non-official-logout]";
    if (document.querySelector(selector) || state.nonOfficialLogoutEntryCheckInFlight)
        return;
    const menus = visibleAccountProfileMenus()
        .filter((menu) => menu instanceof HTMLElement && isVisibleElement(menu));
    const menu = menus.find((candidate) => Array.from(candidate.querySelectorAll("[role='menuitem'],button,a"))
        .some((control) => /^(?:设置|Settings)$/i.test(compactSettingsText(control.textContent || ""))));
    if (!(menu instanceof HTMLElement))
        return;
    const settingsControl = Array.from(menu.querySelectorAll("[role='menuitem'],button,a"))
        .find((control) => /^(?:设置|Settings)$/i.test(compactSettingsText(control.textContent || "")));
    if (!(settingsControl instanceof HTMLElement) || !settingsControl.parentElement)
        return;
    state.nonOfficialLogoutEntryCheckInFlight = true;
    try {
        const status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
        if (status?.nonOfficialManaged !== true || !settingsControl.isConnected)
            return;
        if (document.querySelector(selector))
            return;
        const entry = settingsControl.cloneNode(true);
        if (!(entry instanceof HTMLElement))
            return;
        for (const element of [entry, ...Array.from(entry.querySelectorAll("*"))]) {
            element.removeAttribute("id");
            element.removeAttribute("aria-current");
            element.removeAttribute("aria-expanded");
            element.removeAttribute("aria-controls");
            element.removeAttribute("data-state");
        }
        entry.dataset.codexpp = "non-official-logout";
        entry.dataset.codexppNonOfficialLogout = "true";
        entry.setAttribute("aria-label", "退出登录");
        const label = [entry, ...Array.from(entry.querySelectorAll("*"))]
            .find((element) => element instanceof HTMLElement &&
            element.children.length === 0 &&
            /^(?:设置|Settings)$/i.test(compactSettingsText(element.textContent || "")));
        if (!(label instanceof HTMLElement))
            return;
        replaceLeafTextPreservingNodeIdentity(label, "退出登录");
        const icon = entry.querySelector("svg");
        if (icon instanceof SVGElement) {
            icon.setAttribute("viewBox", "0 0 20 20");
            icon.innerHTML = '<path d="M8.25 4.25H5.5A1.75 1.75 0 0 0 3.75 6v8A1.75 1.75 0 0 0 5.5 15.75h2.75M11.5 6.5 15 10l-3.5 3.5M7.25 10H15" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"/>';
        }
        settingsControl.insertAdjacentElement("afterend", entry);
        plog("non-official logout entry injected", {
            provider: status.activeProvider || "non-official",
        });
    }
    catch (error) {
        plog("non-official logout entry check failed", String(error));
    }
    finally {
        state.nonOfficialLogoutEntryCheckInFlight = false;
    }
}
function visibleAccountProfileMenus() {
    const seen = new Set();
    return Array.from(document.querySelectorAll("[role='menu'],[data-radix-menu-content],[data-state='open'][data-side]"))
        .filter((menu) => menu instanceof HTMLElement && isVisibleElement(menu))
        .filter((menu) => {
        if (seen.has(menu))
            return false;
        seen.add(menu);
        return true;
    });
}
function isNativeLogoutControl(control) {
    const text = compactSettingsText(control.textContent || "");
    const ariaLabel = compactSettingsText(control.getAttribute("aria-label") || "");
    return /^(?:退出登录|Sign out|Log out|Logout)$/i.test(text) ||
        /^(?:退出登录|Sign out|Log out|Logout)$/i.test(ariaLabel);
}
function showLogoutClosingProgress(control) {
    const previousText = control.textContent || "";
    const previousAriaBusy = control.getAttribute("aria-busy");
    const previousPointerEvents = control.style.pointerEvents;
    control.setAttribute("aria-busy", "true");
    control.style.pointerEvents = "none";
    const label = Array.from(control.querySelectorAll("*")).find((element) => element instanceof HTMLElement && element.children.length === 0 && compactSettingsText(element.textContent || "") === compactSettingsText(previousText)) || control;
    const previousLabelText = label.textContent || "";
    label.textContent = "正在关闭…";
    const progress = document.createElement("progress");
    progress.dataset.codexppLogoutClosingProgress = "true";
    progress.removeAttribute("value");
    progress.setAttribute("aria-label", "正在关闭");
    progress.style.cssText = "display:block;width:100%;height:3px;margin-top:6px;accent-color:#2563eb;";
    control.append(progress);
    return () => {
        progress.remove();
        label.textContent = previousLabelText;
        control.style.pointerEvents = previousPointerEvents;
        if (previousAriaBusy === null)
            control.removeAttribute("aria-busy");
        else
            control.setAttribute("aria-busy", previousAriaBusy);
    };
}
async function maybeInjectManagedLogoutMenuItem(force = false) {
    const menus = visibleAccountProfileMenus().filter((menu) => isManagedAccountProfileMenu(menu));
    if (menus.length === 0)
        return;
    const now = Date.now();
    if (!force &&
        state.managedLogoutAvailable !== null &&
        now - state.managedLogoutStatusCheckedAt < 1200) {
        syncManagedProfileMenuItems(menus, state.managedLogoutAvailable);
        syncManagedLogoutMenuItems(menus, state.managedLogoutAvailable);
        return;
    }
    if (state.managedLogoutStatusInFlight)
        return;
    state.managedLogoutStatusInFlight = true;
    try {
        const status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
        state.managedLogoutAvailable = status?.hasOfficialAuth !== true &&
            (status?.aiOpenToolManaged === true ||
                status?.pending === true ||
                status?.authManaged === true ||
                status?.configManaged === true ||
                status?.installerManaged === true);
        state.managedLogoutStatusCheckedAt = Date.now();
        syncManagedProfileMenuItems(menus.filter((menu) => menu.isConnected), state.managedLogoutAvailable);
        syncManagedLogoutMenuItems(menus.filter((menu) => menu.isConnected), state.managedLogoutAvailable);
    }
    catch (error) {
        state.managedLogoutAvailable = false;
        state.managedLogoutStatusCheckedAt = Date.now();
        syncManagedProfileMenuItems(menus.filter((menu) => menu.isConnected), false);
        syncManagedLogoutMenuItems(menus.filter((menu) => menu.isConnected), false);
        plog("managed logout status failed", String(error));
    }
    finally {
        state.managedLogoutStatusInFlight = false;
    }
}
function isLikelyManagedAccountProfileMenuTrigger(control) {
    for (let node = control; node instanceof HTMLElement; node = node.parentElement) {
        if (node.classList.contains("bottom-0"))
            return true;
    }
    return false;
}
function scheduleManagedLogoutMenuReconciliation() {
    for (const timer of state.managedLogoutMenuRetryTimers)
        window.clearTimeout(timer);
    state.managedLogoutMenuRetryTimers.clear();
    for (const delayMs of MANAGED_LOGOUT_MENU_RETRY_DELAYS_MS) {
        const timer = window.setTimeout(() => {
            state.managedLogoutMenuRetryTimers.delete(timer);
            if (document.querySelector("[data-codexpp-managed-logout-menu-item]"))
                return;
            void maybeInjectManagedLogoutMenuItem(true);
        }, delayMs);
        state.managedLogoutMenuRetryTimers.add(timer);
    }
}
function isManagedAccountProfileMenu(menu) {
    if (!(menu instanceof HTMLElement))
        return false;
    if (enhanced_settings_layout_1.isCurrentProfileMenu(menu, state.officialRuntimeFingerprintId))
        return true;
    const labelledBy = compactSettingsText(menu.getAttribute("aria-labelledby") || "");
    const trigger = labelledBy ? document.getElementById(labelledBy) : null;
    // The current portal may omit aria-labelledby; use the stable item shape
    // below instead of requiring the old trigger ancestry.
    let anchoredAtSidebarBottom = false;
    for (let node = trigger; node instanceof HTMLElement; node = node.parentElement) {
        if (node.classList.contains("bottom-0")) {
            anchoredAtSidebarBottom = true;
            break;
        }
    }
    // 26.1007 can render the profile menu in a portal without `bottom-0`.
    const items = Array.from(menu.querySelectorAll("[role='menuitem']"))
        .filter((item) => item instanceof HTMLElement);
    const hasDisabledProfileHeading = items.some((item) => item.getAttribute("aria-disabled") === "true");
    const hasSettingsItem = items.some((item) => /^(?:设置|Settings)(?:\s*Ctrl\+,)?$/i.test(compactSettingsText(item.textContent || "")));
    if (!hasSettingsItem)
        return false;
    if (anchoredAtSidebarBottom && hasDisabledProfileHeading)
        return true;
    // Stable account actions identify the 26.1007 lower-left profile portal.
    const labels = new Set(items.map((item) => compactSettingsText(item.textContent || "").toLowerCase()));
    // 26.1007 moved the account menu to a portal and initially exposes only
    // the disabled product heading, Show Pet and Settings. Do not wait for
    // the older Usage/Invite/Help marker set: the managed status check below
    // still keeps this branch inert for official login.
    if (hasDisabledProfileHeading && hasSettingsItem && labels.has("show pet"))
        return true;
    const currentProfileMarkers = ["show pet", "使用情况", "usage", "邀请好友", "invite friends", "帮助", "help"];
    return currentProfileMarkers.filter((marker) => labels.has(marker)).length >= 2;
}
function syncManagedProfileMenuItems(menus, hidden) {
    const hiddenLabels = /^(?:show\s*pet|显示宠物|dot|你的\s*dot|wallet|钱包|space|空间|sites?|站点)$/i;
    for (const menu of menus) {
        for (const item of Array.from(menu.querySelectorAll("[role='menuitem'],button,a"))) {
            if (!(item instanceof HTMLElement) || item.hasAttribute("data-codexpp-managed-logout-menu-item"))
                continue;
            const label = enhanced_settings_layout_1.enhancedSettingsBinding(state.officialRuntimeFingerprintId)
                ? enhanced_settings_layout_1.currentProfileActionLabel(item, state.officialRuntimeFingerprintId)
                : compactSettingsText(item.textContent || "");
            const marker = item.getAttribute("data-codexpp-hidden-profile-item");
            if (hidden && hiddenLabels.test(label)) {
                if (marker !== "true") {
                    item.setAttribute("data-codexpp-hidden-profile-item", "true");
                    item.setAttribute("data-codexpp-hidden-profile-item-aria", item.getAttribute("aria-hidden") ?? "");
                    item.setAttribute("data-codexpp-hidden-profile-item-display", item.style.display);
                }
                item.setAttribute("aria-hidden", "true");
                item.style.display = "none";
                continue;
            }
            if (marker !== "true")
                continue;
            const previousAria = item.getAttribute("data-codexpp-hidden-profile-item-aria");
            const previousDisplay = item.getAttribute("data-codexpp-hidden-profile-item-display");
            if (previousAria)
                item.setAttribute("aria-hidden", previousAria);
            else
                item.removeAttribute("aria-hidden");
            item.style.display = previousDisplay ?? "";
            item.removeAttribute("data-codexpp-hidden-profile-item");
            item.removeAttribute("data-codexpp-hidden-profile-item-aria");
            item.removeAttribute("data-codexpp-hidden-profile-item-display");
        }
    }
}
function syncManagedLogoutMenuItems(menus, enabled) {
    for (const menu of menus) {
        const injected = Array.from(menu.querySelectorAll("[data-codexpp-managed-logout-menu-item]"));
        const nativeLogout = Array.from(menu.querySelectorAll("[role='menuitem'],button,a"))
            .some((item) => item instanceof HTMLElement &&
            !item.hasAttribute("data-codexpp-managed-logout-menu-item") &&
            isNativeLogoutControl(item));
        if (!enabled || nativeLogout) {
            for (const item of injected)
                item.remove();
            continue;
        }
        if (injected.length > 0) {
            for (const duplicate of injected.slice(1))
                duplicate.remove();
            continue;
        }
        const settingsItem = Array.from(menu.querySelectorAll("[role='menuitem']"))
            .find((item) => item instanceof HTMLElement &&
            /^(?:设置|Settings)(?:\s*Ctrl\+,)?$/i.test(compactSettingsText(item.textContent || "")));
        if (!(settingsItem instanceof HTMLElement))
            continue;
        const logoutItem = settingsItem.cloneNode(true);
        if (!(logoutItem instanceof HTMLElement))
            continue;
        logoutItem.dataset.codexpp = "managed-logout-menu-item";
        logoutItem.setAttribute("data-codexpp-managed-logout-menu-item", "true");
        logoutItem.setAttribute("aria-label", "退出登录");
        logoutItem.removeAttribute("data-highlighted");
        logoutItem.removeAttribute("aria-current");
        logoutItem.querySelectorAll("[id]").forEach((element) => element.removeAttribute("id"));
        for (const leaf of Array.from(logoutItem.querySelectorAll("span,div"))) {
            if (!(leaf instanceof HTMLElement) || leaf.children.length !== 0)
                continue;
            const text = compactSettingsText(leaf.textContent || "");
            if (/^(?:设置|Settings)$/i.test(text)) {
                leaf.textContent = "退出登录";
            }
            else if (/^(?:Ctrl\+,|⌘,)$/i.test(text)) {
                leaf.remove();
            }
        }
        const icon = logoutItem.querySelector("svg");
        if (icon)
            icon.replaceWith(createManagedLogoutIcon());
        settingsItem.before(logoutItem);
        plog("managed logout menu item injected", {
            status: "ok",
            nativeLogoutPresent: false,
            injectedCount: 1,
        });
    }
}
function createManagedLogoutIcon() {
    const namespace = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(namespace, "svg");
    svg.setAttribute("width", "20");
    svg.setAttribute("height", "20");
    svg.setAttribute("viewBox", "0 0 20 20");
    svg.setAttribute("fill", "none");
    svg.setAttribute("class", "icon-xs shrink-0 opacity-75 group-focus:opacity-100 group-hover:opacity-100");
    const door = document.createElementNS(namespace, "path");
    door.setAttribute("d", "M8.25 3.25H5.75A1.5 1.5 0 0 0 4.25 4.75v10.5a1.5 1.5 0 0 0 1.5 1.5h2.5");
    door.setAttribute("stroke", "currentColor");
    door.setAttribute("stroke-width", "1.5");
    door.setAttribute("stroke-linecap", "round");
    const arrow = document.createElementNS(namespace, "path");
    arrow.setAttribute("d", "M11.25 6.5 14.75 10l-3.5 3.5M14.5 10H7.75");
    arrow.setAttribute("stroke", "currentColor");
    arrow.setAttribute("stroke-width", "1.5");
    arrow.setAttribute("stroke-linecap", "round");
    arrow.setAttribute("stroke-linejoin", "round");
    svg.append(door, arrow);
    return svg;
}
function registerSection(section) {
    state.sections.set(section.id, section);
    if (state.activePage?.kind === "tweaks")
        rerender();
    return {
        unregister: () => {
            state.sections.delete(section.id);
            if (state.activePage?.kind === "tweaks")
                rerender();
        },
    };
}
function clearSections() {
    state.sections.clear();
    // Drop registered pages too — they're owned by tweaks that just got
    // torn down by the host. Run any teardowns before forgetting them.
    for (const p of state.pages.values()) {
        try {
            p.teardown?.();
        }
        catch (e) {
            plog("page teardown failed", { id: p.id, err: String(e) });
        }
    }
    state.pages.clear();
    syncPagesGroup();
    // If we were on a registered page that no longer exists, fall back to
    // restoring Codex's view.
    if (state.activePage?.kind === "registered" &&
        !state.pages.has(state.activePage.id)) {
        restoreCodexView();
    }
    else if (state.activePage?.kind === "tweaks") {
        rerender();
    }
}
/**
 * Register a tweak-owned settings page. The runtime injects a sidebar entry
 * under a "TWEAKS" group header (which appears only when at least one page
 * is registered) and routes clicks to the page's `render(root)`.
 */
function registerPage(tweakId, manifest, page) {
    const id = page.id; // already namespaced by tweak-host as `${tweakId}:${page.id}`
    const entry = { id, tweakId, manifest, page };
    state.pages.set(id, entry);
    plog("registerPage", { id, title: page.title, tweakId });
    syncPagesGroup();
    // If the user was already on this page (hot reload), re-mount its body.
    if (state.activePage?.kind === "registered" && state.activePage.id === id) {
        rerender();
    }
    return {
        unregister: () => {
            const e = state.pages.get(id);
            if (!e)
                return;
            try {
                e.teardown?.();
            }
            catch { }
            state.pages.delete(id);
            syncPagesGroup();
            if (state.activePage?.kind === "registered" && state.activePage.id === id) {
                restoreCodexView();
            }
        },
    };
}
/** Called by the tweak host after fetching the tweak list from main. */
function setListedTweaks(list) {
    state.listedTweaks = list;
    if (state.activePage?.kind === "tweaks")
        rerender();
}
// ───────────────────────────────────────────────────────────── injection ──
function tryInject(skipGlobalLocalization = false) {
    injectManualBootstrapLoginEntry();
    if (!skipGlobalLocalization)
        localizeNativeCodexVisibleText(document.documentElement);
    if (!isNativeSettingsSurfaceActive()) {
        leaveSettingsSurface("native-settings-not-active");
        return;
    }
    if (!state.settingsSurfaceVisible && !hasPotentialSettingsSurface()) {
        removeMisplacedSettingsGroups();
        scheduleSettingsSurfaceHidden();
        return;
    }
    removeMisplacedSettingsGroups();
    const itemsGroup = findSidebarItemsGroup();
    if (!itemsGroup) {
        scheduleSettingsSurfaceHidden();
        maybeLogSettingsSidebarMiss();
        return;
    }
    if (state.settingsSurfaceHideTimer) {
        clearTimeout(state.settingsSurfaceHideTimer);
        state.settingsSurfaceHideTimer = null;
    }
    localizeNativeSettingsSurface(itemsGroup);
    setSettingsSurfaceVisible(true, "sidebar-found");
    // Codex's items group lives inside an outer wrapper that's already styled
    // to hold multiple groups (`flex flex-col gap-1 gap-0`). We inject our
    // group as a sibling so the natural gap-1 acts as our visual separator.
    const currentMount = enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId);
    const outer = currentMount?.container ?? itemsGroup.parentElement ?? itemsGroup;
    localizeNativeSettingsSurface(outer);
    const nativeContent = findContentArea();
    if (nativeContent)
        localizeNativeSettingsSurface(nativeContent);
    if (!currentMount?.binding.legacyLayout && (!isSettingsSidebarCandidate(itemsGroup) || !isSettingsSidebarCandidate(outer))) {
        scheduleSettingsSurfaceHidden();
        plog("rejected non-settings sidebar candidate", {
            itemsGroup: describe(itemsGroup),
            outer: describe(outer),
        });
        return;
    }
    state.sidebarRoot = outer;
    if (!currentMount)
        syncNativeSettingsHeader(itemsGroup, outer);
    if (state.navGroup && outer.contains(state.navGroup)) {
        syncPagesGroup();
        ensureSettingsNavigationReady(outer, itemsGroup);
        // Codex re-renders its native sidebar buttons on its own state changes.
        // If one of our pages is active, re-strip Codex's active styling so
        // General doesn't reappear as selected.
        if (state.activePage !== null)
            syncCodexNativeNavActive(true);
        return;
    }
    // Sidebar was either freshly mounted (Settings just opened) or re-mounted
    // (closed and re-opened, or navigated away and back). In all of those
    // cases Codex resets to its default page (General), but our in-memory
    // `activePage` may still reference the last tweak/page the user had open
    // — which would cause that nav button to render with the active styling
    // even though Codex is showing General. Clear it so `syncPagesGroup` /
    // `setNavActive` start from a neutral state. The panelHost reference is
    // also stale (its DOM was discarded with the previous content area).
    if (state.activePage !== null || state.panelHost !== null) {
        plog("sidebar re-mount detected; clearing stale active state", {
            prevActive: state.activePage,
        });
        state.activePage = null;
        state.panelHost = null;
    }
    const existingCodexPpNavGroup = outer.querySelector(':scope > [data-codexpp="nav-group"]') ??
        outer.querySelector('[data-codexpp="nav-group"]');
    if (existingCodexPpNavGroup) {
        state.navGroup = existingCodexPpNavGroup;
        state.codexPlusPlusUpdateButton = existingCodexPpNavGroup.querySelector("[data-codexpp-sidebar-update]");
        state.sidebarRoot = outer;
        syncPagesGroup();
        ensureSettingsNavigationReady(outer, itemsGroup);
        refreshSidebarCodexPlusPlusUpdateButton();
        if (state.activePage !== null)
            syncCodexNativeNavActive(true);
        return;
    }
    // ── Group container ───────────────────────────────────────────────────
    const group = document.createElement("div");
    group.dataset.codexpp = "nav-group";
    group.className = "flex flex-col gap-px";
    const updateButton = sidebarUpdatePillButton();
    state.codexPlusPlusUpdateButton = updateButton;
    group.appendChild(sidebarGroupHeader("codex汉化增强版", "pt-3", updateButton));
    refreshSidebarCodexPlusPlusUpdateButton();
    // ── Sidebar items ────────────────────────────────────────────────────
    const configBtn = makeSidebarItem("配置", configIconSvg());
    const agentProvidersBtn = makeSidebarItem("模型接入", agentProviderIconSvg());
    const usageBtn = makeSidebarItem("\u7528\u91cf", usageIconSvg());
    const tweaksBtn = makeSidebarItem("插件", tweaksIconSvg());
    const storeBtn = makeSidebarItem("插件商店", storeIconSvg());
    appendSidebarStoreUpdateBadge(storeBtn);
    configBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "config" });
    });
    agentProvidersBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "agent-providers" });
    });
    usageBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "usage" });
    });
    tweaksBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "tweaks" });
    });
    storeBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "store" });
    });
    group.appendChild(configBtn);
    group.appendChild(agentProvidersBtn);
    group.appendChild(usageBtn);
    group.appendChild(tweaksBtn);
    group.appendChild(storeBtn);
    // Keep enhanced settings below every native settings group. Official
    // renderers may append or replace native groups after our first injection,
    // so ensureSettingsNavigationReady() continuously restores this tail order.
    outer.appendChild(group);
    state.navGroup = group;
    state.navButtons = { config: configBtn, "agent-providers": agentProvidersBtn, usage: usageBtn, tweaks: tweaksBtn, store: storeBtn };
    plog("nav group injected", { outerTag: outer.tagName });
    syncPagesGroup();
    ensureSettingsNavigationReady(outer, itemsGroup, true);
}
function syncNativeSettingsHeader(itemsGroup, outer) {
    if (state.nativeNavHeader && outer.contains(state.nativeNavHeader))
        return;
    if (outer === itemsGroup)
        return;
    const header = sidebarGroupHeader("常规");
    header.dataset.codexpp = "native-nav-header";
    outer.insertBefore(header, itemsGroup);
    state.nativeNavHeader = header;
}
function settingsNavigationNativeAnchor(outer, itemsGroup) {
    if (state.nativeNavHeader?.parentElement === outer)
        return state.nativeNavHeader;
    let anchor = itemsGroup;
    while (anchor.parentElement && anchor.parentElement !== outer)
        anchor = anchor.parentElement;
    return anchor.parentElement === outer ? anchor : null;
}
function ensureSettingsNavigationReady(outer, itemsGroup, reveal = false) {
    const group = state.navGroup;
    if (!group || !outer.contains(group))
        return;
    const currentMount = enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId);
    if (currentMount?.container === outer) {
        const pages = state.pagesGroup;
        if (pages && outer.contains(pages)) {
            if (pages.nextElementSibling !== currentMount.section)
                outer.insertBefore(pages, currentMount.section);
            if (group.nextElementSibling !== pages)
                outer.insertBefore(group, pages);
        } else if (group.nextElementSibling !== currentMount.section) {
            outer.insertBefore(group, currentMount.section);
        }
        if (reveal) outer.scrollTop = 0;
        const ready = `${currentMount.binding.bindingId}|${group.isConnected}|${group.childElementCount}`;
        if (state.settingsNavReadyFingerprint !== ready) {
            state.settingsNavReadyFingerprint = ready;
            plog("nav group ready", { bindingId: currentMount.binding.bindingId, position: "before-personal", itemCount: group.querySelectorAll("button").length });
        }
        return;
    }
    let moved = false;
    const pagesGroup = state.pagesGroup;
    if (pagesGroup && outer.contains(pagesGroup)) {
        if (group.parentElement !== outer ||
            group.nextElementSibling !== pagesGroup ||
            pagesGroup.nextElementSibling !== null) {
            // Stable tail order: native groups -> enhanced settings -> plugin pages.
            outer.appendChild(group);
            outer.appendChild(pagesGroup);
            moved = true;
        }
    }
    else if (group.parentElement !== outer || group.nextElementSibling !== null) {
        outer.appendChild(group);
        moved = true;
    }
    if (moved || reveal) {
        try {
            group.scrollIntoView({ block: "nearest", inline: "nearest" });
        }
        catch { }
    }
    const rect = codexPpVisibleBox(group);
    const inViewport = !!rect &&
        rect.bottom > 0 &&
        rect.top < window.innerHeight &&
        rect.right > 0 &&
        rect.left < window.innerWidth;
    const itemCount = group.querySelectorAll("button[data-codexpp^='nav-']").length;
    const nativeAnchor = settingsNavigationNativeAnchor(outer, itemsGroup);
    const nativeBefore = nativeAnchor
        ? !!(nativeAnchor.compareDocumentPosition(group) & Node.DOCUMENT_POSITION_FOLLOWING)
        : itemsGroup === outer && group.previousElementSibling !== null;
    const tail = pagesGroup && outer.contains(pagesGroup) ? pagesGroup : group;
    const atBottom = tail.parentElement === outer && tail.nextElementSibling === null;
    const fingerprint = `${group.isConnected}|${inViewport}|${itemCount}|${nativeBefore}|${atBottom}|${Math.round(rect?.top ?? -1)}|${Math.round(rect?.bottom ?? -1)}`;
    if (state.settingsNavReadyFingerprint !== fingerprint) {
        state.settingsNavReadyFingerprint = fingerprint;
        plog("nav group ready", {
            visible: !!rect,
            inViewport,
            itemCount,
            moved,
            position: "after-native",
            nativeBefore,
            atBottom,
            top: Math.round(rect?.top ?? -1),
            bottom: Math.round(rect?.bottom ?? -1),
        });
    }
}
function sidebarGroupHeader(text, topPadding = "pt-2", trailing) {
    const header = document.createElement("div");
    header.className =
        `px-row-x ${topPadding} pb-1 flex items-center justify-between gap-2 text-[11px] font-medium uppercase tracking-wider text-token-description-foreground select-none`;
    const label = document.createElement("span");
    label.className = "truncate";
    label.textContent = text;
    header.appendChild(label);
    if (trailing)
        header.appendChild(trailing);
    return header;
}
function scheduleSettingsSurfaceHidden() {
    if (!state.settingsSurfaceVisible || state.settingsSurfaceHideTimer)
        return;
    state.settingsSurfaceHideTimer = setTimeout(() => {
        state.settingsSurfaceHideTimer = null;
        const sidebar = findSidebarItemsGroup();
        if (sidebar && isSettingsSidebarCandidate(sidebar))
            return;
        if (isSettingsTextVisible())
            return;
        setSettingsSurfaceVisible(false, "sidebar-not-found");
    }, 1500);
}
function isSettingsTextVisible() {
    return isCodexPpSettingsLabelSet(codexPpSettingsLabelsFrom(document));
}
function compactSettingsText(value) {
    return String(value || "").replace(/\s+/g, " ").trim();
}
const NATIVE_SETTINGS_TRANSLATIONS = new Map(Object.entries({
    "Back to app": "返回应用",
    "Personal": "个人",
    "Profile": "个人资料",
    "General": "常规",
    "Appearance": "外观",
    "Configuration": "配置",
    "Personalization": "个性化",
    "Pets": "宠物",
    "Keyboard shortcuts": "键盘快捷键",
    "Usage and billing": "使用情况和计费",
    "Integrations": "集成",
    "MCP servers": "MCP 服务器",
    "Browser": "浏览器",
    "Computer use": "电脑操控",
    "Coding": "编码",
    "Hooks": "钩子",
    "Connections": "连接",
    "Environments": "环境",
    "Worktrees": "工作树",
    "Archived": "已归档",
    "Archived chats": "已归档对话",
    "Integrated terminal shell": "集成终端 Shell",
    "Choose which shell opens in the integrated terminal.": "选择在集成终端中打开的 Shell。",
    "Language": "语言",
    "Language for the app UI": "应用界面语言",
    "Bottom panel": "底部面板",
    "Show the bottom panel control in the app header": "在应用标题栏中显示底部面板控件",
    "Code review": "代码审查",
    "Start /review in the current chat when possible or launch a separate review chat": "尽可能在当前对话中启动 /review，否则打开单独的审查对话",
    "Open source licenses": "开源许可证",
    "Third-party notices for bundled dependencies": "内置依赖的第三方声明",
    "Composer": "输入框",
    "Show context window usage": "显示上下文窗口用量",
    "Follow-up behavior": "后续消息行为",
    "Queue follow-ups while Codex runs or steer the current run.": "Codex 运行时将后续消息排队，或用于调整当前任务。",
}));
const NATIVE_CODEX_VISIBLE_TRANSLATIONS = new Map([
    ...NATIVE_SETTINGS_TRANSLATIONS,
    ...Object.entries({
        "File": "文件",
        "Edit": "编辑",
        "View": "查看",
        "Window": "窗口",
        "Help": "帮助",
        "New chat": "新对话",
        "Quick chat": "快速对话",
        "Search": "搜索",
        "Plugins": "插件",
        "Automations": "自动化",
        "Automation": "自动化",
        "Project": "项目",
        "Projects": "项目",
        "Chats": "对话",
        "Chat": "对话",
        "No chats": "暂无聊天",
        "Settings": "设置",
        "What should we work on?": "我们该做什么？",
        "Ask anything": "随心输入",
        "Custom": "自定义",
        "Medium": "中",
        "Low": "低",
        "High": "高",
        "Work in a project": "进入项目工作",
        "Review a PRD": "审查 PRD",
        "Prep a launch": "发布前准备",
        "Summarize stakeholder asks": "总结利益相关者诉求",
        "Connect your favorite apps to Codex": "将你常用的应用连接到 Codex",
        "Request approval": "请求批准",
        "Review PR": "审查 PR",
        "Plan implementation": "规划实现",
        "Code review": "代码审查",
        "Search chats": "搜索聊天",
        "Search settings": "搜索设置",
        "Back to app": "返回应用",
        "Account": "账户",
        "Privacy": "隐私",
        "Data controls": "数据控制",
        "Data Controls": "数据控制",
        "Advanced": "高级",
        "About": "关于",
        "Update": "更新",
        "Updates": "更新",
        "Model": "模型",
        "Models": "模型",
        "Default model": "默认模型",
        "Reasoning": "推理",
        "Voice": "语音",
        "Dictation": "听写",
        "Memory": "记忆",
        "Connectors": "连接器",
        "External agents": "外部智能体",
        "Tools": "工具",
        "Keyboard Shortcuts": "键盘快捷键",
        "Open source licenses": "开源许可证",
        "Third-party notices": "第三方声明",
        "Retry setup": "重试设置",
        "Retry setup to continue": "请重试设置以继续",
        "Couldn't set up non-admin sandbox": "无法设置非管理员沙盒",
        "Signed in with API key": "通过 API 密钥登录",
        "Signed in with API Key": "通过 API 密钥登录",
        "Logged in with API key": "通过 API 密钥登录",
        "Logged in with API Key": "通过 API 密钥登录",
        "API key login": "通过 API 密钥登录",
        "API Key login": "通过 API 密钥登录",
        "已通过 API 密钥登录": "通过 API 密钥登录",
        "已通过 API 秘钥登录": "通过 API 密钥登录",
        "通过 API 秘钥登录": "通过 API 密钥登录",
    }),
]);
function localizeNativeSettingsSurface(root) {
    if (!(root instanceof Element))
        return;
    let translated = 0;
    const candidates = [root, ...Array.from(root.querySelectorAll("button,a,[role='button'],[role='link'],span,label,h1,h2,h3,p,div"))];
    for (const element of candidates) {
        if (!(element instanceof HTMLElement) || element.dataset.codexpp)
            continue;
        if (element.children.length === 0) {
            const original = compactSettingsText(element.textContent || "");
            const next = NATIVE_SETTINGS_TRANSLATIONS.get(original);
            if (next && next !== original && replaceLeafTextPreservingNodeIdentity(element, next)) {
                translated += 1;
            }
        }
        for (const attr of ["aria-label", "title"]) {
            const original = compactSettingsText(element.getAttribute(attr) || "");
            const next = NATIVE_SETTINGS_TRANSLATIONS.get(original);
            if (next && next !== original) {
                element.setAttribute(attr, next);
                translated += 1;
            }
        }
    }
    const remaining = [];
    for (const element of candidates) {
        if (!(element instanceof HTMLElement) || element.children.length !== 0)
            continue;
        const text = compactSettingsText(element.textContent || "");
        if (NATIVE_SETTINGS_TRANSLATIONS.has(text))
            remaining.push(text);
    }
    reportLocalizationAudit("settings", translated, [...new Set(remaining)].slice(0, 40));
}
function replaceLeafTextPreservingNodeIdentity(element, next) {
    if (!(element instanceof HTMLElement) || element.children.length !== 0)
        return false;
    const textNodes = Array.from(element.childNodes)
        .filter((node) => node.nodeType === Node.TEXT_NODE);
    if (textNodes.length !== 1)
        return false;
    const textNode = textNodes[0];
    if (textNode.nodeValue === next)
        return false;
    // React retains the Text node identity in its Fiber tree. Assigning
    // element.textContent replaces that node, so a later React commit can
    // throw NotFoundError while removing its now-detached child.
    textNode.nodeValue = next;
    return true;
}
function localizeManagedSidebarEditionBrand(root) {
    const surfaces = [];
    const addSurface = (element) => {
        if (!(element instanceof HTMLElement) || !element.classList.contains("bottom-0") || surfaces.includes(element))
            return;
        // bottom-0 is also used by the composer. Branding that surface changes
        // its pending model label from OpenAI to the product name.
        if (element.querySelector('textarea,[contenteditable="true"],[contenteditable="plaintext-only"]'))
            return;
        surfaces.push(element);
    };
    if (root instanceof HTMLElement) {
        for (let element = root; element instanceof HTMLElement; element = element.parentElement)
            addSurface(element);
    }
    // A coalesced React mutation can point at an ancestor of a newly mounted
    // sidebar. Include footers inside that changed subtree as well as the
    // ancestors above; otherwise its untouched OpenAI label never gets a turn.
    if (root instanceof Element || root === document)
        root.querySelectorAll(".bottom-0").forEach(addSurface);
    let changed = 0;
    for (const surface of surfaces) {
        const candidates = [surface, ...Array.from(surface.querySelectorAll("span,div,p,button,a"))];
        for (const element of candidates) {
            if (!(element instanceof HTMLElement) || element.children.length !== 0 || element.closest("[data-codexpp]"))
                continue;
            if (element.closest('[data-codex-intelligence-trigger], [class*="WorkTriggerModelText"], [class*="WorkTriggerModelLabel"]'))
                continue;
            if (compactSettingsText(element.textContent || "") !== "OpenAI")
                continue;
            if (replaceLeafTextPreservingNodeIdentity(element, "Codex汉化增强版"))
                changed += 1;
        }
    }
    return changed;
}
function localizeManagedEditionLabel(value) {
    const text = compactSettingsText(value);
    return /^(?:codex|Codex)汉化增强plus版(?:\s|$)/.test(text)
        ? text.replace(/^(?:codex|Codex)汉化增强plus版/, "汉化增强版")
        : null;
}
function localizeNativeCodexVisibleText(root) {
    if (!(root instanceof Element))
        return;
    let translated = localizeManagedSidebarEditionBrand(root);
    const candidates = [root, ...Array.from(root.querySelectorAll("button,a,[role='button'],[role='link'],span,label,h1,h2,h3,p,div,input,textarea"))];
    for (const element of candidates) {
        if (!(element instanceof HTMLElement) || element.dataset.codexpp || element.closest("[data-codexpp]"))
            continue;
        if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
            const placeholder = compactSettingsText(element.getAttribute("placeholder") || "");
            const nextPlaceholder = NATIVE_CODEX_VISIBLE_TRANSLATIONS.get(placeholder);
            if (nextPlaceholder && nextPlaceholder !== placeholder) {
                element.setAttribute("placeholder", nextPlaceholder);
                translated += 1;
            }
            continue;
        }
        if (element.isContentEditable)
            continue;
        if (element.children.length === 0) {
            const original = compactSettingsText(element.textContent || "");
            const next = NATIVE_CODEX_VISIBLE_TRANSLATIONS.get(original) ?? localizeManagedEditionLabel(original);
            if (next && next !== original && replaceLeafTextPreservingNodeIdentity(element, next)) {
                translated += 1;
            }
        }
        for (const attr of ["aria-label", "title", "placeholder"]) {
            const original = compactSettingsText(element.getAttribute(attr) || "");
            const next = NATIVE_CODEX_VISIBLE_TRANSLATIONS.get(original);
            if (next && next !== original) {
                element.setAttribute(attr, next);
                translated += 1;
            }
        }
    }
    if (translated > 0) {
        reportLocalizationAudit("visible", translated, []);
    }
}
const API_KEY_AUTH_STATUS_TEXTS = new Set([
    "Signed in with API key",
    "Signed in with API Key",
    "Logged in with API key",
    "Logged in with API Key",
    "API key login",
    "API Key login",
    "已通过 API 密钥登录",
    "已通过 API 秘钥登录",
    "通过 API 密钥登录",
    "通过 API 秘钥登录",
    "通过 AiOpenTool 登录",
]);
async function maybeRelabelApiKeyAuthStatus(force = false) {
    const now = Date.now();
    if (state.apiAuthStatusLabelInFlight)
        return;
    if (!force && now - (state.apiAuthStatusLabelLastAt || 0) < 1200)
        return;
    if (!document.body)
        return;
    if (!documentBodyContainsApiKeyAuthStatus())
        return;
    state.apiAuthStatusLabelInFlight = true;
    state.apiAuthStatusLabelLastAt = now;
    try {
        const status = await electron_1.ipcRenderer.invoke("codexpp:get-bootstrap-api-login-status");
        const managedByAiOpenTool = status?.hasOfficialAuth !== true &&
            (status?.aiOpenToolManaged === true ||
                status?.pending === true ||
                status?.authManaged === true ||
                status?.configManaged === true ||
                status?.installerManaged === true);
        relabelApiKeyAuthStatusTexts(document.documentElement, managedByAiOpenTool ? "通过 AiOpenTool 登录" : "通过 API 密钥登录");
    }
    catch (e) {
        relabelApiKeyAuthStatusTexts(document.documentElement, "通过 API 密钥登录");
        plog("api key auth status relabel failed", String(e));
    }
    finally {
        state.apiAuthStatusLabelInFlight = false;
    }
}
function documentBodyContainsApiKeyAuthStatus() {
    const text = compactSettingsText(document.body?.innerText || document.body?.textContent || "");
    return /API\s*(?:Key|key|密钥|秘钥).*登录|Signed in with API key|Logged in with API key|AiOpenTool 登录/i.test(text);
}
function relabelApiKeyAuthStatusTexts(root, label) {
    if (!(root instanceof Element))
        return 0;
    let changed = 0;
    const candidates = [root, ...Array.from(root.querySelectorAll("span,div,button,p"))];
    for (const element of candidates) {
        if (!(element instanceof HTMLElement) || element.dataset.codexpp || element.closest("[data-codexpp]") || element.isContentEditable)
            continue;
        if (element.children.length === 0) {
            const original = compactSettingsText(element.textContent || "");
            if (API_KEY_AUTH_STATUS_TEXTS.has(original) && original !== label) {
                if (replaceLeafTextPreservingNodeIdentity(element, label))
                    changed += 1;
            }
            continue;
        }
        for (const node of Array.from(element.childNodes)) {
            if (node.nodeType !== Node.TEXT_NODE)
                continue;
            const original = compactSettingsText(node.textContent || "");
            if (API_KEY_AUTH_STATUS_TEXTS.has(original) && original !== label) {
                node.textContent = (node.textContent || "").replace(original, label);
                changed += 1;
            }
        }
    }
    return changed;
}
function reportLocalizationAudit(stage, translated, remaining) {
    const fingerprint = `${stage}|${translated}|${remaining.join("|")}`;
    const now = Date.now();
    if (state.localizationAuditFingerprint === fingerprint && now - state.localizationAuditAt < 10_000)
        return;
    state.localizationAuditFingerprint = fingerprint;
    state.localizationAuditAt = now;
    electron_1.ipcRenderer.send("codexpp:localization-audit", {
        stage,
        translated,
        remaining,
        url: location.href,
        timestamp: new Date().toISOString(),
    });
}
const CODEXPP_CORE_SETTINGS_LABELS = [
    "General",
    "常规",
    "通用",
    "Appearance",
    "外观",
    "Configuration",
    "配置",
    "默认权限",
    "Personalization",
    "个性化",
    "Profile",
    "个人资料",
].map(normalizeCodexPpSettingsLabel);
const CODEXPP_EXTENDED_SETTINGS_LABELS = [
    "Account",
    "账户",
    "账号",
    "Personal",
    "个人",
    "Profile",
    "个人资料",
    "General",
    "常规",
    "通用",
    "Appearance",
    "外观",
    "Configuration",
    "配置",
    "默认权限",
    "Personalization",
    "个性化",
    "Keyboard shortcuts",
    "键盘快捷键",
    "Archived chats",
    "已归档对话",
    "Usage",
    "Usage and billing",
    "使用情况和计费",
    "Computer use",
    "电脑操控",
    "Browser use",
    "Browser",
    "浏览器",
    "MCP servers",
    "MCP Servers",
    "MCP 服务器",
    "Hooks",
    "钩子",
    "Git",
    "Environments",
    "环境",
    "Cloud Environments",
    "Worktrees",
    "工作树",
    "Connections",
    "连接",
    "Plugins",
    "Skills",
].map(normalizeCodexPpSettingsLabel);
const CODEXPP_SETTINGS_ONLY_LABELS = [
    "General",
    "常规",
    "通用",
    "Appearance",
    "外观",
    "Configuration",
    "配置",
    "默认权限",
    "Personalization",
    "个性化",
    "Profile",
    "个人资料",
    "Keyboard shortcuts",
    "键盘快捷键",
    "Archived chats",
    "已归档对话",
    "Usage",
    "Usage and billing",
    "使用情况和计费",
    "Computer use",
    "电脑操控",
    "Browser use",
    "Browser",
    "浏览器",
    "MCP servers",
    "MCP Servers",
    "MCP 服务器",
    "Hooks",
    "钩子",
    "Git",
    "Environments",
    "环境",
    "Cloud Environments",
    "Worktrees",
    "工作树",
    "Connections",
    "连接",
].map(normalizeCodexPpSettingsLabel);
const CODEXPP_MAIN_APP_NAV_LABELS = [
    "New chat",
    "Quick chat",
    "快速对话",
    "Search",
    "搜索",
    "Plugins",
    "插件",
    "Automations",
    "Automation",
    "自动化",
    "Chats",
    "Chat",
    "对话",
    "Projects",
    "项目",
    "Pinned",
    "Settings",
    "设置",
    "Work locally",
].map(normalizeCodexPpSettingsLabel);
const CODEXPP_ALL_SETTINGS_DETECTION_LABELS = [
    ...CODEXPP_CORE_SETTINGS_LABELS,
    ...CODEXPP_EXTENDED_SETTINGS_LABELS,
    ...CODEXPP_SETTINGS_ONLY_LABELS,
    ...CODEXPP_MAIN_APP_NAV_LABELS,
];
function normalizeCodexPpSettingsLabel(value) {
    return compactSettingsText(value)
        .toLocaleLowerCase()
        .normalize("NFD")
        .replace(/[\u0300-\u036f]/g, "")
        .replace(/[’‘`´]/g, "'")
        .replace(/\s+/g, " ")
        .trim();
}
function codexPpControlLabel(el) {
    return normalizeCodexPpSettingsLabel(el.getAttribute("aria-label") ||
        el.getAttribute("title") ||
        el.textContent ||
        "");
}
function codexPpSettingsLabelsFrom(root) {
    const controls = Array.from(root.querySelectorAll("button,a,[role='button'],[role='link']"))
        .filter((control) => !control.closest("[data-codexpp]"));
    const labels = controls
        .map(codexPpControlLabel)
        .filter(Boolean);
    // Newer Codex builds may render sidebar text in plain spans while the
    // clickable element has a sparse accessible label. Use visible text as a
    // conservative fallback so our settings group survives those DOM changes.
    const fallbackLimit = root instanceof Document
        ? CODEXPP_DOCUMENT_TEXT_FALLBACK_MAX_CHARS
        : CODEXPP_ELEMENT_TEXT_FALLBACK_MAX_CHARS;
    const nativeVisibleParts = [];
    let nativeVisibleLength = 0;
    for (const leaf of Array.from(root.querySelectorAll("span,label,h1,h2,h3,p"))) {
        if (leaf.closest("[data-codexpp]") || leaf.childElementCount > 0)
            continue;
        const text = compactSettingsText(leaf.textContent || "");
        if (!text)
            continue;
        nativeVisibleLength += text.length + 1;
        if (nativeVisibleLength > fallbackLimit)
            break;
        nativeVisibleParts.push(text);
    }
    const visibleText = nativeVisibleLength <= fallbackLimit
        ? normalizeCodexPpSettingsLabel(nativeVisibleParts.join(" "))
        : "";
    if (visibleText) {
        for (const marker of CODEXPP_ALL_SETTINGS_DETECTION_LABELS) {
            if (codexPpLabelMatchesMarker(visibleText, marker))
                labels.push(marker);
        }
    }
    return [
        ...new Set(labels),
    ];
}
function codexPpSettingsLabelScore(labels) {
    const core = new Set();
    const total = new Set();
    for (const label of labels) {
        for (const marker of CODEXPP_CORE_SETTINGS_LABELS) {
            if (codexPpLabelMatchesMarker(label, marker))
                core.add(marker);
        }
        for (const marker of CODEXPP_EXTENDED_SETTINGS_LABELS) {
            if (codexPpLabelMatchesMarker(label, marker))
                total.add(marker);
        }
    }
    return { core: core.size, total: total.size };
}
function codexPpLabelMatchesMarker(label, marker) {
    return label === marker || label.includes(marker);
}
function codexPpMarkerCount(labels, markers) {
    const matched = new Set();
    for (const label of labels) {
        for (const marker of markers) {
            if (codexPpLabelMatchesMarker(label, marker))
                matched.add(marker);
        }
    }
    return matched.size;
}
function hasCodexPpSettingsOnlySignal(labels) {
    return codexPpMarkerCount(labels, CODEXPP_SETTINGS_ONLY_LABELS) > 0;
}
function hasMainAppSidebarSignals(labels) {
    return codexPpMarkerCount(labels, CODEXPP_MAIN_APP_NAV_LABELS) >= 2;
}
function isCodexPpSettingsLabelSet(labels) {
    const score = codexPpSettingsLabelScore(labels);
    return score.core >= 2 && score.total >= 3;
}
function hasPotentialSettingsSurface() {
    const labels = codexPpSettingsLabelsFrom(document);
    if (hasCodexPpSettingsOnlySignal(labels) || isCodexPpSettingsLabelSet(labels))
        return true;
    return false;
}
function hasVisibleBackToAppControl() {
    return Array.from(document.querySelectorAll("button,a,[role='button'],[role='link']"))
        .some((control) => !control.closest("[data-codexpp]") &&
        localizeBackToAppLabel(control.textContent || control.getAttribute("aria-label") || "") &&
        codexPpVisibleBox(control) !== null);
}
const CURRENT_SETTINGS_LABEL_PATTERN = /^(?:General|\u5e38\u89c4|\u901a\u7528|Appearance|\u5916\u89c2|Personalization|\u4e2a\u6027\u5316|Mini|\u865a\u62df\u5ba0\u7269|Pets|\u952e\u76d8\u5feb\u6377\u952e|Keyboard shortcuts|Usage|Usage and billing|\u4f7f\u7528\u60c5\u51b5\u548c\u8ba1\u8d39|Data controls|\u6570\u636e\u7ba1\u7406|Integrations|\u96c6\u6210|MCP servers|MCP \u670d\u52a1|Browser|\u6d4f\u89c8\u5668|Computer use|\u7535\u8111\u64cd\u63a7|Connections|\u8fde\u63a5|\u5bc6\u7801|\u5e94\u7528\u5feb\u7167|\u4e91\u7535\u8111)$/i;
function currentSettingsNavigationLabels(root) {
    if (!(root instanceof HTMLElement))
        return [];
    const labels = new Set();
    for (const item of Array.from(root.querySelectorAll("a,button,[role='link'],[role='menuitem'],[data-settings-panel-slug]"))) {
        if (!(item instanceof HTMLElement) || item.closest("[data-codexpp]"))
            continue;
        const text = compactSettingsText(item.textContent || item.getAttribute("aria-label") || "");
        if (CURRENT_SETTINGS_LABEL_PATTERN.test(text) && codexPpVisibleBox(item) !== null)
            labels.add(text.toLowerCase());
    }
    return [...labels];
}
function currentSettingsNavigationRoot() {
    const roots = Array.from(document.querySelectorAll("nav,aside,[role='navigation'],[class*='sidebar-navigation']"))
        .filter((root) => root instanceof HTMLElement && !root.dataset.codexpp && codexPpVisibleBox(root) !== null);
    return roots
        .map((root) => ({ root, labels: currentSettingsNavigationLabels(root) }))
        .filter(({ labels }) => labels.length >= 3 && labels.some((label) => /^(?:general|\u5e38\u89c4|\u901a\u7528)$/.test(label)))
        .sort((a, b) => b.labels.length - a.labels.length)[0]?.root ?? null;
}
function hasVisibleCurrentSettingsNavigation() {
    // 26.1007 removed the old Back to app control from the visible shell. Its
    // settings route exposes a stable, product-owned marker on every native
    // navigation item instead. Requiring several visible items prevents a
    // single hidden/search result from activating the settings injector.
    const items = Array.from(document.querySelectorAll("[data-settings-panel-slug]"))
        .filter((item) => !item.closest("[data-codexpp]"))
        .filter((item) => codexPpVisibleBox(item) !== null);
    if (items.length < 2)
        return currentSettingsNavigationRoot() !== null;
    const root = items[0].closest("nav, aside, [role='navigation'], [class*='sidebar-navigation']");
    if (!(root instanceof HTMLElement) || codexPpVisibleBox(root) === null)
        return false;
    return items.some((item) => item.getAttribute("data-settings-panel-slug") === "general-settings") ||
        items.some((item) => /^(?:General|\u5e38\u89c4|\u901a\u7528)$/i.test(compactSettingsText(item.textContent || "")));
}
function isCurrentSettingsSidebarRoot(el) {
    if (!(el instanceof HTMLElement) || el.dataset.codexpp)
        return false;
    const markers = Array.from(el.querySelectorAll("[data-settings-panel-slug]"))
        .filter((item) => !item.closest("[data-codexpp]"))
        .filter((item) => codexPpVisibleBox(item) !== null);
    if (markers.length < 2) {
        // Called for each legacy candidate: never rediscover all document
        // navigation roots here (quadratic work on a long conversation).
        if (!el.matches("nav,aside,[role='navigation'],[class*='sidebar-navigation']"))
            return false;
        const labels = currentSettingsNavigationLabels(el);
        return labels.length >= 3 && labels.some((label) => /^(?:general|\u5e38\u89c4|\u901a\u7528)$/.test(label));
    }
    const hasGeneral = markers.some((item) => item.getAttribute("data-settings-panel-slug") === "general-settings"
        || /^(?:General|\u5e38\u89c4|\u901a\u7528)$/i.test(compactSettingsText(item.textContent || "")));
    return hasGeneral;
}
function isNativeSettingsSurfaceActive() {
    // Official 26.721 may expose settings-like labels in the home sidebar.
    // The lower enhanced settings group belongs only to the native Settings
    // route, which is identified by its visible "Back to app" control.
    return hasVisibleBackToAppControl() || hasVisibleCurrentSettingsNavigation();
}
function leaveSettingsSurface(reason) {
    if (state.settingsSurfaceHideTimer) {
        clearTimeout(state.settingsSurfaceHideTimer);
        state.settingsSurfaceHideTimer = null;
    }
    if (state.activePage !== null)
        restoreCodexView();
    for (const group of Array.from(document.querySelectorAll("[data-codexpp='nav-group'], [data-codexpp='pages-group'], [data-codexpp='native-nav-header']"))) {
        resetCodexPpInjectedSettingsGroupState(group);
        group.remove();
    }
    if (state.panelHost) {
        state.panelHost.remove();
        state.panelHost = null;
    }
    state.sidebarRoot = null;
    state.activePage = null;
    state.settingsNavReadyFingerprint = null;
    setSettingsSurfaceVisible(false, reason);
}
function summarizeSettingsLabels(labels, limit = 16) {
    return labels
        .slice(0, limit)
        .map((label) => label.length > 80 ? `${label.slice(0, 80)}...` : label);
}
function codexPpVisibleBox(el) {
    if (!el.isConnected)
        return null;
    const style = getComputedStyle(el);
    if (style.display === "none" || style.visibility === "hidden")
        return null;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0)
        return null;
    return rect;
}
function setSettingsSurfaceVisible(visible, reason) {
    if (state.settingsSurfaceVisible === visible)
        return;
    state.settingsSurfaceVisible = visible;
    try {
        window.__codexppSettingsSurfaceVisible = visible;
        document.documentElement.dataset.codexppSettingsSurface = visible ? "true" : "false";
        window.dispatchEvent(new CustomEvent("codexpp:settings-surface", {
            detail: { visible, reason },
        }));
    }
    catch { }
    plog("settings surface", { visible, reason, url: location.href });
}
/**
 * Render (or re-render) the second sidebar group of per-tweak pages. The
 * group is created lazily and removed when the last page unregisters, so
 * users with no page-registering tweaks never see an empty "Tweaks" header.
 */
function syncPagesGroup() {
    const outer = state.sidebarRoot;
    if (!outer)
        return;
    const boundMount = enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId);
    if (boundMount?.container !== outer && !isSettingsSidebarCandidate(outer)) {
        state.sidebarRoot = null;
        state.pagesGroup = null;
        state.pagesGroupKey = null;
        for (const p of state.pages.values())
            p.navButton = null;
        return;
    }
    const pages = [...state.pages.values()];
    // Build a deterministic fingerprint of the desired group state. If the
    // current DOM group already matches, this is a no-op — critical, because
    // syncPagesGroup is called on every MutationObserver tick and any DOM
    // write would re-trigger that observer (infinite loop, app freeze).
    const desiredKey = pages.length === 0
        ? "EMPTY"
        : pages.map((p) => `${p.id}|${p.page.title}|${p.page.iconSvg ?? ""}`).join("\n");
    const groupAttached = !!state.pagesGroup && outer.contains(state.pagesGroup);
    if (state.pagesGroupKey === desiredKey && (pages.length === 0 ? !groupAttached : groupAttached)) {
        return;
    }
    if (pages.length === 0) {
        if (state.pagesGroup) {
            state.pagesGroup.remove();
            state.pagesGroup = null;
        }
        for (const p of state.pages.values())
            p.navButton = null;
        state.pagesGroupKey = desiredKey;
        return;
    }
    let group = state.pagesGroup;
    if (!group || !outer.contains(group)) {
        group = document.createElement("div");
        group.dataset.codexpp = "pages-group";
        group.className = "flex flex-col gap-px";
        group.appendChild(sidebarGroupHeader("插件", "pt-3"));
        const itemsGroup = findSidebarItemsGroup();
        outer.appendChild(group);
        state.pagesGroup = group;
    }
    else {
        // Strip prior buttons (keep the header at index 0).
        while (group.children.length > 1)
            group.removeChild(group.lastChild);
    }
    for (const p of pages) {
        const icon = p.page.iconSvg ?? defaultPageIconSvg();
        const btn = makeSidebarItem(p.page.title, icon);
        btn.dataset.codexpp = `nav-page-${p.id}`;
        btn.addEventListener("click", (e) => {
            e.preventDefault();
            e.stopPropagation();
            activatePage({ kind: "registered", id: p.id });
        });
        p.navButton = btn;
        group.appendChild(btn);
    }
    state.pagesGroupKey = desiredKey;
    plog("pages group synced", {
        count: pages.length,
        ids: pages.map((p) => p.id),
    });
    // Reflect current active state across the rebuilt buttons.
    setNavActive(state.activePage);
}
function makeSidebarItem(label, iconSvg) {
    // Class string copied verbatim from Codex's sidebar buttons (General etc).
    const btn = document.createElement("button");
    btn.type = "button";
    btn.dataset.codexpp = `nav-${label.toLowerCase()}`;
    btn.setAttribute("aria-label", label);
    btn.className =
        "focus-visible:outline-token-border relative px-row-x py-row-y cursor-interaction shrink-0 items-center overflow-hidden rounded-lg text-left text-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 disabled:cursor-not-allowed disabled:opacity-50 gap-2 flex w-full hover:bg-token-list-hover-background font-normal";
    const inner = document.createElement("div");
    inner.className =
        "flex min-w-0 items-center text-base gap-2 flex-1 text-token-foreground";
    inner.innerHTML = `${iconSvg}<span class="truncate">${label}</span>`;
    btn.appendChild(inner);
    return btn;
}
function appendSidebarStoreUpdateBadge(btn) {
    const inner = btn.firstElementChild;
    if (!inner)
        return;
    const badge = document.createElement("span");
    badge.dataset.codexppStoreUpdateBadge = "true";
    badge.hidden = true;
    badge.title = "已安装插件有审核通过的更新";
    badge.className = "inline-flex shrink-0 items-center justify-center";
    Object.assign(badge.style, {
        position: "absolute",
        right: "12px",
        top: "50%",
        transform: "translateY(-50%)",
        zIndex: "1",
    });
    applyStoreUpdateBadgeStyle(badge, null);
    btn.appendChild(badge);
}
function setNavActive(active) {
    // Built-in (Config/Tweaks) buttons.
    if (state.navButtons) {
        const builtin = active?.kind === "config" ? "config" :
            active?.kind === "tweaks" ? "tweaks" :
                active?.kind === "store" ? "store" :
                    active?.kind === "agent-providers" ? "agent-providers" :
                        active?.kind === "usage" || active?.kind === "usage-details" ? "usage" : null;
        for (const [key, btn] of Object.entries(state.navButtons)) {
            applyNavActive(btn, key === builtin);
        }
    }
    // Per-page registered buttons.
    for (const p of state.pages.values()) {
        if (!p.navButton)
            continue;
        const isActive = active?.kind === "registered" && active.id === p.id;
        applyNavActive(p.navButton, isActive);
    }
    // Codex's own sidebar buttons (General, Appearance, etc). When one of
    // our pages is active, Codex still has aria-current="page" and the
    // active-bg class on whichever item it considered the route — typically
    // General. That makes both buttons look selected. Strip Codex's active
    // styling while one of ours is active; restore it when none is.
    syncCodexNativeNavActive(active !== null);
}
/**
 * Mute Codex's own active-state styling on its sidebar buttons. We don't
 * touch Codex's React state — when the user clicks a native item, Codex
 * re-renders the buttons and re-applies its own correct state, then our
 * sidebar-click listener fires `restoreCodexView` (which calls back into
 * `setNavActive(null)` and lets Codex's styling stand).
 *
 * `mute=true`  → strip aria-current and swap active bg → hover bg
 * `mute=false` → no-op (Codex's own re-render already restored things)
 */
function syncCodexNativeNavActive(mute) {
    if (!mute)
        return;
    const root = state.sidebarRoot;
    if (!root)
        return;
    const buttons = Array.from(root.querySelectorAll("button"));
    for (const btn of buttons) {
        // Skip our own buttons.
        if (btn.dataset.codexpp)
            continue;
        if (btn.getAttribute("aria-current") === "page") {
            btn.removeAttribute("aria-current");
        }
        if (btn.classList.contains("bg-token-list-hover-background")) {
            btn.classList.remove("bg-token-list-hover-background");
            btn.classList.add("hover:bg-token-list-hover-background");
        }
    }
}
function applyNavActive(btn, active) {
    const inner = btn.firstElementChild;
    if (active) {
        btn.classList.remove("hover:bg-token-list-hover-background", "font-normal");
        btn.classList.add("bg-token-list-hover-background");
        btn.setAttribute("aria-current", "page");
        if (inner) {
            inner.classList.remove("text-token-foreground");
            inner.classList.add("text-token-list-active-selection-foreground");
            inner
                .querySelector("svg")
                ?.classList.add("text-token-list-active-selection-icon-foreground");
        }
    }
    else {
        btn.classList.add("hover:bg-token-list-hover-background", "font-normal");
        btn.classList.remove("bg-token-list-hover-background");
        btn.removeAttribute("aria-current");
        if (inner) {
            inner.classList.add("text-token-foreground");
            inner.classList.remove("text-token-list-active-selection-foreground");
            inner
                .querySelector("svg")
                ?.classList.remove("text-token-list-active-selection-icon-foreground");
        }
    }
}
// ─────────────────────────────────────────────────────────── activation ──
function activatePage(page) {
    const content = findContentArea();
    if (!content) {
        plog("activate: content area not found");
        return;
    }
    state.activePage = page;
    plog("activate", { page });
    // Hide Codex's content children, show ours.
    for (const child of Array.from(content.children)) {
        if (child.dataset.codexpp === "tweaks-panel")
            continue;
        if (child.dataset.codexppHidden === undefined) {
            child.dataset.codexppHidden = child.style.display || "";
        }
        child.style.display = "none";
    }
    let panel = content.querySelector('[data-codexpp="tweaks-panel"]');
    if (!panel) {
        panel = document.createElement("div");
        panel.dataset.codexpp = "tweaks-panel";
        panel.style.cssText = "width:100%;height:100%;overflow:auto;";
        content.appendChild(panel);
    }
    panel.style.display = "block";
    state.panelHost = panel;
    rerender();
    setNavActive(page);
    // restore Codex's view. Re-register if needed.
    const sidebar = state.sidebarRoot;
    if (sidebar) {
        if (state.sidebarRestoreHandler) {
            sidebar.removeEventListener("click", state.sidebarRestoreHandler, true);
        }
        const handler = (e) => {
            const target = e.target;
            if (!target)
                return;
            if (state.navGroup?.contains(target))
                return; // our buttons
            if (state.pagesGroup?.contains(target))
                return; // our page buttons
            if (target.closest("[data-codexpp-settings-search]"))
                return;
            restoreCodexView();
        };
        state.sidebarRestoreHandler = handler;
        sidebar.addEventListener("click", handler, true);
    }
}
function restoreCodexView() {
    plog("restore codex view");
    const content = findContentArea();
    if (!content)
        return;
    try {
        state.panelTeardown?.();
    }
    catch { }
    state.panelTeardown = null;
    if (state.panelHost)
        state.panelHost.style.display = "none";
    for (const child of Array.from(content.children)) {
        if (child === state.panelHost)
            continue;
        if (child.dataset.codexppHidden !== undefined) {
            child.style.display = child.dataset.codexppHidden;
            delete child.dataset.codexppHidden;
        }
    }
    state.activePage = null;
    setNavActive(null);
    if (state.sidebarRoot && state.sidebarRestoreHandler) {
        state.sidebarRoot.removeEventListener("click", state.sidebarRestoreHandler, true);
        state.sidebarRestoreHandler = null;
    }
}
function rerender() {
    if (!state.activePage)
        return;
    const host = state.panelHost;
    if (!host)
        return;
    try {
        state.panelTeardown?.();
    }
    catch { }
    state.panelTeardown = null;
    host.innerHTML = "";
    const ap = state.activePage;
    if (ap.kind === "registered") {
        const entry = state.pages.get(ap.id);
        if (!entry) {
            restoreCodexView();
            return;
        }
        const root = panelShell(entry.page.title, entry.page.description);
        host.appendChild(root.outer);
        try {
            // Tear down any prior render before re-rendering (hot reload).
            try {
                entry.teardown?.();
            }
            catch { }
            entry.teardown = null;
            const ret = entry.page.render(root.sectionsWrap);
            if (typeof ret === "function")
                entry.teardown = ret;
        }
        catch (e) {
            const err = document.createElement("div");
            err.className = "text-token-charts-red text-sm";
            err.textContent = `渲染页面出错：${e.message}`;
            root.sectionsWrap.appendChild(err);
        }
        return;
    }
    if (ap.kind === "agent-providers") {
        const root = panelShell("模型接入", "");
        root.outer.dataset.codexppAgentProvidersPage = "true";
        host.appendChild(root.outer);
        renderAgentProvidersPage(root.sectionsWrap);
        return;
    }
    if (ap.kind === "usage") {
        const root = panelShell("\u7528\u91cf", "\u5c55\u793a\u672c\u673a\u5df2\u8bb0\u5f55\u7684\u6a21\u578b\u8bf7\u6c42\u7528\u91cf\u3001Token\u3001\u7f13\u5b58\u4e0e\u8d39\u7528\u4f30\u7b97\u3002");
        host.appendChild(root.outer);
        renderClientUsagePage(root.sectionsWrap, root.headerActions);
        return;
    }
    if (ap.kind === "usage-details") {
        const root = panelShell("\u8bf7\u6c42\u660e\u7ec6", "\u9ed8\u8ba4\u8bfb\u53d6\u6700\u65b0 200 \u6761\u672c\u5730\u8bf7\u6c42\u8bb0\u5f55\uff0c\u9000\u51fa\u9875\u9762\u540e\u7acb\u5373\u91ca\u653e\u3002");
        host.appendChild(root.outer);
        state.panelTeardown = renderClientUsageDetailsPage(root.sectionsWrap, root.headerActions, ap.from, ap.to);
        return;
    }
    const title = ap.kind === "tweaks" ? "插件" :
        ap.kind === "store" ? "插件商店" : "codex汉化增强版";
    const subtitle = ap.kind === "tweaks"
        ? "管理已安装的 codex汉化增强版 插件。"
        : ap.kind === "store"
            ? "安装已审核、并固定到指定 GitHub commit 的插件。"
            : "";
    const root = panelShell(title, subtitle);
    host.appendChild(root.outer);
    if (ap.kind === "tweaks")
        renderTweaksPage(root.sectionsWrap);
    else if (ap.kind === "store")
        renderTweakStorePage(root.sectionsWrap, root.headerActions);
    else
        renderConfigPage(root.sectionsWrap, root.subtitle);
}
// ───────────────────────────────────────────────────────────── pages ──
function renderClientUsagePage(sectionsWrap, headerActions) {
    const refreshButton = compactButton("\u5237\u65b0", () => void loadUsage());
    headerActions.appendChild(refreshButton);

    const status = document.createElement("div");
    status.className = "min-h-5 text-sm text-token-text-secondary";
    status.textContent = "\u6b63\u5728\u8bfb\u53d6\u672c\u5730\u7528\u91cf\u6570\u636e\u2026";

    const summarySection = document.createElement("section");
    summarySection.className = "flex flex-col gap-2";
    summarySection.appendChild(sectionTitle("\u7528\u91cf\u603b\u89c8"));
    const summaryGrid = document.createElement("div");
    summaryGrid.style.cssText = "display:grid;grid-template-columns:repeat(auto-fit,minmax(145px,1fr));gap:10px";
    summarySection.appendChild(summaryGrid);
    sectionsWrap.appendChild(summarySection);

    const rangeSection = document.createElement("section");
    rangeSection.className = "flex flex-col gap-2";
    rangeSection.appendChild(sectionTitle("\u7edf\u8ba1\u65f6\u95f4"));
    const rangeCard = roundedCard();
    const rangeBody = document.createElement("div");
    rangeBody.className = "flex flex-wrap items-end gap-2 p-3";
    const rangePreset = document.createElement("select");
    rangePreset.className = "border-token-border bg-transparent h-9 rounded-lg border px-2 text-sm text-token-text-primary";
    for (const [value, label] of [
        ["", "\u4e0d\u9650\u65f6\u95f4"],
        ["2h", "\u6700\u8fd1 2 \u5c0f\u65f6"],
        ["24h", "\u6700\u8fd1 24 \u5c0f\u65f6"],
        ["7d", "\u6700\u8fd1 7 \u5929"],
        ["30d", "\u6700\u8fd1 30 \u5929"],
        ["custom", "\u81ea\u5b9a\u4e49"],
    ]) {
        const option = document.createElement("option");
        option.value = value;
        option.textContent = label;
        rangePreset.appendChild(option);
    }
    const rangeFrom = document.createElement("input");
    rangeFrom.type = "datetime-local";
    rangeFrom.className = "border-token-border bg-transparent h-9 rounded-lg border px-2 text-sm text-token-text-primary";
    const rangeTo = rangeFrom.cloneNode();
    rangeTo.type = "datetime-local";
    const applyRangeButton = compactButton("\u5e94\u7528", () => {
        void loadUsage();
    });
    const setPresetRange = () => {
        if (rangePreset.value === "") {
            rangeFrom.value = "";
            rangeTo.value = "";
            return;
        }
        if (rangePreset.value === "custom")
            return;
        const now = Date.now();
        const duration = rangePreset.value === "30d"
            ? 30 * 86400000
            : rangePreset.value === "7d"
                ? 7 * 86400000
                : rangePreset.value === "24h"
                    ? 24 * 3600000
                    : 2 * 3600000;
        rangeFrom.value = usageDateTimeLocal(now - duration);
        rangeTo.value = usageDateTimeLocal(now);
    };
    rangePreset.addEventListener("change", () => {
        setPresetRange();
        if (rangePreset.value !== "custom") {
            void loadUsage();
        }
    });
    rangeFrom.addEventListener("input", () => {
        rangePreset.value = "custom";
    });
    rangeTo.addEventListener("input", () => {
        rangePreset.value = "custom";
    });
    setPresetRange();
    rangeBody.append(
        usageLabeledControl("\u8303\u56f4", rangePreset),
        usageLabeledControl("\u5f00\u59cb\u65f6\u95f4", rangeFrom),
        usageLabeledControl("\u7ed3\u675f\u65f6\u95f4", rangeTo),
        applyRangeButton,
    );
    rangeCard.appendChild(rangeBody);
    rangeSection.appendChild(rangeCard);
    sectionsWrap.appendChild(rangeSection);

    const detailsButton = compactButton("\u6253\u5f00\u8bf7\u6c42\u660e\u7ec6", () => {
        if (rangePreset.value === "") {
            activatePage({ kind: "usage-details" });
            return;
        }
        const from = new Date(rangeFrom.value).getTime();
        const to = new Date(rangeTo.value).getTime();
        if (!Number.isFinite(from) || !Number.isFinite(to) || from > to) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = "\u8bf7\u9009\u62e9\u6709\u6548\u7684\u5f00\u59cb\u548c\u7ed3\u675f\u65f6\u95f4\u3002";
            return;
        }
        activatePage({ kind: "usage-details", from, to });
    });
    headerActions.appendChild(detailsButton);

    const pricingSection = document.createElement("section");
    pricingSection.className = "flex flex-col gap-2";
    pricingSection.appendChild(sectionTitle("\u4ef7\u683c\u4e0e\u5386\u53f2\u6570\u636e"));
    const pricingCard = roundedCard();
    const pricingBody = document.createElement("div");
    pricingBody.className = "flex flex-col gap-3 p-3";
    const pricingHint = document.createElement("div");
    pricingHint.className = "text-sm text-token-text-secondary";
    pricingHint.textContent = "\u4ef7\u683c\u5355\u4f4d\u4e3a USD / \u6bcf\u767e\u4e07 Token\u3002\u4fee\u6539\u540e\u4f1a\u7528\u65b0\u4ef7\u683c\u91cd\u65b0\u4f30\u7b97\u5168\u90e8\u672c\u5730\u5386\u53f2\u6570\u636e\u3002";
    pricingBody.appendChild(pricingHint);
    const pricingGrid = document.createElement("div");
    pricingGrid.style.cssText = "display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:10px";
    const pricingInputs = {
        inputPricePerMillion: usageNumberInput("0", "0.01"),
        outputPricePerMillion: usageNumberInput("0", "0.01"),
        cacheWritePricePerMillion: usageNumberInput("0", "0.01"),
        cacheReadPricePerMillion: usageNumberInput("0", "0.01"),
        detailRetentionDays: usageNumberInput("90", "1"),
    };
    pricingInputs.detailRetentionDays.min = "1";
    let pricingDirty = false;
    for (const input of Object.values(pricingInputs)) {
        input.addEventListener("input", () => {
            pricingDirty = true;
        });
    }
    for (const [label, input] of [
        ["\u5b9e\u9645\u8f93\u5165\u4ef7\u683c", pricingInputs.inputPricePerMillion],
        ["\u8f93\u51fa\u4ef7\u683c", pricingInputs.outputPricePerMillion],
        ["\u7f13\u5b58\u5199\u5165\u4ef7\u683c", pricingInputs.cacheWritePricePerMillion],
        ["\u7f13\u5b58\u8bfb\u53d6\u4ef7\u683c", pricingInputs.cacheReadPricePerMillion],
        ["\u660e\u7ec6\u4fdd\u7559\u5929\u6570", pricingInputs.detailRetentionDays],
    ]) {
        pricingGrid.appendChild(usageLabeledControl(label, input));
    }
    pricingBody.appendChild(pricingGrid);
    const pricingActions = document.createElement("div");
    pricingActions.className = "flex flex-wrap items-center gap-2";
    const savePricingButton = compactButton("\u4fdd\u5b58\u4ef7\u683c", async () => {
        savePricingButton.disabled = true;
        status.textContent = "\u6b63\u5728\u4fdd\u5b58\u4ef7\u683c\u2026";
        try {
            await electron_1.ipcRenderer.invoke("codexpp:set-client-usage-pricing", {
                inputPricePerMillion: Number(pricingInputs.inputPricePerMillion.value),
                outputPricePerMillion: Number(pricingInputs.outputPricePerMillion.value),
                cacheWritePricePerMillion: Number(pricingInputs.cacheWritePricePerMillion.value),
                cacheReadPricePerMillion: Number(pricingInputs.cacheReadPricePerMillion.value),
                detailRetentionDays: Number(pricingInputs.detailRetentionDays.value),
            });
            pricingDirty = false;
            status.className = "min-h-5 text-sm text-token-charts-green";
            status.textContent = "\u4ef7\u683c\u4e0e\u660e\u7ec6\u4fdd\u7559\u5929\u6570\u5df2\u4fdd\u5b58\u3002";
            await loadUsage();
        }
        catch (error) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(String(error));
        }
        finally {
            savePricingButton.disabled = false;
        }
    });
    const archiveButton = compactButton("\u7acb\u5373\u5f52\u6863\u8fc7\u671f\u660e\u7ec6", async () => {
        archiveButton.disabled = true;
        status.textContent = "\u6b63\u5728\u5f52\u6863\u2026";
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:archive-client-usage");
            status.className = "min-h-5 text-sm text-token-charts-green";
            status.textContent = result.archived
                ? "\u8fc7\u671f\u660e\u7ec6\u5df2\u6309\u5929\u5f52\u6863\u3002"
                : "\u6ca1\u6709\u8d85\u8fc7\u4fdd\u7559\u5929\u6570\u7684\u660e\u7ec6\u9700\u8981\u5f52\u6863\u3002";
            await loadUsage();
        }
        catch (error) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(String(error));
        }
        finally {
            archiveButton.disabled = false;
        }
    });
    pricingActions.append(savePricingButton, archiveButton);
    pricingBody.append(pricingActions, status);
    pricingCard.appendChild(pricingBody);
    pricingSection.appendChild(pricingCard);
    sectionsWrap.appendChild(pricingSection);

    let loading = false;
    async function loadUsage() {
        if (loading || !summarySection.isConnected)
            return;
        loading = true;
        refreshButton.disabled = true;
        try {
            if (rangePreset.value !== "custom")
                setPresetRange();
            let query = {};
            if (rangePreset.value !== "") {
                const from = new Date(rangeFrom.value).getTime();
                const to = new Date(rangeTo.value).getTime();
                if (!Number.isFinite(from) || !Number.isFinite(to) || from > to)
                    throw new Error("\u8bf7\u9009\u62e9\u6709\u6548\u7684\u5f00\u59cb\u548c\u7ed3\u675f\u65f6\u95f4\u3002");
                query = { from, to };
            }
            const snapshot = await electron_1.ipcRenderer.invoke("codexpp:get-client-usage-overview", query);
            renderClientUsageSummary(summaryGrid, snapshot.summary);
            const pricing = snapshot.pricing;
            if (!pricingDirty) {
                pricingInputs.inputPricePerMillion.value = String(pricing.inputPricePerMillion ?? 0);
                pricingInputs.outputPricePerMillion.value = String(pricing.outputPricePerMillion ?? 0);
                pricingInputs.cacheWritePricePerMillion.value = String(pricing.cacheWritePricePerMillion ?? 0);
                pricingInputs.cacheReadPricePerMillion.value = String(pricing.cacheReadPricePerMillion ?? 0);
                pricingInputs.detailRetentionDays.value = String(pricing.detailRetentionDays ?? 90);
            }
            status.className = "min-h-5 text-sm text-token-text-secondary";
            status.textContent = `\u5df2\u5b58\u975e\u5b98\u65b9\u660e\u7ec6 ${usageInteger(snapshot.storage.detailCount)} \u6761 \u00b7 \u603b\u91cf\u6309\u5c0f\u65f6\u9636\u6bb5\u5165\u5e93\u3002`;
        }
        catch (error) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(String(error));
        }
        finally {
            loading = false;
            refreshButton.disabled = false;
        }
    }
    void loadUsage();
}

function renderClientUsageDetailsPage(sectionsWrap, headerActions, from, to) {
    const pageSize = 200;
    let loading = false;
    let disposed = false;
    let requestGeneration = 0;
    const backButton = compactButton("\u8fd4\u56de\u7528\u91cf", () => activatePage({ kind: "usage" }));
    const refreshButton = compactButton("\u5237\u65b0", () => void loadDetails());
    headerActions.append(backButton, refreshButton);
    const status = document.createElement("div");
    status.className = "min-h-5 text-sm text-token-text-secondary";
    status.textContent = "\u6b63\u5728\u8bfb\u53d6\u6700\u65b0\u8bf7\u6c42\u660e\u7ec6\u2026";
    sectionsWrap.appendChild(status);
    const detailsCard = roundedCard();
    detailsCard.style.overflow = "hidden";
    const detailsScroll = document.createElement("div");
    detailsScroll.style.cssText = "overflow:auto;max-width:100%";
    const detailsTable = document.createElement("table");
    detailsTable.style.cssText = "width:100%;min-width:980px;border-collapse:collapse;font-size:12px";
    detailsScroll.appendChild(detailsTable);
    detailsCard.append(detailsScroll);
    sectionsWrap.appendChild(detailsCard);
    installUsageHorizontalDrag(detailsScroll, detailsTable);
    async function loadDetails() {
        if (loading || disposed || !detailsCard.isConnected)
            return;
        loading = true;
        refreshButton.disabled = true;
        const generation = ++requestGeneration;
        try {
            const snapshot = await electron_1.ipcRenderer.invoke("codexpp:get-client-usage-details", {
                ...(Number.isFinite(from) && Number.isFinite(to) ? { from, to } : {}),
                pageSize,
            });
            if (disposed || generation !== requestGeneration)
                return;
            renderClientUsageRequests(detailsTable, snapshot.requests);
            status.className = "min-h-5 text-sm text-token-text-secondary";
            status.textContent = snapshot.page.totalItems === 0 && snapshot.storage.detailCount > 0
                ? `\u5f53\u524d\u65f6\u95f4\u8303\u56f4 0 \u6761\uff1b\u672c\u5730\u975e\u5b98\u65b9\u660e\u7ec6 ${usageInteger(snapshot.storage.detailCount)} \u6761\u3002\u53ef\u8fd4\u56de\u7528\u91cf\u9875\u6269\u5927\u65f6\u95f4\u8303\u56f4\u3002`
                : `\u5df2\u52a0\u8f7d\u6700\u65b0 ${snapshot.requests.length} \u6761\uff1b\u5f53\u524d\u65f6\u95f4\u8303\u56f4\u5171 ${usageInteger(snapshot.page.totalItems)} \u6761\u975e\u5b98\u65b9\u660e\u7ec6\u3002`;
        }
        catch (error) {
            if (disposed)
                return;
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(String(error));
        }
        finally {
            loading = false;
            refreshButton.disabled = false;
        }
    }
    void loadDetails();
    return () => {
        disposed = true;
        requestGeneration += 1;
        detailsTable.textContent = "";
        detailsScroll.textContent = "";
        void electron_1.ipcRenderer.invoke("codexpp:release-client-usage-details").catch(() => undefined);
    };
}
function renderClientUsageSummary(host, summary) {
    host.textContent = "";
    const metrics = [
        ["\u603b Token", usageInteger(summary.totalTokens)],
        ["\u8bf7\u6c42\u6b21\u6570", usageInteger(summary.requestCount)],
        ["\u9884\u4f30\u8d39\u7528", usageUsd(summary.estimatedCostUsd, 4)],
        ["\u5b9e\u9645\u8f93\u5165", usageInteger(summary.inputTokens)],
        ["\u8f93\u51fa", usageInteger(summary.outputTokens)],
        ["\u7f13\u5b58\u5199\u5165", usageInteger(summary.cacheWriteTokens)],
        ["\u7f13\u5b58\u8bfb\u53d6", usageInteger(summary.cacheReadTokens)],
        ["\u7f13\u5b58\u547d\u4e2d\u7387", usagePercent(summary.cacheHitRate)],
        ["\u6210\u529f\u7387", usagePercent(summary.successRate)],
        ["\u5e73\u5747\u9996\u5b57\u8282\u8017\u65f6", summary.averageFirstTokenMs == null ? "\u2014" : usageDuration(summary.averageFirstTokenMs)],
    ];
    for (const [label, value] of metrics) {
        const card = document.createElement("div");
        card.className = "border-token-border rounded-lg border p-3";
        card.style.backgroundColor = "var(--color-background-panel, var(--color-token-bg-fog))";
        const name = document.createElement("div");
        name.className = "text-xs text-token-text-secondary";
        name.textContent = label;
        const amount = document.createElement("div");
        amount.className = "mt-1 text-lg font-medium text-token-text-primary";
        amount.textContent = value;
        card.append(name, amount);
        host.appendChild(card);
    }
}
function installUsageHorizontalDrag(scroll, table) {
    let dragging = false;
    let startX = 0;
    let startScrollLeft = 0;
    table.addEventListener("pointerdown", (event) => {
        if (event.button !== 0 || !(event.target instanceof Element) || !event.target.closest("tbody tr"))
            return;
        dragging = true;
        startX = event.clientX;
        startScrollLeft = scroll.scrollLeft;
        table.setPointerCapture?.(event.pointerId);
        table.style.cursor = "grabbing";
    });
    table.addEventListener("pointermove", (event) => {
        if (!dragging)
            return;
        const delta = event.clientX - startX;
        if (Math.abs(delta) > 3)
            event.preventDefault();
        scroll.scrollLeft = startScrollLeft - delta;
    });
    const stop = (event) => {
        if (!dragging)
            return;
        dragging = false;
        table.releasePointerCapture?.(event.pointerId);
        table.style.cursor = "";
    };
    table.addEventListener("pointerup", stop);
    table.addEventListener("pointercancel", stop);
    table.addEventListener("lostpointercapture", () => {
        dragging = false;
        table.style.cursor = "";
    });
}
function renderClientUsageRequests(table, requests) {
    table.textContent = "";
    const head = document.createElement("thead");
    const headRow = document.createElement("tr");
    for (const label of [
        "\u65f6\u95f4",
        "\u8bf7\u6c42\u6a21\u578b / \u5b9e\u9645\u6a21\u578b",
        "\u5b9e\u9645\u8f93\u5165",
        "\u8f93\u51fa",
        "\u7f13\u5b58 W / R",
        "\u9884\u4f30\u8d39\u7528",
        "\u603b\u8017\u65f6 / \u9996\u5b57",
        "\u72b6\u6001",
        "\u534f\u8bae",
    ]) {
        const cell = document.createElement("th");
        cell.textContent = label;
        cell.style.cssText = "padding:10px 8px;text-align:left;font-weight:500;white-space:nowrap;border-bottom:1px solid var(--color-token-border)";
        headRow.appendChild(cell);
    }
    head.appendChild(headRow);
    table.appendChild(head);
    const body = document.createElement("tbody");
    if (!Array.isArray(requests) || requests.length === 0) {
        const row = document.createElement("tr");
        const cell = document.createElement("td");
        cell.colSpan = 9;
        cell.className = "text-token-text-secondary";
        cell.style.cssText = "padding:24px;text-align:center";
        cell.textContent = "\u5f53\u524d\u9009\u62e9\u7684\u65f6\u95f4\u8303\u56f4\u5185\u6ca1\u6709\u8bf7\u6c42\u8bb0\u5f55\u3002";
        row.appendChild(cell);
        body.appendChild(row);
    }
    else {
        for (const request of requests) {
            const row = document.createElement("tr");
            const modelText = request.requestedModel === request.actualModel
                ? request.actualModel
                : `${request.requestedModel} \u2192 ${request.actualModel}`;
            const values = [
                usageTimestamp(request.createdAt),
                modelText,
                usageInteger(request.inputTokens),
                usageInteger(request.outputTokens),
                `${usageInteger(request.cacheWriteTokens)} / ${usageInteger(request.cacheReadTokens)}`,
                usageUsd(request.estimatedCostUsd, 6),
                `${usageDuration(request.durationMs)} / ${request.firstTokenMs == null ? "\u2014" : usageDuration(request.firstTokenMs)}`,
                String(request.statusCode || "\u2014"),
                request.protocol === "chat-completions" ? "Chat Completions" : "Responses",
            ];
            values.forEach((value, index) => {
                const cell = document.createElement("td");
                cell.textContent = value;
                cell.style.cssText = "padding:9px 8px;vertical-align:top;border-bottom:1px solid var(--color-token-border);white-space:nowrap";
                if (index === 1) {
                    cell.style.whiteSpace = "normal";
                    cell.style.minWidth = "220px";
                }
                if (index === 7) {
                    cell.style.color = request.success
                        ? "var(--color-token-charts-green, #16a34a)"
                        : "var(--color-token-charts-red, #dc2626)";
                }
                row.appendChild(cell);
            });
            body.appendChild(row);
        }
    }
    table.appendChild(body);
}
function usageNumberInput(value, step) {
    const input = document.createElement("input");
    input.type = "number";
    input.min = "0";
    input.step = step;
    input.value = value;
    input.className = "border-token-border bg-transparent h-9 w-full rounded-lg border px-2 text-sm text-token-text-primary outline-none focus:border-token-text-secondary";
    return input;
}
function usageLabeledControl(label, input) {
    const wrap = document.createElement("label");
    wrap.className = "flex min-w-0 flex-col gap-1";
    const text = document.createElement("span");
    text.className = "text-xs text-token-text-secondary";
    text.textContent = label;
    wrap.append(text, input);
    return wrap;
}
function usageInteger(value) {
    const number = Number(value);
    return Number.isFinite(number) ? new Intl.NumberFormat("zh-CN").format(Math.max(0, Math.trunc(number))) : "0";
}
function usageUsd(value, digits) {
    const number = Number(value);
    return `$${(Number.isFinite(number) ? Math.max(0, number) : 0).toFixed(digits)}`;
}
function usagePercent(value) {
    const number = Number(value);
    return `${((Number.isFinite(number) ? Math.max(0, Math.min(1, number)) : 0) * 100).toFixed(1)}%`;
}
function usageDuration(value) {
    const milliseconds = Math.max(0, Number(value) || 0);
    return milliseconds < 1000 ? `${Math.round(milliseconds)}ms` : `${(milliseconds / 1000).toFixed(1)}s`;
}
function usageTimestamp(value) {
    const date = new Date(Number(value));
    return Number.isFinite(date.getTime()) ? date.toLocaleString("zh-CN", { hour12: false }) : "\u2014";
}
function usageDateTimeLocal(value) {
    const date = new Date(Number(value));
    const local = new Date(date.getTime() - date.getTimezoneOffset() * 60000);
    return local.toISOString().slice(0, 16);
}
function renderConfigPage(sectionsWrap, subtitle) {
    const section = document.createElement("section");
    section.className = "flex flex-col gap-4";
    const configHost = document.createElement("div");
    configHost.className = "flex flex-col gap-4";
    configHost.dataset.codexppConfigCard = "true";
    const loadingCard = roundedCard();
    loadingCard.appendChild(rowSimple("正在加载更新设置", "正在检查当前 codex汉化增强版 配置。"));
    configHost.appendChild(loadingCard);
    section.appendChild(configHost);
    sectionsWrap.appendChild(section);
    void loadCodexPlusPlusConfig()
        .then((config) => {
        configHost.textContent = "";
        renderCodexPlusPlusConfig(configHost, config);
    })
        .catch((e) => {
        if (subtitle)
            subtitle.textContent = "无法加载已安装的 codex汉化增强版 版本。";
        configHost.textContent = "";
        const errorCard = roundedCard();
        errorCard.appendChild(rowSimple("无法加载更新设置", String(e)));
        configHost.appendChild(errorCard);
    });
    const maintenance = document.createElement("section");
    maintenance.className = "flex flex-col gap-2";
    maintenance.appendChild(sectionTitle("维护"));
    const maintenanceCard = roundedCard();
    maintenanceCard.appendChild(reportBugRow());
    maintenance.appendChild(maintenanceCard);
    sectionsWrap.appendChild(maintenance);
}
async function loadCodexPlusPlusConfig() {
    const config = await electron_1.ipcRenderer.invoke("codexpp:get-config");
    try {
        const remoteControl = await electron_1.ipcRenderer.invoke("codexpp:get-remote-control-policy");
        return { ...config, remoteControl };
    }
    catch {
        return config;
    }
}
const AGENT_PROVIDER_SELECTION_KEY = "codexpp:agent-provider-selection";
const XIAOBAI_ASSIST_STYLE_ID = "codexpp-xiaobai-assist-style";
const BENEFIT_RELAY_SOURCE = "aiopentool-benefit";
const MODEL_SWITCH_BLOCKER_ID = "codexpp-model-switch-blocker";
function showModelSwitchBlocker(label) {
    let overlay = document.getElementById(MODEL_SWITCH_BLOCKER_ID);
    if (!overlay) {
        overlay = document.createElement("div");
        overlay.id = MODEL_SWITCH_BLOCKER_ID;
        overlay.style.cssText = "position:fixed;inset:0;z-index:2147483647;display:flex;align-items:center;justify-content:center;background:rgba(10,12,16,.78);backdrop-filter:blur(6px);pointer-events:auto";
        const card = document.createElement("div");
        card.style.cssText = "width:min(420px,calc(100vw - 40px));padding:28px;border-radius:16px;background:#17191f;color:#fff;box-shadow:0 24px 80px rgba(0,0,0,.45);text-align:center";
        const title = document.createElement("div");
        title.dataset.codexppModelSwitchTitle = "true";
        title.style.cssText = "font-size:18px;font-weight:650";
        const detail = document.createElement("div");
        detail.textContent = "正在保存模型来源和登录配置；完成后 Codex 将自动重启，请不要重复操作。";
        detail.style.cssText = "margin-top:10px;font-size:13px;line-height:1.7;color:#b8bec9";
        card.append(title, detail);
        overlay.appendChild(card);
        for (const eventName of ["click", "pointerdown", "mousedown", "mouseup", "keydown"]) {
            overlay.addEventListener(eventName, (event) => {
                event.preventDefault();
                event.stopPropagation();
                event.stopImmediatePropagation?.();
            }, true);
        }
        document.body.appendChild(overlay);
    }
    const title = overlay.querySelector("[data-codexpp-model-switch-title]");
    if (title)
        title.textContent = `正在切换到：${label}`;
}
function hideModelSwitchBlocker() {
    document.getElementById(MODEL_SWITCH_BLOCKER_ID)?.remove();
}
function maybeShowQuotaBenefitRelayGuide() {
    if (!state.quotaBenefitRelayGuidePending)
        return;
    const picker = document.querySelector("select[data-codexpp-agent-provider-picker='true']");
    if (!picker || picker.disabled)
        return;
    document.querySelector(`[${QUOTA_BENEFIT_RELAY_GUIDE_ATTR}]`)?.remove();
    const guide = document.createElement("div");
    guide.setAttribute(QUOTA_BENEFIT_RELAY_GUIDE_ATTR, "v1");
    guide.style.cssText = "display:grid;gap:7px;margin-top:8px;padding:10px;border:1px solid rgba(239,68,68,.28);border-radius:10px;background:color-mix(in srgb,var(--color-token-main-surface-primary,#fff) 94%,#ef4444 6%);box-shadow:0 9px 24px rgba(90,20,28,.12)";
    const hint = document.createElement("div");
    hint.textContent = "模型来源列表已展开，请点击 AiOpenTool";
    hint.style.cssText = "font-size:11px;color:var(--color-token-text-secondary,#6b7280)";
    const option = document.createElement("button");
    option.type = "button";
    option.style.cssText = "display:flex;align-items:center;gap:9px;width:100%;padding:9px 11px;border:1px solid rgba(220,38,38,.32);border-radius:9px;background:rgba(220,38,38,.09);color:inherit;text-align:left;cursor:pointer;font:inherit;font-weight:650";
    const hand = document.createElement("span");
    hand.textContent = "☝";
    hand.setAttribute("aria-hidden", "true");
    hand.style.cssText = "font-size:22px;line-height:1;animation:codexpp-quota-guide-hand .8s ease-in-out infinite alternate";
    const label = document.createElement("span");
    label.textContent = BENEFIT_RELAY_LABEL;
    option.append(hand, label);
    option.addEventListener("click", (event) => {
        if (!event.isTrusted)
            return;
        state.quotaBenefitRelayGuidePending = false;
        guide.remove();
        picker.dispatchEvent(new Event("codexpp:select-aiopentool-benefit-relay"));
    });
    guide.append(hint, option);
    const animationStyle = document.createElement("style");
    animationStyle.textContent = "@keyframes codexpp-quota-guide-hand{from{transform:translateY(0)}to{transform:translateY(4px)}}";
    guide.appendChild(animationStyle);
    picker.closest("section")?.appendChild(guide);
    picker.focus();
}
function renderAgentProvidersPage(sectionsWrap, subtitle) {
    const grokSection = document.createElement("section");
    grokSection.className = "flex flex-col gap-2";
    grokSection.appendChild(sectionTitle("模型工具链"));
    const grokCard = roundedCard();
    // Grok/Gemini/Claude are served through New API in the supported desktop
    // flow. Keep their compatibility code available for legacy configs, but
    // do not expose local bridge switches that suggest the PC owns those
    // channels. Only direct GLM/Zhipu and DeepSeek remain user-configurable.
    grokCard.appendChild(modelToolBridgeRow(undefined, "glm"));
    grokCard.appendChild(modelToolBridgeRow(undefined, "deepseek"));
    const browserRow = actionRow("非官方登录浏览器助手", "安装或启动时自动准备，执行浏览器任务时自动连接，无需手动安装或启用。首次网站登录在专用 Chrome 窗口完成，之后保留登录状态。");
    const browserDescription = browserRow.querySelector(".text-token-text-secondary");
    const enableBrowserButton = compactButton("恢复自动连接", async () => {
        enableBrowserButton.disabled = true;
        if (browserDescription) browserDescription.textContent = "正在恢复自动连接…";
        try {
            await electron_1.ipcRenderer.invoke("codexpp:resume-nonofficial-browser");
            if (browserDescription) browserDescription.textContent = "已恢复自动连接，下次浏览器任务自动准备并连接。";
            enableBrowserButton.style.display = "none";
        } catch (error) {
            if (browserDescription) browserDescription.textContent = `启用失败：${firstLine(formatAgentProviderCaughtError(error))}`;
        } finally { enableBrowserButton.disabled = false; }
    });
    enableBrowserButton.style.display = "none";
    void electron_1.ipcRenderer.invoke("codexpp:get-nonofficial-browser-status").then(result => {
        if (result.paused) {
            enableBrowserButton.style.display = "";
            if (browserDescription) browserDescription.textContent = "浏览器控制已停止。需要继续时可恢复自动连接。";
        }
    }).catch(() => {});
    browserRow.querySelector("[data-codexpp-row-actions]")?.appendChild(enableBrowserButton);
    browserRow.querySelector("[data-codexpp-row-actions]")?.appendChild(compactButton("停止", async () => {
        try {
            await electron_1.ipcRenderer.invoke("codexpp:stop-nonofficial-browser");
            enableBrowserButton.style.display = "";
            if (browserDescription) browserDescription.textContent = "已停止浏览器控制。网站登录状态保留；需要继续时可恢复自动连接。";
        } catch (error) {
            if (browserDescription) browserDescription.textContent = `停止失败：${firstLine(formatAgentProviderCaughtError(error))}`;
        }
    }));
    grokCard.appendChild(browserRow);
    grokSection.appendChild(grokCard);
    const pickerSection = document.createElement("section");
    pickerSection.className = "flex flex-col gap-2";
    pickerSection.appendChild(sectionTitle("接入方式"));
    const pickerCard = roundedCard();
    const picker = agentSelect("codex-native", [
        ["codex-native", CODEX_NATIVE_MODEL_SOURCE_DISPLAY_LABEL],
        [BENEFIT_RELAY_SELECTION, BENEFIT_RELAY_MODEL_SOURCE_DISPLAY_LABEL],
        ...AGENT_PROVIDERS.map((provider) => [provider.id, provider.label]),
    ]);
    // Keep the native state available for persisted-session compatibility,
    // but remove the first “official login” choice from the user-facing
    // model-source switcher. AiOpenTool remains the visible login route.
    const officialLoginOption = picker.querySelector("option[value='codex-native']");
    if (officialLoginOption instanceof HTMLOptionElement) {
        officialLoginOption.hidden = true;
        officialLoginOption.style.display = "none";
        officialLoginOption.dataset.codexppHiddenOfficialLogin = "true";
    }
    picker.dataset.codexppAgentProviderPicker = "true";
    picker.disabled = true;
    pickerCard.appendChild(agentControlRow("当前模型来源", "默认沿用 Codex 自带模型。", picker));
    pickerSection.appendChild(pickerCard);
    sectionsWrap.appendChild(pickerSection);
    const providerContent = document.createElement("div");
    providerContent.className = "flex flex-col gap-[var(--padding-panel)]";
    sectionsWrap.appendChild(providerContent);
    sectionsWrap.appendChild(grokSection);
    providerContent.appendChild(rowSimple("正在读取当前模型来源", "正在从主进程读取真实接管状态。"));
    let committedSelection = "codex-native";
    const commitSelection = (selection) => {
        committedSelection = selection;
        picker.value = selection;
        writeAgentProviderSelection(selection);
    };
    const rollbackSelection = () => {
        state.modelSourceSwitchInFlight = null;
        picker.disabled = false;
        picker.value = committedSelection;
        hideModelSwitchBlocker();
        renderSelected(committedSelection);
    };
    const renderSelected = (selection, options = {}) => {
        providerContent.textContent = "";
        sectionsWrap.querySelector(':scope > [data-codexpp-benefit-relay-notice]')?.remove();
        if (!options.syncSelection)
            commitSelection(selection);
        if (options.syncSelection) {
            if (state.modelSourceSwitchInFlight) {
                picker.value = committedSelection;
                return;
            }
            state.modelSourceSwitchInFlight = selection;
            picker.disabled = true;
            const selectionLabel = selection === "codex-native"
                ? "Codex 原生模型"
                : selection === BENEFIT_RELAY_SELECTION
                    ? BENEFIT_RELAY_LABEL
                    : agentProviderMeta(selection).label;
            showModelSwitchBlocker(selectionLabel);
            if (selection === "codex-native") {
                resetAgentProviderAccessModeDefaults("bridge");
            }
            else if (selection === BENEFIT_RELAY_SELECTION) {
                void activateBenefitRelayPreset()
                    .then(async (result) => {
                    if (result?.ok === true && result?.authorizationOpened === true && result?.activated !== true) {
                        rollbackSelection();
                        providerContent.appendChild(rowSimple("AiOpenTool 授权进行中", "请在已打开的授权页完成认证；当前模型来源尚未切换。"));
                        return;
                    }
                    if (result?.ok !== true || result?.activated !== true) {
                        throw new Error(String(result?.message || "AiOpenTool model source switch failed; official login remains active."));
                    }
                    commitSelection(BENEFIT_RELAY_SELECTION);
                    refreshComposerModelSourceLabel();
                    // The main process returns a top-level acknowledgement and
                    // normally owns the single restart. Do not infer a hot
                    // switch or schedule another restart after that ACK.
                    if (result.relaunchScheduled === true) return;
                    const restarted = await promptCodexRestartForModelSwitch({
                        activeProvider: "relay",
                        restartRequired: true,
                        restartMode: "app",
                    }, BENEFIT_RELAY_LABEL);
                    if (!restarted) {
                        state.modelSourceSwitchInFlight = null;
                        picker.disabled = false;
                        hideModelSwitchBlocker();
                    }
                })
                    .catch((e) => {
                    rollbackSelection();
                    providerContent.appendChild(rowSimple("无法启用福利站", formatAgentProviderCaughtError(e)));
                });
            }
            else {
                ensureThirdPartyPureApiAccessMode(selection);
            }
            if (selection !== BENEFIT_RELAY_SELECTION) {
                void electron_1.ipcRenderer.invoke("codexpp:set-active-agent-provider", selection)
                    .then(async (result) => {
                const expectedProvider = selection === "codex-native" ? "codex-native" : selection;
                if (!result || result.activeProvider !== expectedProvider || result.restartRequired !== true || result.restartMode !== "app") {
                    throw new Error("模型来源切换未完整提交，已保留原登录态。");
                }
                commitSelection(selection);
                refreshComposerModelSourceLabel();
                const restarted = await promptCodexRestartForModelSwitch(result, selection === "codex-native"
                    ? "Codex 官方登录"
                    : agentProviderMeta(selection).label);
                if (!restarted) {
                    state.modelSourceSwitchInFlight = null;
                    picker.disabled = false;
                    hideModelSwitchBlocker();
                }
            })
                    .catch((e) => {
                    state.modelSourceSwitchInFlight = null;
                    picker.disabled = false;
                    picker.value = committedSelection;
                    hideModelSwitchBlocker();
                    providerContent.textContent = "";
                    renderAgentProviderPage(providerContent, selection, subtitle, {
                        forcePureApi: true,
                    });
                    providerContent.appendChild(rowSimple("无法切换模型来源", formatAgentProviderCaughtError(e)));
                });
            }
        }
        if (selection === "codex-native") {
            if (subtitle)
                subtitle.textContent = "使用 Codex 当前的 OpenAI 原生模型配置，不需要额外填写服务商信息。";
            renderBenefitRelayNotice(sectionsWrap, pickerSection);
            renderCodexNativeProvider(providerContent);
            return;
        }
        const meta = agentProviderMeta(selection);
        if (subtitle)
            subtitle.textContent = meta.description;
        if (selection === BENEFIT_RELAY_SELECTION) {
            renderAgentProviderPage(providerContent, "relay", subtitle, {
                compactBenefitRelay: true,
                benefitRelayNoticeContainer: sectionsWrap,
                benefitRelayNoticeBefore: pickerSection,
            });
            return;
        }
        renderAgentProviderPage(providerContent, selection, subtitle, {
            forcePureApi: options.syncSelection === true,
        });
    };
    picker.addEventListener("change", (event) => {
        if (!event.isTrusted)
            return;
        renderSelected(asAgentProviderSelection(picker.value), {
            syncSelection: true,
        });
    });
    picker.addEventListener("codexpp:select-aiopentool-benefit-relay", () => {
        renderSelected(BENEFIT_RELAY_SELECTION, { syncSelection: true });
    });
    void electron_1.ipcRenderer.invoke("codexpp:get-active-agent-provider")
        .then(async (active) => {
        const next = await resolveInitialAgentProviderSelection(active);
        picker.value = next;
        renderSelected(next);
    })
        .catch((e) => {
        providerContent.textContent = "";
        providerContent.appendChild(rowSimple("无法读取当前模型来源", formatAgentProviderCaughtError(e)));
    })
        .finally(() => {
        picker.disabled = false;
        maybeShowQuotaBenefitRelayGuide();
    });
}
function renderCodexNativeProvider(sectionsWrap) {
    const section = document.createElement("section");
    section.className = "flex flex-col gap-2";
    section.appendChild(sectionTitle("Codex 原生模型"));
    const card = roundedCard();
    card.appendChild(rowSimple("使用 Codex / OpenAI 原生模型", "当前会继续使用 Codex 自身的模型选择和鉴权配置；第三方接入不会覆盖它。"));
    section.appendChild(card);
    sectionsWrap.appendChild(section);
}

function readAgentProviderSelection() {
    return asAgentProviderSelection(localStorage.getItem(AGENT_PROVIDER_SELECTION_KEY));
}
function writeAgentProviderSelection(selection) {
    localStorage.setItem(AGENT_PROVIDER_SELECTION_KEY, selection);
}
async function resolveInitialAgentProviderSelection(active) {
    const selection = asAgentProviderSelection(active);
    if (selection !== "relay")
        return selection;
    try {
        const relay = await electron_1.ipcRenderer.invoke("codexpp:get-agent-provider-config", "relay");
        if (isBenefitRelayConfig(relay))
            return BENEFIT_RELAY_SELECTION;
    }
    catch {
        const stored = readAgentProviderSelection();
        if (stored === BENEFIT_RELAY_SELECTION)
            return BENEFIT_RELAY_SELECTION;
    }
    return "relay";
}
function isBenefitRelayConfig(config) {
    if (!config || typeof config !== "object")
        return false;
    return String(config.relaySource ?? "") === BENEFIT_RELAY_SOURCE;
}
async function activateBenefitRelayPreset() {
    let timer;
    try {
        return await Promise.race([
            electron_1.ipcRenderer.invoke("codexpp:activate-aiopentool-benefit-relay"),
            new Promise((_, reject) => {
                timer = setTimeout(() => reject(new Error("AiOpenTool 模型来源切换超时，请检查网络后重试。")), 20_000);
            }),
        ]);
    }
    finally {
        if (timer)
            clearTimeout(timer);
    }
}
async function promptCodexRestartForModelSwitch(result, label) {
    if (!result || result.restartRequired !== true || result.restartMode !== "app")
        return false;
    try {
        const restart = await electron_1.ipcRenderer.invoke("codexpp:restart-codex-for-model-switch", {
            reason: String(result.activeProvider || label || "agent-provider"),
        });
        if (restart?.ok)
            return true;
        window.alert("重启调度失败，请手动关闭并重新打开 Codex。");
    }
    catch (e) {
        window.alert(`重启调度失败：${formatAgentProviderCaughtError(e)}`);
    }
    return false;
}
function resetAgentProviderAccessModeDefaults(accessMode) {
    for (const provider of AGENT_PROVIDERS) {
        if (provider.id === "relay")
            continue;
        void electron_1.ipcRenderer.invoke("codexpp:set-agent-provider-config", provider.id, { accessMode }).catch(() => undefined);
    }
}
function ensureThirdPartyPureApiAccessMode(selection) {
    if (selection === "codex-native")
        return;
    void electron_1.ipcRenderer.invoke(
        "codexpp:set-agent-provider-config",
        selection,
        { accessMode: "pure-api" },
        selection === "relay" ? "ordinary" : undefined,
    ).catch(() => undefined);
}
function asAgentProviderSelection(value) {
    if (value === BENEFIT_RELAY_SELECTION)
        return BENEFIT_RELAY_SELECTION;
    if (value === "deepseek" || value === "zhipu" || value === "qwen" || value === "relay")
        return value;
    return "codex-native";
}
function renderAgentProviderPage(sectionsWrap, providerId, subtitle, options = {}) {
    const meta = agentProviderMeta(providerId);
    const settings = document.createElement("section");
    settings.className = "flex flex-col gap-2";
    settings.appendChild(sectionTitle("连接设置"));
    const settingsCard = roundedCard();
    settingsCard.appendChild(rowSimple("正在加载连接设置", "正在读取本机保存的接入配置。"));
    settings.appendChild(settingsCard);
    if (options.compactBenefitRelay && providerId === "relay") {
        renderBenefitRelayNotice(options.benefitRelayNoticeContainer ?? sectionsWrap, options.benefitRelayNoticeBefore);
    }
    sectionsWrap.appendChild(settings);
    void electron_1.ipcRenderer
        .invoke(
        "codexpp:get-agent-provider-config",
        providerId,
        providerId === "relay" && !options.compactBenefitRelay ? "ordinary" : undefined,
    )
        .then((config) => {
        if (subtitle)
            subtitle.textContent = meta.description;
        settingsCard.textContent = "";
        const viewConfig = options.forcePureApi ? { ...config, accessMode: "pure-api" } : config;
        renderAgentProviderConfig(settingsCard, providerId, viewConfig, options);
    })
        .catch((e) => {
        if (subtitle)
            subtitle.textContent = `无法加载 ${meta.label} 配置。`;
        settingsCard.textContent = "";
        settingsCard.appendChild(rowSimple("无法加载连接设置", String(e)));
    });
}
function renderAgentProviderConfig(settingsCard, providerId, config, options) {
    const renderOptions = options ?? {};
    if (renderOptions.compactBenefitRelay && providerId === "relay") {
        renderBenefitRelayCompactConfig(settingsCard);
        return;
    }
    const authoritativeRemoteOnly = providerId === "qwen" || providerId === "deepseek"
        || providerId === "zhipu"
        || (providerId === "relay" && isBenefitRelayConfig(config));
    const meta = agentProviderMeta(providerId);
    let enabled = config.enabled;
    const apiKeyInput = agentTextInput(config.apiKey, "sk-...", "password");
    const apiKeyControl = providerId === "relay" ? apiKeyInput : apiKeyInputWithXiaobaiAssist(apiKeyInput, providerId);
    let relayProfiles = normalizeRelayProfileList(config.relayProfiles);
    const relayProfileSelect = agentSelect(config.relayProfileId ?? "", relayProfileOptions(relayProfiles));
    const relayProtocolSelect = agentSelect(config.relayProtocol ?? (providerId === "qwen" ? "chat-completions" : "responses"), [
        ["chat-completions", "Chat Completions"],
        ["responses", "Responses API（失败自动回退 Chat Completions）"],
    ]);
    const relayImportStatus = document.createElement("div");
    relayImportStatus.className = "min-h-5 text-xs text-token-text-secondary";
    let currentZhipuVariant = config.variant === "coding-plan" ? "coding-plan" : "normal";
    let zhipuNormalApiKey = config.normalApiKey || (currentZhipuVariant === "normal" ? config.apiKey : "");
    let zhipuCodingPlanApiKey = config.codingPlanApiKey || (currentZhipuVariant === "coding-plan" ? config.apiKey : "");
    const baseUrlInput = agentTextInput(config.baseUrl, agentBaseUrlPlaceholder(providerId, config.mode));
    let persistedModels = normalizePersistedAgentModels(config.availableModels);
    let persistedModel = typeof config.model === "string" ? config.model.trim() : "";
    const modelSelect = agentModelSelect(persistedModel);
    const modelStatus = document.createElement("div");
    modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
    const refreshModelsButton = compactButton("刷新模型列表", () => {
        void refreshModels();
    });
    const appIdInput = agentTextInput(config.appId, "app-...");
    const sessionIdInput = agentTextInput(config.sessionId, "可选，用于连续对话");
    const systemPromptInput = agentTextarea(config.systemPrompt, "可选，例如：你是一个严谨的代码助手。", 3);
    const temperatureInput = agentNumberInput(config.temperature, "0.7", "0", "2", "0.1");
    const maxTokensInput = agentNumberInput(config.maxTokens, "2048", "1", "384000", "1");
    const modeSelect = agentSelect(config.mode, [
        ["app", "百炼智能体应用"],
        ["chat", "千问模型（OpenAI 兼容）"],
    ]);
    const protocolSelectionVisible = () => providerId === "deepseek"
        || providerId === "zhipu"
        || (providerId === "qwen" && modeSelect.value === "chat");
    let advancedProtocolRow = null;
    const syncProtocolSelectionVisibility = () => {
        if (advancedProtocolRow)
            advancedProtocolRow.hidden = !protocolSelectionVisible();
    };
    const accessModeSelect = agentSelect("pure-api", [
        ["bridge", "桥接模式（保留 Codex 登录）"],
        ["pure-api", "纯 API 模式（不依赖官方登录）"],
    ]);
    const variantSelect = agentSelect(config.variant ?? "normal", [
        ["normal", "普通 API"],
        ["coding-plan", "Coding Plan"],
    ]);
    const zhipuRegionSelect = agentSelect(zhipuRegionSelection(config.zhipuRegion), [
        ["domestic", "国内站（默认）"],
        ["international", "海外站（z.ai）"],
        ["third-party", "第三方"],
    ]);
    let currentZhipuRegion = zhipuRegionSelection(config.zhipuRegion);
    let zhipuThirdPartyBaseUrl = config.zhipuThirdPartyBaseUrl || (currentZhipuRegion === "third-party" ? config.baseUrl : "") || "";
    const zhipuBaseUrlSlot = document.createElement("div");
    const advancedBaseUrlSlot = document.createElement("div");
    const zhipuBaseUrlRow = providerId === "zhipu"
        ? agentControlRow("业务地址（Base URL）", "填写第三方 API 服务地址，例如 https://example.com/v1；继续使用智普工具链转换。", baseUrlInput)
        : null;
    const syncZhipuBaseUrlVisibility = () => {
        if (!zhipuBaseUrlRow) return;
        const thirdParty = zhipuRegionSelect.value === "third-party";
        (thirdParty ? zhipuBaseUrlSlot : advancedBaseUrlSlot).appendChild(zhipuBaseUrlRow);
        baseUrlInput.placeholder = thirdParty ? "https://example.com/v1" : agentBaseUrlPlaceholder(providerId, config.mode);
    };
    let savedStatus = null;
    let saveTimer = null;
    let lastAutoTestFingerprint = "";
    let lastTrustedUserEditAt = 0;
    const markTrustedUserEdit = (event) => {
        if (event && !event.isTrusted)
            return;
        lastTrustedUserEditAt = Date.now();
    };
    const isQwen = providerId === "qwen";
    const qwenServiceSelect = agentSelect(qwenService(config.baseUrl || QWEN_BEIJING), [
        ["beijing", "阿里云百炼（北京）"],
        ["huniu", "虎牛 TokenHub"],
        ["custom", "百炼业务空间或自定义地址"],
    ]);
    const qwenChatRows = [];
    const qwenAppRows = [];
    let qwenRevision = 0;
    let qwenRequest = 0;
    let qwenPreviousBase = config.baseUrl || "";
    const syncQwenFields = () => {
        if (!isQwen) return;
        const chat = modeSelect.value === "chat";
        for (const row of qwenChatRows) row.style.display = chat ? "" : "none";
        for (const row of qwenAppRows) row.style.display = chat ? "none" : "";
        baseUrlInput.readOnly = chat && qwenServiceSelect.value !== "custom";
        baseUrlInput.placeholder = chat ? "https://example.com/v1" : QWEN_APP;
        qwenAction.textContent = chat ? "测试并启用千问" : "测试百炼应用";
    };
    const resetQwenCatalog = () => {
        ++qwenRevision;
        ++qwenRequest;
        clearTimeout(saveTimer);
        saveTimer = null;
        persistedModels = [];
        persistedModel = "";
        modelSelect.value = "";
        setAgentModelOptions(modelSelect, [], "", [], "qwen", true);
        refreshModelsButton.disabled = modeSelect.value !== "chat";
        modelSelect.disabled = true;
        modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
        modelStatus.textContent = "请填写对应服务的密钥并刷新模型列表。";
    };
    const chooseQwenEndpoint = () => {
        resetQwenCatalog();
        apiKeyInput.value = "";
        sessionIdInput.value = "";
        appIdInput.value = "";
        relayProtocolSelect.value = "chat-completions";
        baseUrlInput.value = modeSelect.value === "app" ? QWEN_APP
            : qwenServiceSelect.value === "beijing" ? QWEN_BEIJING
            : qwenServiceSelect.value === "huniu" ? QWEN_HUNIU : "";
        qwenPreviousBase = baseUrlInput.value;
        syncQwenFields();
        syncProtocolSelectionVisibility();
        savedStatus.textContent = "切换服务后请重新填写密钥。未填写前保留原配置。";
    };
    qwenServiceSelect.addEventListener("change", event => {
        if (!isQwen || !event.isTrusted) return;
        markTrustedUserEdit(event);
        chooseQwenEndpoint();
    });
    const qwenAction = compactButton("测试并启用千问", async () => {
        if (!isQwen || qwenAction.disabled) return;
        markTrustedUserEdit();
        if (!isAgentProviderReadyForAutoTest(providerId, collect())) {
            savedStatus.textContent = modeSelect.value === "chat"
                ? "请启用入口、核对地址和密钥，刷新后选择模型。"
                : "请启用入口并填写应用地址、密钥和应用 ID。";
            return;
        }
        clearTimeout(saveTimer);
        saveTimer = null;
        qwenAction.disabled = true;
        try { await maybeAutoTest(true); }
        finally { qwenAction.disabled = false; }
    });
    const syncRelayProfileSelect = (selectedId) => {
        setAgentSelectOptions(relayProfileSelect, relayProfileOptions(relayProfiles), selectedId || relayProfileSelect.value);
    };
    const applyRelayProfileToInputs = (profile) => {
        if (!profile)
            return;
        apiKeyInput.value = profile.apiKey ?? "";
        baseUrlInput.value = profile.baseUrl ?? "";
        if (profile.model)
            modelSelect.value = profile.model;
        relayProtocolSelect.value = profile.protocol === "responses" ? "responses" : "chat-completions";
    };
    const importRelayProfilesButton = (source, label) => compactButton(label, async () => {
        relayImportStatus.className = "min-h-5 text-xs text-token-text-secondary";
        relayImportStatus.textContent = `正在读取 ${label}。`;
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:import-agent-relay-profiles", source);
            if (result?.config) {
                applyExternalConfig(result.config);
            }
            relayImportStatus.className = result?.ok
                ? "min-h-5 text-xs text-token-charts-green"
                : "min-h-5 text-xs text-token-charts-red";
            relayImportStatus.textContent = result?.message ?? "导入完成。";
        }
        catch (e) {
            relayImportStatus.className = "min-h-5 text-xs text-token-charts-red";
            relayImportStatus.textContent = firstLine(formatAgentProviderCaughtError(e));
        }
    });
    const relayXiaobaiAssist = relayXiaobaiAssistControl(relayProfileSelect, () => relayImportStartUrl(baseUrlInput.value || selectedRelayProfile(relayProfiles, relayProfileSelect.value)?.baseUrl || ""));
        relayProfileSelect.addEventListener("change", (event) => {
            if (!event.isTrusted)
                return;
            markTrustedUserEdit(event);
            applyRelayProfileToInputs(selectedRelayProfile(relayProfiles, relayProfileSelect.value));
            scheduleAutoSave({ refreshModels: true, autoTest: true });
        });
        relayProtocolSelect.addEventListener("change", (event) => {
            if (!event.isTrusted)
                return;
            markTrustedUserEdit(event);
            if (isQwen) {
                ++qwenRequest;
                refreshModelsButton.disabled = false;
            }
            scheduleAutoSave({ refreshModels: true, autoTest: true });
        });
        modeSelect.addEventListener("change", (event) => {
            if (!event.isTrusted)
                return;
        markTrustedUserEdit(event);
        if (providerId !== "qwen")
            return;
        autoSwitchThirdPartyModelToPureApi();
        chooseQwenEndpoint();
    });
    variantSelect.addEventListener("change", (event) => {
        if (!event.isTrusted)
            return;
        markTrustedUserEdit(event);
        if (providerId !== "zhipu")
            return;
        autoSwitchThirdPartyModelToPureApi();
        if (currentZhipuVariant === "coding-plan") {
            zhipuCodingPlanApiKey = apiKeyInput.value.trim();
        }
        else {
            zhipuNormalApiKey = apiKeyInput.value.trim();
        }
        currentZhipuVariant = variantSelect.value === "coding-plan" ? "coding-plan" : "normal";
        apiKeyInput.value = currentZhipuVariant === "coding-plan" ? zhipuCodingPlanApiKey : zhipuNormalApiKey;
        const current = baseUrlInput.value.trim();
        const region = zhipuRegionSelection(zhipuRegionSelect.value);
        const knownBases = [
            zhipuBaseUrlForVariant("normal", "domestic"),
            zhipuBaseUrlForVariant("coding-plan", "domestic"),
            zhipuBaseUrlForVariant("normal", "international"),
            zhipuBaseUrlForVariant("coding-plan", "international"),
        ];
        if (region !== "third-party" && (!current || knownBases.includes(current))) {
            baseUrlInput.value = zhipuBaseUrlForVariant(variantSelect.value === "coding-plan" ? "coding-plan" : "normal", region);
        }
        scheduleAutoSave({ refreshModels: true, autoTest: true });
    });
    zhipuRegionSelect.addEventListener("change", (event) => {
        if (!event.isTrusted)
            return;
        markTrustedUserEdit(event);
        if (providerId !== "zhipu")
            return;
        autoSwitchThirdPartyModelToPureApi();
        if (currentZhipuRegion === "third-party") zhipuThirdPartyBaseUrl = baseUrlInput.value.trim();
        const region = zhipuRegionSelection(zhipuRegionSelect.value);
        baseUrlInput.value = zhipuBaseUrlAfterRegionChange(baseUrlInput.value, region, variantSelect.value, zhipuThirdPartyBaseUrl);
        if (region === "third-party" && currentZhipuRegion !== region) relayProtocolSelect.value = "chat-completions";
        currentZhipuRegion = region;
        syncZhipuBaseUrlVisibility();
        scheduleAutoSave({ refreshModels: true, autoTest: true });
    });
    const collect = () => {
        const variant = variantSelect.value === "coding-plan" ? "coding-plan" : "normal";
        let normalApiKey = zhipuNormalApiKey;
        let codingPlanApiKey = zhipuCodingPlanApiKey;
        if (providerId === "zhipu") {
            if (variant === "coding-plan")
                codingPlanApiKey = apiKeyInput.value.trim();
            else
                normalApiKey = apiKeyInput.value.trim();
        }
        return {
            provider: providerId,
            enabled,
            apiKey: apiKeyInput.value.trim(),
            normalApiKey,
            codingPlanApiKey,
            baseUrl: isQwen && modeSelect.value === "chat" ? qwenChatBaseUrl(baseUrlInput.value) : baseUrlInput.value.trim(),
            model: modelSelect.value,
            appId: appIdInput.value.trim(),
            mode: providerId === "relay" ? "chat" : (modeSelect.value === "chat" ? "chat" : "app"),
            accessMode: "pure-api",
            variant: providerId === "relay" ? "normal" : variant,
            zhipuRegion: providerId === "zhipu" ? zhipuRegionSelection(zhipuRegionSelect.value) : "domestic",
            zhipuThirdPartyBaseUrl: providerId === "zhipu"
                ? (zhipuRegionSelect.value === "third-party" ? baseUrlInput.value.trim() : zhipuThirdPartyBaseUrl) : "",
            systemPrompt: systemPromptInput.value.trim(),
            temperature: clampNumber(Number(temperatureInput.value), 0, 2, config.temperature),
            maxTokens: Math.round(clampNumber(Number(maxTokensInput.value), 1, 384000, config.maxTokens)),
            sessionId: sessionIdInput.value.trim(),
            relayProtocol: relayProtocolSelect.value === "responses" ? "responses" : "chat-completions",
            relayProfileId: relayProfileSelect.value,
            relayName: selectedRelayProfile(relayProfiles, relayProfileSelect.value)?.name ?? "",
            relaySource: selectedRelayProfile(relayProfiles, relayProfileSelect.value)?.source ?? "",
            relayProfiles,
        };
    };
    const autoSwitchThirdPartyModelToPureApi = () => {
        if (providerId === "relay")
            return;
        if (accessModeSelect.value === "pure-api")
            return;
        accessModeSelect.value = "pure-api";
        if (savedStatus) {
            savedStatus.className = "min-h-5 text-sm text-token-text-secondary";
            savedStatus.textContent = "已自动切换为纯 API 模式，正在等待输入完成后自动保存。";
        }
    };
    const refreshModels = async (options = {}) => {
        const requestId = ++qwenRequest;
        if (isQwen && modeSelect.value === "chat" && !qwenChatBaseUrl(baseUrlInput.value)) {
            modelStatus.textContent = "请填写有效的服务地址，不要在地址中附加密钥、查询参数或片段。";
            return;
        }
        if (!shouldUseModelSelect(providerId, modeSelect.value)) {
            setAgentModelOptions(modelSelect, [], "");
            modelSelect.disabled = true;
            modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
            modelStatus.textContent = "百炼智能体应用模式不需要选择模型。";
            if (options.autoTest)
                void maybeAutoTest();
            return;
        }
        if (providerId === "zhipu" && zhipuRegionSelect.value === "third-party" && !isZhipuThirdPartyUrlReady(baseUrlInput.value)) {
            modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
            modelStatus.textContent = "请先填写有效的第三方业务地址（http:// 或 https://）。";
            return;
        }
        if (!apiKeyInput.value.trim()) {
            persistedModels = [];
            setAgentModelOptions(modelSelect, [], persistedModel || agentDefaultModelFallbacks(providerId)[0] || "", [], providerId, authoritativeRemoteOnly);
            modelSelect.disabled = false;
            modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
            modelStatus.textContent = "填写 API Key 后会自动刷新；也可手动点击刷新模型列表。";
            return;
        }
        refreshModelsButton.disabled = true;
        modelSelect.disabled = true;
        modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
        modelStatus.textContent = "正在请求模型列表。";
        try {
            // A manual refresh can precede the debounced save. Bind the catalog to this key first.
            if (isQwen && saveTimer) {
                clearTimeout(saveTimer);
                saveTimer = null;
                await saveConfig({ quiet: true });
                if (requestId !== qwenRequest) return;
            }
            const result = await electron_1.ipcRenderer.invoke(
            "codexpp:list-agent-provider-models",
            providerId,
            collect(),
            providerId === "relay" ? "ordinary" : undefined,
        );
            if (isQwen && requestId !== qwenRequest) return;
            if (result.disabledReason) {
                setAgentModelOptions(modelSelect, [], "");
                modelSelect.disabled = true;
                modelStatus.textContent = result.disabledReason;
                if (options.autoTest)
                    void maybeAutoTest();
                return;
            }
            const preference = agentModelPreference(providerId, variantSelect.value === "coding-plan" ? "coding-plan" : "normal", modelSelect.value || (isQwen ? persistedModel : config.model));
            const previousModel = modelSelect.value;
            persistedModels = normalizePersistedAgentModels(result.models);
            setAgentModelOptions(modelSelect, result.models, preference.preferred, preference.fallbacks, providerId, authoritativeRemoteOnly);
            persistedModel = modelSelect.value;
            modelSelect.disabled = false;
            modelStatus.className = result.models.length > 0
                ? "min-h-5 text-xs text-token-charts-green"
                : "min-h-5 text-xs text-token-text-secondary";
            modelStatus.textContent = result.models.length > 0
                ? agentModelListStatusText(providerId, variantSelect.value, result.models, modelSelect.value)
                : authoritativeRemoteOnly
                    ? "服务商没有返回可选模型。"
                    : "服务商没有返回可选模型，已保留默认候选。";
            if (result.models.length > 0 && modelSelect.value && modelSelect.value !== previousModel) {
                autoSwitchThirdPartyModelToPureApi();
                void saveConfig({ quiet: true });
            }
            if (!isQwen && options.autoTest) {
                if (result.models.length > 0)
                    void maybeAutoTest();
                else if (modelSelect.value.trim())
                    void maybeAutoTest();
                else
                    showAgentProviderTestDialog("测试失败", "服务商没有返回可选模型，暂时无法发送测试请求。请确认 API Key 权限、账号地域和 Base URL 是否匹配。", "error");
            }
        }
        catch (e) {
            if (isQwen && requestId !== qwenRequest) return;
            persistedModels = [];
            setAgentModelOptions(modelSelect, [], persistedModel || agentDefaultModelFallbacks(providerId)[0] || "", [], providerId, authoritativeRemoteOnly);
            modelSelect.disabled = false;
            modelStatus.className = "min-h-5 text-xs text-token-charts-red";
            modelStatus.textContent = firstLine(formatAgentProviderCaughtError(e));
            if (!isQwen && options.autoTest && isCompleteAgentApiKey(apiKeyInput.value)) {
                if (modelSelect.value.trim()) void maybeAutoTest();
                else showAgentProviderTestDialog("测试失败", `无法读取模型列表。\n\n${formatAgentProviderCaughtError(e)}`, "error");
            }
        }
        finally {
            if (!isQwen || requestId === qwenRequest) refreshModelsButton.disabled = false;
        }
    };
    const applyExternalConfig = (next) => {
        if (isQwen) resetQwenCatalog();
        enabled = next.enabled;
        currentZhipuVariant = next.variant === "coding-plan" ? "coding-plan" : "normal";
        zhipuNormalApiKey = next.normalApiKey || (currentZhipuVariant === "normal" ? next.apiKey : "");
        zhipuCodingPlanApiKey = next.codingPlanApiKey || (currentZhipuVariant === "coding-plan" ? next.apiKey : "");
        apiKeyInput.value = next.apiKey ?? "";
        baseUrlInput.value = next.baseUrl ?? "";
        persistedModels = normalizePersistedAgentModels(next.availableModels);
        persistedModel = typeof next.model === "string" ? next.model.trim() : "";
        modelSelect.value = persistedModel;
        appIdInput.value = next.appId ?? "";
        sessionIdInput.value = next.sessionId ?? "";
        systemPromptInput.value = next.systemPrompt ?? "";
        temperatureInput.value = String(next.temperature ?? config.temperature);
        maxTokensInput.value = String(next.maxTokens ?? config.maxTokens);
        modeSelect.value = next.mode ?? "chat";
        if (isQwen) {
            qwenServiceSelect.value = qwenService(baseUrlInput.value);
            qwenPreviousBase = baseUrlInput.value;
            syncQwenFields();
        }
        accessModeSelect.value = "pure-api";
        variantSelect.value = currentZhipuVariant;
        zhipuRegionSelect.value = zhipuRegionSelection(next.zhipuRegion);
        currentZhipuRegion = zhipuRegionSelect.value;
        zhipuThirdPartyBaseUrl = next.zhipuThirdPartyBaseUrl || (currentZhipuRegion === "third-party" ? next.baseUrl : "") || "";
        syncZhipuBaseUrlVisibility();
        relayProfiles = normalizeRelayProfileList(next.relayProfiles);
        syncRelayProfileSelect(next.relayProfileId ?? "");
        relayProtocolSelect.value = next.relayProtocol === "chat-completions" || (isQwen && !next.relayProtocol) ? "chat-completions" : "responses";
        if (savedStatus) {
            savedStatus.className = "min-h-5 text-sm text-token-charts-green";
            savedStatus.textContent = providerId === "relay" ? "已导入中转站配置并刷新。" : "已从小白AI工具箱写入并刷新。";
        }
        refreshComposerModelSourceLabel();
        syncModelSelectState();
        syncProtocolSelectionVisibility();
        void refreshModels({ autoTest: true });
    };
    const onExternalConfig = (event) => {
        if (!settingsCard.isConnected) {
            window.removeEventListener(AGENT_PROVIDER_EXTERNAL_CONFIG_EVENT, onExternalConfig);
            return;
        }
        const detail = event.detail;
        if (detail?.providerId !== providerId || !detail.config)
            return;
        applyExternalConfig(detail.config);
    };
    window.addEventListener(AGENT_PROVIDER_EXTERNAL_CONFIG_EVENT, onExternalConfig);
    const syncModelSelectState = () => {
        refreshModelsButton.disabled = !shouldUseModelSelect(providerId, modeSelect.value);
        if (!shouldUseModelSelect(providerId, modeSelect.value)) {
            setAgentModelOptions(modelSelect, [], "");
            modelSelect.disabled = true;
            modelStatus.className = "min-h-5 text-xs text-token-text-secondary";
            modelStatus.textContent = "百炼智能体应用模式不需要选择模型。";
        }
        else {
            const preference = agentModelPreference(
                providerId,
                variantSelect.value === "coding-plan" ? "coding-plan" : "normal",
                persistedModel || modelSelect.value,
            );
            setAgentModelOptions(
                modelSelect,
                apiKeyInput.value.trim() ? persistedModels : [],
                preference.preferred,
                preference.fallbacks,
                providerId,
                authoritativeRemoteOnly,
            );
            persistedModel = modelSelect.value;
            modelSelect.disabled = false;
        }
    };
    const saveConfig = async (options = {}) => {
        const revision = qwenRevision;
        if (isQwen && !collect().baseUrl) {
            savedStatus.textContent = "请先填写有效的千问服务地址。";
            return;
        }
        if (savedStatus && !options.quiet) {
            savedStatus.className = "min-h-5 text-sm text-token-text-secondary";
            savedStatus.textContent = options.status ?? "正在自动保存。";
        }
        const saved = await electron_1.ipcRenderer.invoke(
            "codexpp:set-agent-provider-config",
            providerId,
            collect(),
            providerId === "relay" ? "ordinary" : undefined,
        );
        if (isQwen && revision !== qwenRevision) return;
        persistedModels = normalizePersistedAgentModels(saved?.availableModels);
        persistedModel = typeof saved?.model === "string" ? saved.model.trim() : modelSelect.value;
        if (shouldUseModelSelect(providerId, modeSelect.value))
            syncModelSelectState();
        if (savedStatus && !options.quiet) {
            savedStatus.className = "min-h-5 text-sm text-token-charts-green";
            savedStatus.textContent = "已自动保存。";
        }
        refreshComposerModelSourceLabel();
        return saved;
    };
    const maybeAutoTest = async (explicit = false) => {
        if (isQwen && !explicit) return;
        const revision = qwenRevision;
        const current = collect();
        if (!isAgentProviderReadyForAutoTest(providerId, current))
            return;
        const apiKey = current.apiKey ?? "";
        const fingerprint = JSON.stringify({
            providerId,
            enabled: current.enabled,
            mode: current.mode,
            accessMode: current.accessMode,
            baseUrl: current.baseUrl,
            model: current.model,
            appId: current.appId,
            relayProtocol: current.relayProtocol,
            relayProfileId: current.relayProfileId,
            apiKey: `${apiKey.length}:${apiKey.slice(-8)}`,
        });
        if (!explicit && fingerprint === lastAutoTestFingerprint)
            return;
        lastAutoTestFingerprint = fingerprint;
        showAgentProviderTestDialog("正在测试接入", "正在向所选服务发送测试请求。", "pending");
        try {
            await saveConfig({ quiet: true });
            if (isQwen && revision !== qwenRevision) {
                showAgentProviderTestDialog("测试已取消", "千问配置已更改。", "error");
                return;
            }
            const result = await electron_1.ipcRenderer.invoke(
            "codexpp:test-agent-provider",
            providerId,
            { prompt: DEFAULT_AGENT_TEST_PROMPT, config: current },
            providerId === "relay" ? "ordinary" : undefined,
        );
            if (isQwen && (revision !== qwenRevision || !settingsCard.isConnected)) {
                showAgentProviderTestDialog("配置已更改", "已忽略旧配置的测试结果。", "error");
                return;
            }
            if (result.sessionId)
                sessionIdInput.value = result.sessionId;
            if (isQwen && result.relayProtocol === "chat-completions") {
                // An approved Responses fallback must also be used for activation.
                current.relayProtocol = result.relayProtocol;
                relayProtocolSelect.value = result.relayProtocol;
            }
            if (isQwen && current.mode === "app") {
                showAgentProviderTestDialog("应用测试成功", formatAgentProviderTestResult(result), "success");
                return;
            }
            const shouldAutoActivate = Date.now() - lastTrustedUserEditAt < 120_000;
            const activation = shouldAutoActivate
                ? await electron_1.ipcRenderer.invoke("codexpp:activate-agent-provider", providerId, current)
                : null;
            if (activation) {
                refreshComposerModelSourceLabel();
                const restartScheduled = await promptCodexRestartForModelSwitch(activation, agentProviderMeta(providerId).label);
                if (!restartScheduled && activation.restartMode !== "app")
                    await waitForAgentProviderActivationReload(providerId, current);
            }
            showAgentProviderTestDialog("测试成功", activation
                ? `${formatAgentProviderTestResult(result)}\n\n主界面接管：${formatAgentProviderActivationMessage(providerId, current, activation)}`
                : `${formatAgentProviderTestResult(result)}\n\n主界面接管：未自动切换。该测试不是本次手动输入触发，已避免旧页面状态覆盖当前 Codex 原生模型。`, "success");
        }
        catch (e) {
            showAgentProviderTestDialog("测试失败", formatAgentProviderCaughtError(e), "error");
        }
    };
    const scheduleAutoSave = (options = {}) => {
        const revision = ++qwenRevision;
        if (saveTimer)
            clearTimeout(saveTimer);
        if (savedStatus) {
            savedStatus.className = "min-h-5 text-sm text-token-text-secondary";
            savedStatus.textContent = "正在等待输入完成后自动保存。";
        }
        saveTimer = setTimeout(() => {
            saveTimer = null;
            void saveConfig()
                .then(() => {
                if (isQwen && revision !== qwenRevision) return;
                if (options.refreshModels)
                    return refreshModels({ autoTest: options.autoTest });
                if (options.autoTest)
                    return maybeAutoTest();
                return undefined;
            })
                .catch((e) => {
                if (!savedStatus)
                    return;
                savedStatus.className = "min-h-5 text-sm text-token-charts-red";
                savedStatus.textContent = firstLine(formatAgentProviderCaughtError(e));
            });
        }, 700);
    };
    const bindAutoSave = (el, event, options = {}) => {
        el.addEventListener(event, (domEvent) => {
            if (domEvent && !domEvent.isTrusted)
                return;
            markTrustedUserEdit(domEvent);
            if (isQwen && (el === baseUrlInput || el === apiKeyInput)) {
                resetQwenCatalog();
                if (el === baseUrlInput) {
                    if (qwenChatBaseUrl(qwenPreviousBase) !== qwenChatBaseUrl(baseUrlInput.value)) {
                        apiKeyInput.value = "";
                        sessionIdInput.value = "";
                    }
                    qwenPreviousBase = baseUrlInput.value;
                    if (!apiKeyInput.value) {
                        savedStatus.textContent = "请确认地址后填写对应服务的密钥。";
                        return;
                    }
                }
            }
            if (options.forcePureApi)
                autoSwitchThirdPartyModelToPureApi();
            scheduleAutoSave(options);
        });
    };
    settingsCard.appendChild(agentControlRow("启用入口", "关闭后保留配置，但测试请求会被阻止。", switchControl(enabled, async (next) => {
        enabled = next;
        if (isQwen) ++qwenRevision;
        await saveConfig({ quiet: true });
    })));
    accessModeSelect.disabled = true;
    settingsCard.appendChild(agentControlRow("认证模式", providerId === "relay"
        ? "中转站固定使用纯 API 模式，不依赖 Codex 官方登录。"
        : "第三方模型固定使用纯 API 模式，会把 API Key 写入桌面 Codex 隔离 auth.json，避免主聊天回落到原生 GPT。", accessModeSelect));
    if (providerId === "relay") {
        const relayActions = agentInlineActions([
            importRelayProfilesButton("bigpizza", "导入 BigPizzaV3"),
            importRelayProfilesButton("cc-switch", "导入 cc-switch"),
            relayImportStatus,
        ]);
        settingsCard.appendChild(agentControlRow("中转站配置", "可一键读取 BigPizzaV3、cc-switch，或用小白AI辅助获取中转站 API Key。", agentStackControl(relayXiaobaiAssist, relayActions), "start"));
        settingsCard.appendChild(agentControlRow("协议", "默认优先使用 Responses API；接口不兼容时自动回退 Chat Completions。", relayProtocolSelect));
    }
    if (isQwen) {
        modeSelect.setAttribute("aria-label", "千问调用方式");
        qwenServiceSelect.setAttribute("aria-label", "千问服务");
        baseUrlInput.setAttribute("aria-label", "千问服务地址");
        modelSelect.setAttribute("aria-label", "千问模型");
        settingsCard.appendChild(agentControlRow("调用方式", "主聊天使用千问模型。百炼智能体应用单独调用。", modeSelect));
        const service = agentControlRow("千问服务", "密钥须与所选服务及地域匹配。", qwenServiceSelect);
        qwenChatRows.push(service);
        settingsCard.appendChild(service);
        settingsCard.appendChild(agentControlRow("服务地址（Base URL）", "可填写完整业务空间地址或兼容接口地址。第三方根域名自动补全 /v1。", baseUrlInput));
    }
    settingsCard.appendChild(agentControlRow("API Key", providerId === "zhipu"
        ? "普通 API Key 和 Coding Plan Key 分开保存；切换智谱类型会自动切换对应 Key。"
        : providerId === "relay"
            ? "从中转站配置导入；也可以手动修改。"
        : "保存在本机 codex汉化增强版 配置中。", apiKeyControl));
    if (providerId === "relay") {
        settingsCard.appendChild(agentControlRow("Base URL", "中转站上游地址。", baseUrlInput));
    }
    if (providerId === "zhipu") {
        settingsCard.appendChild(agentControlRow("智谱类型", "普通 API 和 Coding Plan 使用不同 Base URL。", variantSelect));
    }
    if (providerId === "zhipu") {
        settingsCard.appendChild(agentControlRow("服务区域", "国内站、海外站或第三方；第三方可填写自己的 API 服务地址。", zhipuRegionSelect));
        settingsCard.appendChild(zhipuBaseUrlSlot);
    }
    const modelControl = agentStackControl(modelSelect, agentInlineActions([refreshModelsButton, modelStatus]));
    if (providerId === "qwen") {
        const app = agentControlRow("应用 ID", "百炼智能体应用模式必填。", appIdInput);
        const session = agentControlRow("会话 ID", "可选，用于继续同一应用会话。", sessionIdInput);
        const models = agentControlRow("千问模型", "目录由所选服务返回。刷新列表不会发送对话。", modelControl, "start");
        qwenAppRows.push(app, session);
        qwenChatRows.push(models);
        settingsCard.append(app, session, models);
        settingsCard.appendChild(agentControlRow("连接测试", "点击按钮会发送测试消息，可能产生费用。", qwenAction));
        syncQwenFields();
    }
    else {
        settingsCard.appendChild(agentControlRow("模型", "真实修改配置后会自动读取服务商返回的可用模型；打开页面不会自动请求服务商。", modelControl, "start"));
    }
    const advanced = agentDetails("高级配置", isQwen ? "系统提示词、采样和输出长度。" : providerId === "relay"
        ? "系统提示词、采样和输出长度默认折叠。"
        : "协议、Base URL、系统提示词、采样和输出长度默认折叠。");
    if (providerId !== "relay") {
        advancedProtocolRow = agentControlRow("协议", "Responses API 失败时会询问是否永久回退 Chat Completions。", relayProtocolSelect);
        if (isQwen) {
            qwenChatRows.push(advancedProtocolRow);
            settingsCard.insertBefore(advancedProtocolRow, qwenChatRows[1]);
        } else advanced.body.appendChild(advancedProtocolRow);
        syncProtocolSelectionVisibility();
    }
    if (providerId === "zhipu") {
        advanced.body.appendChild(advancedBaseUrlSlot);
        syncZhipuBaseUrlVisibility();
    }
    else if (providerId !== "relay" && !isQwen) {
        advanced.body.appendChild(agentControlRow("Base URL", agentBaseUrlDescription(providerId), baseUrlInput));
    }
    advanced.body.appendChild(agentControlRow("系统提示词", "可选；用于 Chat Completions 模式。", systemPromptInput, "start"));
    advanced.body.appendChild(agentControlRow("采样与长度", "temperature 控制发散程度；最大输出限制本次回答长度。", agentInlineControls([
        ["temperature", temperatureInput],
        ["max tokens", maxTokensInput],
    ])));
    const docsRow = actionRow("文档", "打开服务商接口文档或 API Key 页面。");
    const docsActions = docsRow.querySelector("[data-codexpp-row-actions]");
    const zhipuKeyUrl = () => providerId === "zhipu" && zhipuRegionSelect.value === "international"
        ? "https://z.ai/subscribe"
        : meta.keyUrl;
    docsActions?.appendChild(compactButton("打开文档", () => {
        void electron_1.ipcRenderer.invoke("codexpp:open-external", meta.docsUrl);
    }));
    if (meta.keyUrl) {
        docsActions?.appendChild(compactButton("申请 API Key", () => {
            void electron_1.ipcRenderer.invoke("codexpp:open-external", zhipuKeyUrl());
        }));
    }
    advanced.body.appendChild(docsRow);
    settingsCard.appendChild(advanced.outer);
    const statusRow = document.createElement("div");
    statusRow.className = "p-3";
    savedStatus = document.createElement("div");
    savedStatus.className = "min-h-5 text-sm text-token-text-secondary";
    savedStatus.textContent = config.apiKey ? "已加载本机配置，输入后会自动保存。" : "尚未填写 API Key。";
    statusRow.appendChild(savedStatus);
    settingsCard.appendChild(statusRow);
    bindAutoSave(apiKeyInput, "input", { refreshModels: true, autoTest: true });
    bindAutoSave(accessModeSelect, "change", { autoTest: true });
    bindAutoSave(baseUrlInput, "input", { refreshModels: true, autoTest: true });
    bindAutoSave(modelSelect, "change", { autoTest: true, forcePureApi: true });
    bindAutoSave(appIdInput, "input", { autoTest: true });
    bindAutoSave(sessionIdInput, "input");
    bindAutoSave(systemPromptInput, "input");
    bindAutoSave(temperatureInput, "input");
    bindAutoSave(maxTokensInput, "input");
    syncModelSelectState();
    if (providerId === "relay" && config.accessMode !== "pure-api") {
        void saveConfig({ quiet: true });
    }
    if (shouldUseModelSelect(providerId, modeSelect.value)) {
        modelStatus.textContent = config.apiKey
            ? "已加载本机模型配置；打开页面不会自动请求服务商。修改配置或点击刷新模型列表后会刷新。"
            : "填写 API Key 后会自动刷新；也可手动点击刷新模型列表。";
    }
}
function renderBenefitRelayCompactConfig(settingsCard) {
    const accountRow = rowSimple("当前账号", "正在读取 AiOpenTool 登录账号。");
    settingsCard.appendChild(accountRow);
    settingsCard.appendChild(benefitRelayQuotaRow());
    const statusRow = rowSimple("授权状态", "正在读取 AiOpenTool 福利站授权状态。");
    settingsCard.appendChild(statusRow);
    void electron_1.ipcRenderer.invoke("codexpp:get-aiopentool-benefit-relay-status")
        .then((status) => {
        const availableModels = Array.isArray(status?.availableModels)
            ? status.availableModels
                .map((item) => typeof item === "string" ? item.trim() : String(item?.id ?? "").trim())
                .filter(Boolean)
            : [];
        accountRow.replaceWith(benefitRelayAccountRow(status));
        const text = status?.ready && availableModels.length > 0
            ? `已授权，可直接使用。${status?.syncedAt ? `更新时间：${new Date(String(status.syncedAt)).toLocaleString()}` : ""}`
            : status?.ready
                ? "已授权，但后台模型目录为空；已禁止使用本地默认模型兜底。"
                : status?.loggedIn
                ? "已登录 AiOpenTool，选择福利站时会自动拉取接入信息。"
                : "尚未完成 AiOpenTool 登录授权；选择福利站时会打开授权页。";
        statusRow.replaceWith(rowSimple("授权状态", text));
    })
        .catch((e) => {
        accountRow.replaceWith(rowSimple("当前账号", `读取失败：${firstLine(formatAgentProviderCaughtError(e))}`));
        statusRow.replaceWith(rowSimple("授权状态", firstLine(formatAgentProviderCaughtError(e))));
    });
}
function renderBenefitRelayNotice(sectionsWrap, beforeElement) {
    const section = document.createElement("section");
    section.className = "flex flex-col gap-2";
    section.hidden = true;
    section.setAttribute("data-codexpp-benefit-relay-notice", "");
    section.appendChild(sectionTitle("公告信息"));
    const card = roundedCard();
    card.className += " border-amber-300/70";
    card.style.setProperty("border-color", "rgba(217, 119, 6, 0.42)", "important");
    card.style.setProperty("background", "linear-gradient(135deg, rgba(255, 251, 235, 0.98), rgba(254, 243, 199, 0.72))", "important");
    card.style.setProperty("box-shadow", "inset 0 1px 0 rgba(255, 255, 255, 0.78), 0 3px 12px rgba(180, 83, 9, 0.08)", "important");
    const content = document.createElement("div");
    content.className = "whitespace-pre-wrap break-words p-3 text-sm font-semibold leading-6 text-amber-800";
    content.style.setProperty("color", "#92400e", "important");
    content.style.setProperty("font-weight", "700", "important");
    card.appendChild(content);
    section.appendChild(card);
    if (beforeElement?.parentElement === sectionsWrap)
        sectionsWrap.insertBefore(section, beforeElement);
    else
        sectionsWrap.appendChild(section);
    function renderNotice(result) {
        const notice = typeof result?.content === "string" ? result.content.trim() : "";
        if (!result?.ok || !notice) {
            content.textContent = "";
            section.hidden = true;
            return;
        }
        renderBenefitRelayNoticeContent(content, notice);
        section.hidden = false;
    }
    void electron_1.ipcRenderer.invoke("codexpp:get-aiopentool-benefit-relay-notice-cache")
        .then(renderNotice)
        .catch(() => {
        content.textContent = "";
        section.hidden = true;
    })
        .finally(() => {
        void electron_1.ipcRenderer.invoke("codexpp:refresh-aiopentool-benefit-relay-notice")
            .then((result) => {
            if (result?.ok)
                renderNotice(result);
        })
            .catch(() => undefined);
    });
}
function renderBenefitRelayNoticeContent(content, notice) {
    content.textContent = "";
    const linkPattern = /\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>"'\u3002\uff0c\uff01\uff1f\uff1b\uff1a\u3001)\]\u007d]+)/gi;
    let cursor = 0;
    for (const match of notice.matchAll(linkPattern)) {
        const start = match.index ?? 0;
        if (start > cursor)
            content.appendChild(document.createTextNode(notice.slice(cursor, start)));
        const markdownLabel = match[1];
        const markdownURL = match[2];
        const bareURL = match[3];
        let candidate = markdownURL ?? bareURL ?? "";
        let trailingText = "";
        if (bareURL) {
            const trimmed = candidate.replace(/[.,!?;:\u3002\uff0c\uff01\uff1f\uff1b\uff1a\u3001)\]\u007d]+$/u, "");
            trailingText = candidate.slice(trimmed.length);
            candidate = trimmed;
        }
        let parsed;
        try {
            parsed = new URL(candidate);
        }
        catch {
            parsed = null;
        }
        if (!parsed || (parsed.protocol !== "https:" && parsed.protocol !== "http:") || parsed.username || parsed.password) {
            content.appendChild(document.createTextNode(match[0]));
        }
        else {
            const link = document.createElement("a");
            link.href = parsed.toString();
            link.className = "cursor-pointer rounded-md px-1 py-0.5 underline decoration-amber-500/70 underline-offset-2 transition-colors";
            link.style.setProperty("color", "#b45309", "important");
            link.style.setProperty("background-color", "rgba(245, 158, 11, 0.12)", "important");
            link.style.setProperty("font-weight", "700", "important");
            link.textContent = markdownLabel?.trim() || candidate;
            link.title = parsed.toString();
            link.addEventListener("mouseenter", () => {
                link.style.setProperty("color", "#78350f", "important");
                link.style.setProperty("background-color", "rgba(245, 158, 11, 0.22)", "important");
            });
            link.addEventListener("mouseleave", () => {
                link.style.setProperty("color", "#b45309", "important");
                link.style.setProperty("background-color", "rgba(245, 158, 11, 0.12)", "important");
            });
            link.addEventListener("click", (event) => {
                event.preventDefault();
                event.stopPropagation();
                void electron_1.ipcRenderer.invoke("codexpp:open-aiopentool-benefit-relay-notice-link", parsed.toString());
            });
            content.appendChild(link);
            if (trailingText)
                content.appendChild(document.createTextNode(trailingText));
        }
        cursor = start + match[0].length;
    }
    if (cursor < notice.length)
        content.appendChild(document.createTextNode(notice.slice(cursor)));
}
function formatBenefitRelayAccountText(status) {
    if (!status?.loggedIn)
        return "未登录 AiOpenTool。";
    const account = status?.account || {};
    const label = status?.accountLabel || account.label || account.displayName || account.username || account.email || account.id;
    return label ? String(label) : "已登录 AiOpenTool。";
}
function benefitRelayAccountRow(status) {
    const row = rowSimple("当前账号", formatBenefitRelayAccountText(status));
    const description = row.querySelector(".text-token-text-secondary");
    if (!description || !status?.loggedIn)
        return row;
    const badgeCodes = Array.isArray(status?.badges)
        ? [...new Set(status.badges.map((item) => typeof item === "string"
            ? item.trim().toLowerCase()
            : String(item?.badge_code ?? item?.code ?? "").trim().toLowerCase()).filter(Boolean))]
        : [];
    const entitlements = new Map();
    if (Array.isArray(status?.badgeEntitlements)) {
        for (const item of status.badgeEntitlements) {
            const code = String(item?.code ?? item?.badge_code ?? "").trim().toLowerCase();
            if (code)
                entitlements.set(code, item);
        }
    }
    for (const code of entitlements.keys()) {
        if (!badgeCodes.includes(code))
            badgeCodes.push(code);
    }
    if (badgeCodes.length === 0)
        return row;
    const accountText = description.textContent || "";
    description.replaceChildren();
    description.className += " flex flex-wrap items-center gap-2";
    const account = document.createElement("span");
    account.textContent = accountText;
    description.appendChild(account);
    for (const code of badgeCodes) {
        description.appendChild(benefitRelayBadge(code, entitlements.get(code), status?.entitlementSyncedAt));
    }
    return row;
}
function benefitRelayBadge(code, entitlement, syncedAt) {
    const metadata = code === "doctor"
        ? {
            label: "博士徽章",
            description: "博士徽章权益。",
            color: "#8a4b00",
            border: "rgba(217, 139, 0, 0.72)",
            background: "linear-gradient(135deg, #fff9d8 0%, #ffeaa0 48%, #ffd66b 100%)",
            glow: "rgba(245, 177, 35, 0.3)",
        }
        : code === "wealth"
            ? {
                label: "财富徽章",
                description: "财富徽章权益。",
                color: "#16633d",
                border: "rgba(38, 155, 93, 0.62)",
                background: "linear-gradient(135deg, #ecfff3 0%, #c8f5d8 52%, #9de6bb 100%)",
                glow: "rgba(47, 176, 103, 0.24)",
            }
            : {
                label: `${code} 徽章`,
                description: "AiOpenTool 账号徽章权益。",
                color: "var(--color-text-secondary, #5f6368)",
                border: "var(--color-border, rgba(127, 127, 127, 0.45))",
                background: "var(--color-background-secondary, rgba(127, 127, 127, 0.08))",
                glow: "rgba(127, 127, 127, 0.16)",
            };
    const badge = document.createElement("button");
    badge.type = "button";
    badge.className = "inline-flex items-center rounded-full text-xs";
    badge.setAttribute("aria-haspopup", "dialog");
    badge.setAttribute("aria-expanded", "false");
    Object.assign(badge.style, {
        appearance: "none",
        border: `1px solid ${metadata.border}`,
        background: metadata.background,
        color: metadata.color,
        boxShadow: `inset 0 1px 0 rgba(255,255,255,.85), 0 2px 8px ${metadata.glow}`,
        cursor: "pointer",
        fontWeight: "700",
        letterSpacing: ".01em",
        lineHeight: "1.35",
        marginLeft: "8px",
        padding: "3px 9px 3px 7px",
        transition: "transform 120ms ease, box-shadow 120ms ease, filter 120ms ease",
        verticalAlign: "middle",
    });
    const expiresAt = entitlement?.expiresAt ?? entitlement?.expires_at;
    const expiresTimestamp = expiresAt ? Date.parse(String(expiresAt)) : NaN;
    let validity = "有效期由后台实时校验";
    if (entitlement && !expiresAt) {
        validity = "长期有效";
    }
    else if (Number.isFinite(expiresTimestamp)) {
        validity = expiresTimestamp <= Date.now()
            ? `已于 ${new Date(expiresTimestamp).toLocaleString()} 过期`
            : `有效至 ${new Date(expiresTimestamp).toLocaleString()}`;
    }
    const compactValidity = Number.isFinite(expiresTimestamp) && expiresTimestamp > Date.now()
        ? ` · 至 ${new Date(expiresTimestamp).toLocaleDateString()}`
        : entitlement && !expiresAt ? " · 长期" : "";
    const highlight = document.createElement("span");
    highlight.textContent = "◆";
    Object.assign(highlight.style, {
        color: metadata.color,
        fontSize: "8px",
        marginRight: "5px",
        opacity: ".82",
        textShadow: "0 1px 0 rgba(255,255,255,.75)",
    });
    const label = document.createElement("span");
    label.textContent = `${metadata.label}${compactValidity}`;
    badge.append(highlight, label);
    const synced = syncedAt && Number.isFinite(Date.parse(String(syncedAt)))
        ? new Date(String(syncedAt)).toLocaleString()
        : "等待下次权益同步";
    badge.title = `${metadata.label}\n说明：${metadata.description}\n时效：${validity}\n权益同步：${synced}`;
    badge.setAttribute("aria-label", badge.title.replace(/\n/g, "；"));
    badge.addEventListener("mouseenter", () => {
        badge.style.transform = "translateY(-1px)";
        badge.style.filter = "saturate(1.08)";
        badge.style.boxShadow = `inset 0 1px 0 rgba(255,255,255,.9), 0 4px 12px ${metadata.glow}`;
    });
    badge.addEventListener("mouseleave", () => {
        badge.style.transform = "none";
        badge.style.filter = "none";
        badge.style.boxShadow = `inset 0 1px 0 rgba(255,255,255,.85), 0 2px 8px ${metadata.glow}`;
    });
    badge.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        showBenefitRelayBadgePopover(badge, {
            label: metadata.label,
            description: metadata.description,
            validity,
            synced,
            color: metadata.color,
            border: metadata.border,
            background: metadata.background,
            glow: metadata.glow,
        });
    });
    return badge;
}
function showBenefitRelayBadgePopover(anchor, details) {
    const existing = document.querySelector("[data-codexpp-benefit-badge-popover]");
    const wasOpen = anchor.getAttribute("aria-expanded") === "true";
    existing?.remove();
    document.querySelectorAll("[aria-expanded='true'][aria-haspopup='dialog']").forEach((item) => item.setAttribute("aria-expanded", "false"));
    if (wasOpen)
        return;
    const popover = document.createElement("div");
    popover.dataset.codexppBenefitBadgePopover = "true";
    popover.setAttribute("role", "dialog");
    popover.setAttribute("aria-label", `${details.label}详情`);
    Object.assign(popover.style, {
        position: "fixed",
        zIndex: "2147483600",
        width: "min(320px, calc(100vw - 24px))",
        padding: "14px 15px",
        border: `1px solid ${details.border}`,
        borderRadius: "14px",
        background: "var(--color-background-primary, rgba(255,255,255,.98))",
        color: "var(--color-text-primary, #202124)",
        boxShadow: `0 16px 38px rgba(35, 31, 20, .18), 0 3px 12px ${details.glow}`,
        backdropFilter: "blur(16px)",
    });
    const heading = document.createElement("div");
    Object.assign(heading.style, { display: "flex", alignItems: "center", gap: "9px", marginBottom: "10px" });
    const mark = document.createElement("span");
    mark.textContent = "◆";
    Object.assign(mark.style, {
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        width: "25px",
        height: "25px",
        border: `1px solid ${details.border}`,
        borderRadius: "999px",
        background: details.background,
        color: details.color,
        boxShadow: `0 2px 8px ${details.glow}`,
        fontSize: "10px",
    });
    const title = document.createElement("strong");
    title.textContent = details.label;
    Object.assign(title.style, { color: details.color, fontSize: "14px", letterSpacing: ".01em" });
    const active = document.createElement("span");
    active.textContent = "已生效";
    Object.assign(active.style, {
        marginLeft: "auto",
        padding: "2px 7px",
        borderRadius: "999px",
        background: "rgba(34, 160, 82, .1)",
        color: "#188348",
        fontSize: "11px",
        fontWeight: "700",
    });
    heading.append(mark, title, active);
    const description = document.createElement("div");
    description.textContent = details.description;
    Object.assign(description.style, {
        marginBottom: "11px",
        color: "var(--color-text-secondary, #5f6368)",
        fontSize: "12px",
        lineHeight: "1.6",
    });
    const info = document.createElement("div");
    Object.assign(info.style, {
        display: "grid",
        gap: "7px",
        padding: "10px 11px",
        border: "1px solid var(--color-border, rgba(127,127,127,.2))",
        borderRadius: "10px",
        background: "var(--color-background-secondary, rgba(127,127,127,.055))",
        fontSize: "12px",
        lineHeight: "1.45",
    });
    const validityRow = document.createElement("div");
    validityRow.textContent = `到期时间：${details.validity}`;
    const syncedRow = document.createElement("div");
    syncedRow.textContent = `权益同步：${details.synced}`;
    info.append(validityRow, syncedRow);
    popover.append(heading, description, info);
    document.body.appendChild(popover);
    anchor.setAttribute("aria-expanded", "true");
    const rect = anchor.getBoundingClientRect();
    const popoverRect = popover.getBoundingClientRect();
    const left = Math.max(12, Math.min(window.innerWidth - popoverRect.width - 12, rect.left));
    const fitsBelow = rect.bottom + popoverRect.height + 10 <= window.innerHeight;
    const top = fitsBelow
        ? rect.bottom + 8
        : Math.max(12, rect.top - popoverRect.height - 8);
    popover.style.left = `${left}px`;
    popover.style.top = `${top}px`;
    const close = () => {
        popover.remove();
        anchor.setAttribute("aria-expanded", "false");
        document.removeEventListener("pointerdown", onOutside, true);
        document.removeEventListener("keydown", onKeyDown, true);
    };
    const onOutside = (event) => {
        if (!popover.contains(event.target) && !anchor.contains(event.target))
            close();
    };
    const onKeyDown = (event) => {
        if (event.key === "Escape") {
            close();
            anchor.focus();
        }
    };
    setTimeout(() => document.addEventListener("pointerdown", onOutside, true), 0);
    document.addEventListener("keydown", onKeyDown, true);
}
function benefitRelayQuotaRow() {
    const row = actionRow("剩余积分", "正在读取当前积分余额。");
    const title = row.querySelector(".text-token-text-primary");
    const description = row.querySelector(".text-token-text-secondary");
    const actions = row.querySelector("[data-codexpp-row-actions]");
    if (title)
        title.className += " font-semibold";
    const refreshButton = compactButton("刷新", () => load(true));
    refreshButton.className += " text-blue-600 border-blue-200";
    const codeInput = agentTextInput("", "输入兑换码");
    codeInput.className += " max-w-40";
    const activateButton = compactButton("激活", () => redeemCode());
    const detailButton = compactButton("充值", () => {
        detailButton.disabled = true;
        void electron_1.ipcRenderer.invoke("codexpp:open-aiopentool-benefit-relay-details")
            .catch((e) => {
            if (description)
                description.textContent = `打开充值页失败：${firstLine(formatAgentProviderCaughtError(e))}`;
        })
            .finally(() => {
            detailButton.disabled = false;
        });
    });
    actions?.appendChild(codeInput);
    actions?.appendChild(activateButton);
    actions?.appendChild(detailButton);
    actions?.appendChild(refreshButton);
    function updateDescription(text, amount) {
        if (!description)
            return;
        description.replaceChildren();
        if (amount !== undefined && amount !== null) {
            const prefix = document.createElement("span");
            prefix.textContent = "当前剩余 ";
            const amountNode = document.createElement("span");
            amountNode.className = "font-semibold text-blue-600";
            amountNode.textContent = String(amount);
            const suffix = document.createElement("span");
            suffix.textContent = text;
            description.append(prefix, amountNode, suffix);
            return;
        }
        description.textContent = text;
    }
    function renderQuota(status) {
        if (!status?.ok) {
            updateDescription(`刷新失败：${firstLine(String(status?.error || "积分余额暂时不可用"))}`);
            return;
        }
        if (!status?.loggedIn) {
            updateDescription("尚未完成 AiOpenTool 登录授权；授权后可刷新积分余额。");
            return;
        }
        const wallet = status?.wallet || {};
        const available = formatAiOpenToolPoints(wallet.pointsBalance);
        const vouchers = formatAiOpenToolPoints(wallet.voucherBalance);
        if (available === null || vouchers === null) {
            updateDescription("积分余额暂时不可用，请稍后刷新。");
            return;
        }
        const refreshedAt = status?.refreshedAt ? `；刷新时间：${new Date(String(status.refreshedAt)).toLocaleString()}` : "";
        const message = status?.message ? `；${String(status.message)}` : "";
        updateDescription(` 积分；点券 ${vouchers}（用于点券商城）${refreshedAt}${message}`, available);
    }
    function load(force) {
        refreshButton.disabled = true;
        updateDescription(force ? "正在刷新积分余额。" : "正在读取当前积分余额。");
        void electron_1.ipcRenderer.invoke("codexpp:get-aiopentool-benefit-relay-quota", { force: !!force })
            .then(renderQuota)
            .catch((e) => updateDescription(`刷新失败：${firstLine(formatAgentProviderCaughtError(e))}`))
            .finally(() => {
            refreshButton.disabled = false;
            });
    }
    function redeemCode() {
        const code = codeInput.value.trim();
        if (!code) {
            updateDescription("请输入兑换码。");
            codeInput.focus();
            return;
        }
        activateButton.disabled = true;
        refreshButton.disabled = true;
        updateDescription("正在激活兑换码。");
        void electron_1.ipcRenderer.invoke("codexpp:redeem-aiopentool-benefit-relay-code", { code })
            .then((status) => {
            codeInput.value = "";
            renderQuota(status);
        })
            .catch((e) => updateDescription(`兑换失败：${firstLine(formatAgentProviderCaughtError(e))}`))
            .finally(() => {
            activateButton.disabled = false;
            refreshButton.disabled = false;
        });
    }
    codeInput.addEventListener("keydown", (event) => {
        if (event.key === "Enter") {
            event.preventDefault();
            redeemCode();
        }
    });
    load(false);
    return row;
}
function formatAgentProviderTestResult(result) {
    const lines = [result.text.trim() || "(空响应)"];
    const meta = [];
    if (result.model)
        meta.push(`model: ${result.model}`);
    if (result.sessionId)
        meta.push(`session_id: ${result.sessionId}`);
    if (result.usage)
        meta.push(`usage: ${JSON.stringify(result.usage)}`);
    if (meta.length > 0)
        lines.push("", meta.join("\n"));
    return lines.join("\n");
}
function formatAgentProviderActivationMessage(providerId, config, activation) {
    const providerLabel = agentProviderMeta(providerId).label;
    const modeLabel = config.accessMode === "pure-api" ? "纯 API 模式" : "桥接模式";
    const modelLabel = config.model?.trim() ? `，当前模型：${config.model.trim()}` : "";
    const applyHint = activation?.restartMode === "app"
        ? "需要重启桌面 Codex 后生效。"
        : "主聊天服务会短暂重载，请等待几秒后再发送消息。";
    return `${providerLabel} 已用 ${modeLabel} 接管桌面 Codex 主聊天${modelLabel}。\n${applyHint}`;
}
async function waitForAgentProviderActivationReload(providerId, config) {
    const providerLabel = agentProviderMeta(providerId).label;
    const modelLabel = config.model?.trim() ? `\n当前模型：${config.model.trim()}` : "";
    showAgentProviderTestDialog("正在重载主聊天", `${providerLabel} 已完成接入配置，正在等待桌面 Codex 主聊天服务恢复。${modelLabel}\n\n请稍候，完成前先不要发送新消息。`, "pending");
    await delay(AGENT_PROVIDER_RELOAD_WAIT_MS);
}
function formatAgentProviderCaughtError(e) {
    const raw = String(e.message ?? e);
    return raw
        .replace(/^Error invoking remote method '[^']+':\s*/i, "")
        .replace(/^Error:\s*/i, "")
        .trim() || "服务商返回了未知错误。";
}
function firstLine(text) {
    const lines = text.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
    return lines.find((line) => line.startsWith("原因：")) ?? lines[0] ?? text;
}
function isAgentProviderReadyForAutoTest(providerId, config) {
    if (!config.enabled)
        return false;
    if (providerId === "zhipu" && config.zhipuRegion === "third-party" && !isZhipuThirdPartyUrlReady(config.baseUrl))
        return false;
    if (providerId === "relay" || providerId === "qwen" || (providerId === "zhipu" && config.zhipuRegion === "third-party")
        ? !config.apiKey?.trim() : !isCompleteAgentApiKey(config.apiKey ?? ""))
        return false;
    if (!config.baseUrl?.trim())
        return false;
    if (providerId === "qwen" && config.mode === "app")
        return Boolean(config.appId?.trim());
    return Boolean(config.model?.trim());
}
function isCompleteAgentApiKey(value) {
    const key = value.trim();
    return key.length >= 24 && !/\s/.test(key);
}
function apiKeyInputWithXiaobaiAssist(input, providerId) {
    ensureXiaobaiAssistStyles();
    const wrap = document.createElement("div");
    wrap.className = "flex w-full min-w-0 items-center gap-2";
    input.classList.add("min-w-0", "flex-1");
    const button = compactButton("小白AI辅助申请", () => {
        void openXiaobaiAiToolboxForApiRegistration(providerId);
    });
    button.classList.add("shrink-0");
    button.dataset.codexppXiaobaiAssistButton = "true";
    button.title = "打开小白AI工具箱，辅助申请并注册 API Key";
    const setAttention = (active) => {
        button.classList.toggle("codexpp-xiaobai-assist-attention", active);
    };
    input.addEventListener("focus", () => setAttention(true));
    input.addEventListener("blur", () => setAttention(false));
    input.addEventListener("mouseenter", () => setAttention(true));
    input.addEventListener("mouseleave", () => {
        if (document.activeElement !== input)
            setAttention(false);
    });
    wrap.appendChild(input);
    wrap.appendChild(button);
    return wrap;
}
function relayXiaobaiAssistControl(control, getRelayImportUrl) {
    ensureXiaobaiAssistStyles();
    const wrap = document.createElement("div");
    wrap.className = "flex w-full min-w-0 items-center gap-2";
    control.classList.add("min-w-0", "flex-1");
    const button = compactButton("小白AI辅助获取", () => {
        void openXiaobaiAiToolboxForRelayImport(getRelayImportUrl());
    });
    button.classList.add("shrink-0");
    button.dataset.codexppXiaobaiAssistButton = "true";
    button.title = "打开小白AI工具箱，辅助获取中转站 API Key 并写入 codex汉化增强版";
    const setAttention = (active) => {
        button.classList.toggle("codexpp-xiaobai-assist-attention", active);
    };
    button.addEventListener("focus", () => setAttention(true));
    button.addEventListener("blur", () => setAttention(false));
    button.addEventListener("mouseenter", () => setAttention(true));
    button.addEventListener("mouseleave", () => {
        if (document.activeElement !== button)
            setAttention(false);
    });
    wrap.appendChild(control);
    wrap.appendChild(button);
    return wrap;
}
function ensureXiaobaiAssistStyles() {
    if (document.getElementById(XIAOBAI_ASSIST_STYLE_ID))
        return;
    const style = document.createElement("style");
    style.id = XIAOBAI_ASSIST_STYLE_ID;
    style.textContent = `
    [data-codexpp-xiaobai-assist-button="true"] {
      transition:
        transform 180ms ease,
        border-color 180ms ease,
        background-color 180ms ease,
        color 180ms ease,
        box-shadow 180ms ease;
      transform-origin: center;
    }
    [data-codexpp-xiaobai-assist-button="true"].codexpp-xiaobai-assist-attention {
      transform: scale(1.08);
      border-color: #2563eb;
      background-color: #2563eb;
      color: #ffffff;
      box-shadow: 0 0 0 4px rgba(37, 99, 235, 0.14);
      animation: codexpp-xiaobai-assist-pulse 1.15s ease-in-out infinite;
    }
    @keyframes codexpp-xiaobai-assist-pulse {
      0%, 100% { box-shadow: 0 0 0 4px rgba(37, 99, 235, 0.14); }
      50% { box-shadow: 0 0 0 7px rgba(37, 99, 235, 0.24); }
    }
  `;
    document.head.appendChild(style);
}
function openXiaobaiAiToolboxForApiRegistration(providerId) {
    showAgentProviderBubble("引导正在启动，请等待。", 5000);
    void electron_1.ipcRenderer.invoke("codexpp:open-xiaobai-toolbox", {
        provider: providerId,
        purpose: "api-registration",
    }).then((result) => {
        if (result && typeof result === "object" && result.ok === false) {
            showAgentProviderTestDialog("无法打开小白AI工具箱", String(result.message ?? "启动失败"), "error");
        }
    }).catch((e) => {
        showAgentProviderTestDialog("无法打开小白AI工具箱", formatAgentProviderCaughtError(e), "error");
    });
    void waitForXiaobaiApiKeyWriteback(providerId);
}
async function openXiaobaiAiToolboxForRelayImport(relayImportUrl) {
    showAgentProviderBubble("中转站引导正在启动，请等待。", 5000);
    let initialFingerprint = "";
    try {
        initialFingerprint = agentProviderWritebackFingerprint(await electron_1.ipcRenderer.invoke("codexpp:get-agent-provider-config", "relay"));
    }
    catch {
    }
    void electron_1.ipcRenderer.invoke("codexpp:open-xiaobai-toolbox", {
        purpose: "relay-import",
        relayImportUrl,
    }).then((result) => {
        if (result && typeof result === "object" && result.ok === false) {
            showAgentProviderTestDialog("无法打开小白AI工具箱", String(result.message ?? "启动失败"), "error");
        }
    }).catch((e) => {
        showAgentProviderTestDialog("无法打开小白AI工具箱", formatAgentProviderCaughtError(e), "error");
    });
    void waitForXiaobaiApiKeyWriteback("relay", initialFingerprint);
}
async function waitForXiaobaiApiKeyWriteback(providerId, initialFingerprint = "") {
    const deadline = Date.now() + 180_000;
    let lastApiKeyFingerprint = "";
    while (Date.now() < deadline) {
        await delay(2_000);
        let config;
        try {
            config = await electron_1.ipcRenderer.invoke("codexpp:get-agent-provider-config", providerId);
        }
        catch {
            continue;
        }
        if (!isCompleteAgentApiKey(config.apiKey ?? ""))
            continue;
        const fingerprint = agentProviderWritebackFingerprint(config);
        if (fingerprint === initialFingerprint)
            continue;
        if (fingerprint === lastApiKeyFingerprint)
            continue;
        lastApiKeyFingerprint = fingerprint;
        window.dispatchEvent(new CustomEvent(AGENT_PROVIDER_EXTERNAL_CONFIG_EVENT, {
            detail: { providerId, config },
        }));
        try {
            const activation = await electron_1.ipcRenderer.invoke("codexpp:activate-agent-provider", providerId, config);
            refreshComposerModelSourceLabel();
            const restartScheduled = await promptCodexRestartForModelSwitch(activation, agentProviderMeta(providerId).label);
            if (!restartScheduled && activation.restartMode !== "app")
                await waitForAgentProviderActivationReload(providerId, config);
            showAgentProviderTestDialog("小白AI写回成功", `已写入 ${agentProviderMeta(providerId).label} API Key，并已接管主界面。\n\n${formatAgentProviderActivationMessage(providerId, config, activation)}`, "success");
        }
        catch (e) {
            showAgentProviderTestDialog("小白AI已写入 Key", `API Key 已写入本机配置，但自动接管主界面失败。\n\n${formatAgentProviderCaughtError(e)}`, "error");
        }
        return;
    }
}
function agentProviderWritebackFingerprint(config) {
    const apiKey = String(config?.apiKey ?? "");
    return [
        apiKey.length,
        apiKey.slice(-8),
        config?.model ?? "",
        config?.baseUrl ?? "",
        config?.relayProtocol ?? "",
        config?.relayProfileId ?? "",
    ].join(":");
}
function relayImportStartUrl(value) {
    const raw = String(value ?? "").trim();
    if (!raw)
        return "";
    try {
        const url = new URL(/^https?:\/\//i.test(raw) ? raw : "https://" + raw);
        return `${url.protocol}//${url.host}`;
    }
    catch {
        return raw;
    }
}
function delay(ms) {
    return new Promise((resolve) => window.setTimeout(resolve, ms));
}
function showAgentProviderBubble(message, durationMs = 5000) {
    (0, xiaobai_launch_bubble_1.showXiaobaiLaunchBubble)(message, durationMs);
}
function showAgentProviderTestDialog(titleText, bodyText, tone) {
    const existing = document.querySelector("[data-codexpp-agent-test-dialog]");
    existing?.remove();
    const overlay = document.createElement("div");
    overlay.dataset.codexppAgentTestDialog = "true";
    overlay.className = "fixed inset-0 z-[9999] flex items-center justify-center bg-black/40 p-4";
    overlay.setAttribute("role", "dialog");
    overlay.setAttribute("aria-modal", "true");
    const dialog = document.createElement("div");
    dialog.className =
        "flex w-full max-w-xl flex-col gap-4 rounded-lg border border-token-border bg-token-main-surface-primary p-4 shadow-xl";
    overlay.appendChild(dialog);
    const header = document.createElement("div");
    header.className = "flex items-start justify-between gap-3";
    const titleStack = document.createElement("div");
    titleStack.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "text-base font-medium text-token-text-primary";
    title.textContent = titleText;
    const status = document.createElement("div");
    status.className = tone === "success"
        ? "text-sm text-token-charts-green"
        : tone === "error"
            ? "text-sm text-token-charts-red"
            : "text-sm text-token-text-secondary";
    status.textContent = tone === "success" ? "接入可用" : tone === "error" ? "接入不可用" : "正在验证";
    titleStack.appendChild(title);
    titleStack.appendChild(status);
    header.appendChild(titleStack);
    const close = compactButton("关闭", () => overlay.remove());
    header.appendChild(close);
    dialog.appendChild(header);
    const body = document.createElement("pre");
    body.className =
        "max-h-80 whitespace-pre-wrap overflow-auto rounded-md border border-token-border bg-token-foreground/5 p-3 text-sm leading-5 text-token-text-primary";
    body.textContent = bodyText;
    dialog.appendChild(body);
    overlay.addEventListener("click", (e) => {
        if (e.target === overlay)
            overlay.remove();
    });
    document.body.appendChild(overlay);
    close.focus();
}
function agentControlRow(titleText, description, control, align = "center") {
    const row = document.createElement("div");
    row.className = `flex ${align === "start" ? "items-start" : "items-center"} justify-between gap-4 p-3`;
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = titleText;
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = description;
    left.appendChild(title);
    left.appendChild(desc);
    const right = document.createElement("div");
    right.className = "flex w-full max-w-sm shrink-0 justify-end";
    right.appendChild(control);
    row.appendChild(left);
    row.appendChild(right);
    return row;
}
function agentDetails(title, description) {
    const outer = document.createElement("details");
    outer.className = "group";
    const summary = document.createElement("summary");
    summary.className =
        "flex cursor-pointer list-none items-center justify-between gap-4 p-3 text-sm text-token-text-primary";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const name = document.createElement("div");
    name.textContent = title;
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = description;
    left.appendChild(name);
    left.appendChild(desc);
    const marker = document.createElement("span");
    marker.className = "shrink-0 text-token-text-secondary";
    marker.textContent = "展开";
    summary.appendChild(left);
    summary.appendChild(marker);
    const body = document.createElement("div");
    body.className = "flex flex-col divide-y-[0.5px] divide-token-border border-t-[0.5px] border-token-border";
    outer.appendChild(summary);
    outer.appendChild(body);
    outer.addEventListener("toggle", () => {
        marker.textContent = outer.open ? "收起" : "展开";
    });
    return { outer, body };
}
function agentTextInput(value, placeholder, type = "text") {
    const input = document.createElement("input");
    input.type = type;
    input.value = value;
    input.placeholder = placeholder;
    input.autocomplete = "off";
    input.spellcheck = false;
    input.className =
        "h-9 w-full rounded-lg border border-token-border bg-transparent px-3 text-sm text-token-text-primary focus:outline-none";
    return input;
}
function agentNumberInput(value, placeholder, min, max, step) {
    const input = agentTextInput(String(value), placeholder, "number");
    input.min = min;
    input.max = max;
    input.step = step;
    return input;
}
function agentTextarea(value, placeholder, rows) {
    const textarea = document.createElement("textarea");
    textarea.value = value;
    textarea.placeholder = placeholder;
    textarea.rows = rows;
    textarea.spellcheck = false;
    textarea.className =
        "w-full resize-y rounded-lg border border-token-border bg-transparent px-3 py-2 text-sm leading-5 text-token-text-primary focus:outline-none";
    return textarea;
}
function agentSelect(value, options) {
    const select = document.createElement("select");
    select.className =
        "h-9 w-full rounded-lg border border-token-border bg-transparent px-2 text-sm text-token-text-primary focus:outline-none";
    setAgentSelectOptions(select, options, value);
    return select;
}
function setAgentSelectOptions(select, options, value) {
    select.textContent = "";
    for (const [optionValue, label] of options) {
        const option = document.createElement("option");
        option.value = optionValue;
        option.textContent = label;
        option.selected = value === optionValue;
        applyReadableSelectOptionTheme(option);
        select.appendChild(option);
    }
    select.value = options.some(([optionValue]) => optionValue === value) ? value : (options[0]?.[0] ?? "");
}
function agentModelSelect(selected) {
    const select = agentSelect("", []);
    select.appendChild(modelOption(selected, selected || "正在读取模型列表"));
    select.value = selected;
    return select;
}
function normalizePersistedAgentModels(models) {
    if (!Array.isArray(models))
        return [];
    const normalized = [];
    const seen = new Set();
    for (const candidate of models) {
        const item = typeof candidate === "string" ? { id: candidate } : candidate;
        const id = typeof item?.id === "string" ? item.id.trim() : "";
        if (!id || seen.has(id))
            continue;
        seen.add(id);
        normalized.push({ ...item, id });
    }
    return normalized;
}
function setAgentModelOptions(select, models, preferred, fallbacks = [], providerId, authoritativeRemoteOnly = false) {
    const current = select.value.trim();
    const selected = current || preferred.trim();
    select.textContent = "";
    const merged = new Map();
    const appendModel = (model) => {
        const item = typeof model === "string" ? { id: model } : model;
        const id = item?.id?.trim();
        if (!id || merged.has(id))
            return;
        merged.set(id, { ...item, id });
    };
    const remoteIds = new Set(models.map((model) => model.id.trim()).filter(Boolean));
    for (const model of models) appendModel(model);
    // Keep the user's saved choice separate from the server directory. A
    // cached menu is not proof that the selected ID is unavailable upstream.
    if (selected && !remoteIds.has(selected)) appendModel(selected);
    if (merged.size === 0) {
        const option = modelOption("", "暂无可选模型");
        option.disabled = true;
        select.appendChild(option);
        select.value = "";
        return;
    }
    for (const model of merged.values()) {
        const label = !remoteIds.has(model.id) ? model.id + "（已保存，发送时由服务器校验）" : model.label && model.label !== model.id
            ? `${model.label} (${model.id})`
            : model.id;
        const option = modelOption(model.id, label);
        option.title = model.ownedBy ? `${model.id} · ${model.ownedBy}` : model.id;
        select.appendChild(option);
    }
    select.value = selected || models[0]?.id || "";
}
function modelOption(value, label) {
    const option = document.createElement("option");
    option.value = value;
    option.textContent = label || value;
    applyReadableSelectOptionTheme(option);
    return option;
}
function applyReadableSelectOptionTheme(option) {
    option.style.color = "#111827";
    option.style.backgroundColor = "#ffffff";
}
function agentStackControl(primary, secondary) {
    const wrap = document.createElement("div");
    wrap.className = "flex w-full flex-col gap-2";
    wrap.appendChild(primary);
    wrap.appendChild(secondary);
    return wrap;
}
function agentInlineActions(items) {
    const wrap = document.createElement("div");
    wrap.className = "flex min-w-0 items-center gap-2";
    for (const item of items)
        wrap.appendChild(item);
    return wrap;
}
function shouldUseModelSelect(providerId, mode) {
    return providerId !== "qwen" || mode === "chat";
}
function agentDefaultModelFallbacks(providerId) {
    if (providerId === "deepseek")
        return [];
    if (providerId === "qwen")
        return [];
    if (providerId === "zhipu")
        return [];
    if (providerId === "relay")
        return [];
    return [];
}
function relayProfileOptions(profiles) {
    const items = normalizeRelayProfileList(profiles);
    if (items.length === 0)
        return [["", "尚未导入中转站配置"]];
    return items.map((profile) => [
        profile.id,
        `${profile.name || profile.id} · ${relaySourceLabel(profile.source)}`,
    ]);
}
function normalizeRelayProfileList(value) {
    return Array.isArray(value) ? value.filter((item) => item && typeof item === "object") : [];
}
function selectedRelayProfile(profiles, id) {
    const items = normalizeRelayProfileList(profiles);
    return items.find((profile) => profile.id === id) ?? items[0] ?? null;
}
function relaySourceLabel(source) {
    if (source === "cc-switch")
        return "cc-switch";
    if (source === "bigpizza")
        return "BigPizzaV3";
    return "手动";
}
function agentInlineControls(items) {
    const wrap = document.createElement("div");
    wrap.className = "grid w-full grid-cols-2 gap-2";
    for (const [label, input] of items) {
        const box = document.createElement("label");
        box.className = "flex min-w-0 flex-col gap-1 text-xs text-token-text-secondary";
        const text = document.createElement("span");
        text.textContent = label;
        box.appendChild(text);
        box.appendChild(input);
        wrap.appendChild(box);
    }
    return wrap;
}
function clampNumber(value, min, max, fallback) {
    if (!Number.isFinite(value))
        return fallback;
    return Math.min(max, Math.max(min, value));
}
function agentBaseUrlPlaceholder(providerId, mode) {
    if (providerId === "deepseek")
        return "https://api.deepseek.com";
    if (providerId === "zhipu")
        return zhipuBaseUrlForVariant("normal");
    if (providerId === "relay")
        return "https://example.com/v1";
    return mode === "chat"
        ? "https://dashscope.aliyuncs.com/compatible-mode/v1"
        : "https://dashscope.aliyuncs.com/api/v1";
}
function zhipuBaseUrlForVariant(variant, region = "domestic") {
    if (region === "third-party") return "";
    if (region === "international") {
        return variant === "coding-plan"
            ? ZHIPU_INTERNATIONAL_CODING_PLAN_BASE_URL
            : ZHIPU_INTERNATIONAL_NORMAL_BASE_URL;
    }
    return variant === "coding-plan"
        ? "https://open.bigmodel.cn/api/coding/paas/v4"
        : "https://open.bigmodel.cn/api/paas/v4";
}
function zhipuRegionSelection(value) {
    return value === "third-party" ? "third-party" : value === "international" ? "international" : "domestic";
}
function zhipuBaseUrlAfterRegionChange(current, region, variant, remembered) {
    if (region !== "third-party") return zhipuBaseUrlForVariant(variant, region);
    if (remembered) return remembered;
    const known = ["domestic", "international"].flatMap((item) => ["normal", "coding-plan"].map((type) => zhipuBaseUrlForVariant(type, item)));
    return known.includes(current.trim().replace(/\/+$/, "")) ? "" : current.trim();
}
function isZhipuThirdPartyUrlReady(value) {
    try {
        const url = new URL(value);
        return ["https:", "http:"].includes(url.protocol) && Boolean(url.hostname) && !url.username && !url.password && !url.search && !url.hash;
    }
    catch { return false; }
}
function zhipuDefaultModelForVariant(variant) {
    return variant === "coding-plan" ? ZHIPU_CODING_PLAN_MODEL : ZHIPU_NORMAL_MODEL;
}
function agentModelPreference(providerId, variantValue, current) {
    const selected = current.trim();
    const initial = providerId === "deepseek" ? DEEPSEEK_DEFAULT_MODEL
      : providerId === "zhipu" ? zhipuDefaultModelForVariant(variantValue === "coding-plan" ? "coding-plan" : "normal") : "";
    return { preferred: selected || initial, fallbacks: [] };
}
function normalizeDeepSeekModelAlias(model) { return model.trim() || DEEPSEEK_DEFAULT_MODEL; }
function fallbackAgentProviderModel(providerId, models) {
    if (providerId === "zhipu") {
        const ids = new Set(models.map((item) => item.id));
        return ZHIPU_MODEL_FALLBACK_ORDER.find((id) => ids.has(id)) ?? models[0]?.id ?? null;
    }
    return models[0]?.id ?? null;
}
function agentModelListStatusText(providerId, variantValue, models, selectedModel) {
    if (providerId === "zhipu" && variantValue === "coding-plan") {
        const ids = new Set(models.map((item) => item.id));
        if (!ids.has(ZHIPU_CODING_PLAN_MODEL)) {
            return `已加载 ${models.length} 个模型；当前 Key 未返回 ${ZHIPU_CODING_PLAN_MODEL}，已选择 ${selectedModel || "可用模型"}。`;
        }
    }
    return `已加载 ${models.length} 个模型。`;
}
function agentBaseUrlDescription(providerId) {
    if (providerId === "deepseek")
        return "默认追加 /chat/completions。";
    if (providerId === "zhipu")
        return "默认追加 /chat/completions，使用智谱 OpenAI 兼容接口。";
    if (providerId === "relay")
        return "中转站上游地址。";
    return "百炼应用模式追加 /apps/APP_ID/completion；千问模型模式追加 /chat/completions。";
}
function renderCodexPlusPlusConfig(host, config) {
    setSidebarCodexPlusPlusUpdateButton(config.updateCheck);
    const codexPlusRows = [
        pluginEnabledRow(config),
        aiOpenToolGitRepositoryRow(config),
        enhancementHotUpdateRow(config),
        codexPlusUpdateRow(config),
        quotaPreferenceRow({
            title: "高频业务日志",
            description: "默认关闭，避免图片预览、会话同步和状态轮询持续写盘；排障时可临时开启。错误、崩溃和关键状态变化始终记录。",
            enabled: config.highFrequencyBusinessDiagnostics === true,
            channel: "codexpp:set-high-frequency-business-diagnostics",
        }),
        smartSchedulingRow(config),
    ];
    if (config.updateCheck)
        codexPlusRows.push(releaseNotesRow(config.updateCheck));
    appendConfigGroup(host, "", codexPlusRows);
    void electron_1.ipcRenderer.invoke("codexpp:get-quota-reward-state")
        .then((quotaState) => {
        if (!host.isConnected)
            return;
        appendConfigGroup(host, "额度红包", [
            quotaPreferenceRow({
                title: "是否开启额度红包",
                description: "开启后可接收额度红包奖励。",
                enabled: quotaState?.randomQuotaPacketsEnabled !== false,
                channel: "codexpp:set-random-quota-packets-enabled",
            }),
        ], "quota-reward");
    })
        .catch((error) => plog("quota reward settings load failed", String(error)));
    if (config.platform === "win32") {
        appendConfigGroup(host, "移动服务", [
            remoteControlPolicyRow(config.remoteControl),
        ]);
        const officialCodexUpdateManaged = config.showOfficialCodexUpdate === true;
        appendConfigGroup(host, "Codex 主体更新", [
            officialCodexAutoUpdateRow(config, officialCodexUpdateManaged),
            officialCodexUpdateRow(config.officialCodexUpdate, config.productVersions?.codexVersion, officialCodexUpdateManaged),
        ]);
    }
}
function smartSchedulingRow(config) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    row.setAttribute("data-codexpp-smart-scheduling", "true");
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "智能调度";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = "默认开启。GPT 遇到明确限流或 429 时，服务端在 5 分钟内调度智谱继续当前会话；生图请求、安全风险、认证失败和配额错误不转发。";
    left.append(title, desc);
    const actions = document.createElement("div");
    actions.className = "flex items-center gap-2";
    const toggle = switchControl(config.smartSchedulingEnabled !== false, async (next) => {
        await electron_1.ipcRenderer.invoke("codexpp:set-smart-scheduling-enabled", next);
        refreshConfigCard(row);
    });
    const help = document.createElement("button");
    help.type = "button";
    help.className = "inline-flex items-center justify-center rounded-full border border-token-border text-xs text-token-text-secondary";
    help.setAttribute("aria-label", "查看智能调度说明");
    help.setAttribute("title", "查看智能调度说明");
    help.style.cssText = "width:20px;height:20px;line-height:18px;cursor:pointer;";
    help.textContent = "?";
    help.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        showSmartSchedulingHelp();
    });
    actions.append(toggle, help);
    row.append(left, actions);
    return row;
}
function showSmartSchedulingHelp() {
    const existing = document.querySelector("[data-codexpp-smart-scheduling-help]");
    if (existing) {
        existing.remove();
        return;
    }
    const overlay = document.createElement("div");
    overlay.setAttribute("data-codexpp-smart-scheduling-help", "true");
    overlay.setAttribute("role", "presentation");
    Object.assign(overlay.style, {
        alignItems: "center",
        background: "rgba(0, 0, 0, 0.45)",
        display: "flex",
        inset: "0",
        justifyContent: "center",
        position: "fixed",
        zIndex: "2147483646",
    });
    const dialog = document.createElement("div");
    dialog.setAttribute("role", "dialog");
    dialog.setAttribute("aria-modal", "true");
    dialog.setAttribute("aria-labelledby", "codexpp-smart-scheduling-help-title");
    Object.assign(dialog.style, {
        background: "var(--main-surface-primary, #ffffff)",
        border: "1px solid var(--border-light, rgba(0,0,0,0.12))",
        borderRadius: "12px",
        boxShadow: "0 16px 48px rgba(0,0,0,0.24)",
        color: "var(--token-text-primary, #111111)",
        maxWidth: "min(520px, calc(100vw - 32px))",
        padding: "20px",
        width: "520px",
    });
    const heading = document.createElement("h2");
    heading.id = "codexpp-smart-scheduling-help-title";
    heading.textContent = "智能调度";
    heading.style.cssText = "font-size:18px;font-weight:600;margin:0 0 12px;";
    const description = document.createElement("p");
    description.textContent = "当主模型流控或服务不稳定时，智能调度备用模型，继续当前会话，尽量保证任务稳定不中断执行。";
    description.style.cssText = "font-size:14px;line-height:1.6;margin:0 0 8px;";
    const details = document.createElement("p");
    details.textContent = "仅在明确限流或 429 等可安全切换的情况下调度；生图、安全风险、认证失败和配额错误不会转发。每次限流的调度窗口最长为 5 分钟。";
    details.style.cssText = "color:var(--token-text-secondary,#666666);font-size:13px;line-height:1.6;margin:0 0 16px;";
    const close = document.createElement("button");
    close.type = "button";
    close.textContent = "知道了";
    close.className = "rounded-md bg-token-button-primary px-3 py-2 text-sm text-token-text-primary";
    close.addEventListener("click", () => overlay.remove());
    dialog.append(heading, description, details, close);
    overlay.appendChild(dialog);
    overlay.addEventListener("click", (event) => {
        if (event.target === overlay) overlay.remove();
    });
    document.body.appendChild(overlay);
    close.focus?.();
}
function grokToolBridgeRow(status) {
    return modelToolBridgeRow(status, "grok");
}
function modelToolBridgeRow(status, family) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = `${family === "glm" ? "智谱 GLM" : family === "deepseek" ? "DeepSeek" : family === "claude" ? "Claude" : family === "gemini" ? "Gemini" : "Grok"} 模型工具链适配`;
    const description = document.createElement("div");
    description.className = "text-token-text-secondary min-w-0 text-sm";
    description.setAttribute("role", "status");
    let loading = status === undefined;
    let saving = false;
    const render = (s) => {
        description.style.color = s?.error ? "#dc2626" : "";
        description.textContent = s?.error ? "工具适配加载失败：" + s.error
            : loading ? "正在读取工具链设置…"
            : s?.enabled !== false ? (s?.moduleLoaded === true
                ? "已开启；模型发起工具调用时，由客户端执行。"
                : "已开启；下次请求时自动加载工具适配。")
            : "已关闭；继续使用原有模型链路。";
    };
    let current = status ?? { enabled: true };
    const actions = document.createElement("div");
    const mount = () => {
        const toggle = switchControl(current?.enabled !== false, async (enabled) => {
            saving = true;
            mount();
            description.style.color = "";
            description.textContent = "正在保存工具链设置…";
            try { current = await electron_1.ipcRenderer.invoke(`codexpp:set-${family}-tool-bridge-enabled`, enabled); }
            catch (error) { current = { ...current, error: firstLine(formatAgentProviderCaughtError(error)) }; }
            finally { saving = false; render(current); mount(); }
        }, true);
        toggle.disabled = loading || saving;
        toggle.setAttribute("aria-label", title.textContent);
        actions.replaceChildren(toggle);
    };
    render(current); mount();
    left.append(title, description);
    row.append(left, actions);
    if (loading) {
        void electron_1.ipcRenderer.invoke(`codexpp:get-${family}-tool-bridge-status`)
            .then(value => { current = value; })
            .catch(error => { current = { ...current, error: firstLine(formatAgentProviderCaughtError(error)) }; })
            .finally(() => { loading = false; render(current); mount(); });
    }
    return row;
}
function aiOpenToolGitRepositoryRow(config) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "是否启用 AiOpenTool→Git 仓库服务";
    const description = document.createElement("div");
    description.className = "text-token-text-secondary min-w-0 text-sm";
    const gitExternalUrl = "https://git.example.invalid";
    const renderGitDescription = (prefix = "此仓库为新人准备的版本管理存储服务，所有项目源码只有自己拥有管理权限。如果对项目隐私有更高的要求，请选择自建仓库。不要选择此仓库。此项启动以后会自动调用当前aiopentool登录态，免登录使用git仓库。仓库的外部浏览地址为 ") => {
        description.replaceChildren(document.createTextNode(prefix));
        const link = document.createElement("a");
        link.href = gitExternalUrl;
        link.textContent = gitExternalUrl;
        link.target = "_blank";
        link.rel = "noreferrer";
        link.className = "text-token-text-link-foreground hover:underline";
        link.addEventListener("click", (event) => {
            event.preventDefault();
            event.stopPropagation();
            void electron_1.ipcRenderer.invoke("codexpp:open-external", gitExternalUrl);
        });
        description.appendChild(link);
    };
    renderGitDescription();
    left.append(title, description);
    row.appendChild(left);
    const toggle = switchControl(config.aiOpenToolGitRepositoryEnabled === true, async (enabled) => {
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:set-aiopentool-git-repository", enabled);
            renderGitDescription(enabled
                ? `已绑定 Git credential helper：${result.gitPath}。当前 AiOpenTool 登录态将用于 ${gitExternalUrl}。`
                : "AiOpenTool Git 仓库服务已关闭。\n");
        }
        catch (error) {
            description.textContent = `保存失败：${firstLine(formatAgentProviderCaughtError(error))}`;
        }
        finally {
            refreshConfigCard(row);
        }
    }, true);
    toggle.setAttribute("aria-label", "是否启用 AiOpenTool→Git 仓库服务");
    row.appendChild(toggle);
    return row;
}
function quotaPreferenceRow(options) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = options.title;
    const description = document.createElement("div");
    description.className = "text-token-text-secondary min-w-0 text-sm";
    description.textContent = options.description;
    left.append(title, description);
    row.appendChild(left);
    const toggle = switchControl(options.enabled === true, async (enabled) => {
        try {
            await electron_1.ipcRenderer.invoke(options.channel, enabled);
        }
        catch (error) {
            description.textContent = `保存失败：${firstLine(formatAgentProviderCaughtError(error))}`;
        }
        finally {
            refreshConfigCard(row);
        }
    }, true);
    toggle.setAttribute("aria-label", options.title);
    row.appendChild(toggle);
    return row;
}
function remoteControlPolicyRow(status) {
    const policy = status?.policy || {
        enabled: false,
        revision: "1",
        auditState: "unavailable",
    };
    const reasonText = {
        answer_user_unavailable: "请先登录 AiOpenTool 账号。",
        terminal_registration_unavailable: "终端尚未完成注册，移动控制保持关闭。",
        host_identity_unavailable: "移动 Host 身份尚未初始化，移动控制保持关闭。",
        managed_host_unavailable: "受管移动 Host 与精确指纹验收尚未交付，移动控制保持关闭。",
        policy_state_unavailable: "本机策略或审计不可用，已自动失败关闭。",
    };
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    row.dataset.codexppRemoteControlPolicyRow = "true";
    row.dataset.codexppRemoteControlPolicySignature = remoteControlPolicySignature(status);
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "允许移动控制";
    const description = document.createElement("div");
    description.className = "text-token-text-secondary min-w-0 text-sm";
    description.textContent = status?.available === true
        ? `${policy.enabled === true ? "已授权" : "未授权"}；策略版本 ${policy.revision}。${remoteControlPolicyExecutionText(status, policy)}开关变化会轮换 Host 与三条本机 Pipe，现有桌面任务不会被中断。`
        : reasonText[status?.reason] || "移动控制当前不可用，已保持关闭。";
    if (status?.editable === true && status?.available !== true) {
        description.textContent = "本机策略审计待修复；点击开关将先修复策略状态，再应用移动控制设置。";
    }
    left.append(title, description);
    row.appendChild(left);
    const toggle = switchControl(policy.enabled === true, async (enabled) => {
        try {
            await electron_1.ipcRenderer.invoke("codexpp:set-remote-control-policy", {
                commandId: globalThis.crypto.randomUUID(),
                enabled,
                expectedRevision: String(policy.revision),
            });
        }
        catch (error) {
            description.textContent = `切换失败：${firstLine(formatAgentProviderCaughtError(error))}`;
        }
        finally {
            refreshConfigCard(row);
        }
    }, true);
    // The policy audit may be unavailable precisely because it still needs
    // the repair performed by the mutation path. Keep the switch clickable
    // whenever the authenticated terminal scope itself is editable.
    toggle.disabled = status?.editable !== true;
    toggle.setAttribute("aria-label", "允许移动控制");
    toggle.title = status?.editable === true
        ? "仅授权独立移动 Host；通讯层不会处理远控业务"
        : description.textContent;
    row.appendChild(toggle);
    return row;
}
function remoteControlPolicyExecutionText(status, policy) {
    if (policy.enabled !== true)
        return "";
    const errorCode = typeof status?.executionErrorCode === "string" && status.executionErrorCode
        ? `（${status.executionErrorCode}）`
        : "";
    if (status?.executionPhase === "running")
        return "移动 Host 已就绪。";
    if (status?.executionPhase === "starting" || status?.executionPhase === "pending")
        return "授权已保存，移动 Host 正在启动。";
    if (status?.executionPhase === "repair_required")
        return `授权已保存，移动 Host 正在等待修复并会自动重试${errorCode}。`;
    if (status?.executionPhase === "failed")
        return `授权已保存，但移动 Host 启动失败${errorCode}；策略不会因此被关闭。`;
    return "授权已保存，移动 Host 状态待确认。";
}
function remoteControlPolicySignature(status) {
    return JSON.stringify({
        available: status?.available === true,
        editable: status?.editable === true,
        reason: String(status?.reason || ""),
        enabled: status?.policy?.enabled === true,
        revision: String(status?.policy?.revision || ""),
        auditState: String(status?.policy?.auditState || ""),
        executionPhase: String(status?.executionPhase || ""),
        executionErrorCode: String(status?.executionErrorCode || ""),
    });
}
function appendConfigGroup(host, title, rows, key) {
    const section = document.createElement("section");
    section.className = "flex flex-col gap-2";
    if (key)
        section.dataset.codexppConfigGroup = key;
    if (title)
        section.appendChild(sectionTitle(title));
    const card = roundedCard();
    for (const row of rows)
        card.appendChild(row);
    section.appendChild(card);
    if (key) {
        const existing = Array.from(host.querySelectorAll("section")).find((candidate) => candidate.dataset.codexppConfigGroup === key);
        if (existing) {
            existing.replaceWith(section);
            return;
        }
    }
    host.appendChild(section);
}
function pluginEnabledRow(config) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "插件总开关";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = "控制增强功能、第三方模型桥、插件和后台修复；不会改动下方独立的增强版热更新开关。";
    left.appendChild(title);
    left.appendChild(desc);
    row.appendChild(left);
    row.appendChild(switchControl(config.enabled, async (next) => {
        await electron_1.ipcRenderer.invoke("codexpp:set-plugin-enabled", next);
        refreshConfigCard(row);
    }));
    return row;
}
function enhancementHotUpdateRow(config) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "Codex汉化增强版热更新";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = "只控制增强版自身的自动热更新；后台仅记录此设备状态，不会反向改变本机开关。";
    left.append(title, desc);
    row.appendChild(left);
    row.appendChild(switchControl(config.autoUpdate !== false, async (next) => {
        await electron_1.ipcRenderer.invoke("codexpp:set-auto-update", next);
        refreshConfigCard(row);
    }));
    return row;
}
function updateChannelRow(config) {
    const row = actionRow("发布通道", updateChannelSummary(config));
    const action = row.querySelector("[data-codexpp-row-actions]");
    const select = document.createElement("select");
    select.className =
        "h-8 rounded-lg border border-token-border bg-transparent px-2 text-sm text-token-text-primary focus:outline-none";
    for (const [value, label] of [
        ["stable", "稳定版"],
        ["prerelease", "预发布版"],
        ["custom", "自定义"],
    ]) {
        const option = document.createElement("option");
        option.value = value;
        option.textContent = label;
        option.selected = config.updateChannel === value;
        applyReadableSelectOptionTheme(option);
        select.appendChild(option);
    }
    select.addEventListener("change", () => {
        void electron_1.ipcRenderer
            .invoke("codexpp:set-update-config", { updateChannel: select.value })
            .then(() => refreshConfigCard(row))
            .catch((e) => plog("set update channel failed", String(e)));
    });
    action?.appendChild(select);
    if (config.updateChannel === "custom") {
        action?.appendChild(compactButton("编辑", () => {
            const repo = window.prompt("GitHub 仓库", config.updateRepo || defaultCodexPlusPlusReleaseRepo());
            if (repo === null)
                return;
            const ref = window.prompt("Git 引用", config.updateRef || "main");
            if (ref === null)
                return;
            void electron_1.ipcRenderer
                .invoke("codexpp:set-update-config", {
                updateChannel: "custom",
                updateRepo: repo,
                updateRef: ref,
            })
                .then(() => refreshConfigCard(row))
                .catch((e) => plog("set custom update source failed", String(e)));
        }));
    }
    return row;
}
function installationSourceRow(source) {
    return rowSimple("安装来源", localizeInstallationSource(source));
}
function dataHomeRow(config) {
    const dataHome = config.dataHome || {};
    const currentRoot = dataHome.currentRoot || "";
    const defaultRoot = dataHome.defaultRoot || "";
    const relocated = dataHome.relocated === true;
    const row = actionRow("数据目录", `${relocated ? "已迁移" : "默认位置"}：${currentRoot || "未知"}。会话、插件缓存、Skills 和增强版运行数据都会写入这里。`);
    const action = row.querySelector("[data-codexpp-row-actions]");
    const status = document.createElement("div");
    status.className = "min-w-0 text-xs text-token-text-secondary";
    status.textContent = defaultRoot ? `默认锚点：${defaultRoot}` : "";
    row.firstElementChild?.appendChild(status);
    const choose = compactButton("迁移到其他磁盘", async () => {
        choose.disabled = true;
        status.className = "min-w-0 text-xs text-token-text-secondary";
        status.textContent = "请选择新的数据目录。";
        try {
            const selected = await electron_1.ipcRenderer.invoke("codexpp:choose-data-home-directory");
            if (!selected?.ok || !selected.path) {
                status.textContent = defaultRoot ? `默认锚点：${defaultRoot}` : "";
                return;
            }
            if (!window.confirm(`将 codex汉化增强版 数据目录迁移到：\n${selected.path}\n\n迁移会复制会话、插件缓存、Skills 和运行数据。完成后需要重启 Codex 才会生效。是否继续？`)) {
                status.textContent = defaultRoot ? `默认锚点：${defaultRoot}` : "";
                return;
            }
            status.textContent = "正在迁移数据目录，数据较大时需要一些时间，请不要关闭 Codex。";
            const result = await electron_1.ipcRenderer.invoke("codexpp:move-data-home", { target: selected.path });
            status.className = "min-w-0 text-xs text-token-charts-green";
            status.textContent = "迁移完成。重启 Codex 后会使用新的数据目录。";
            const output = String(result?.output || "").trim();
            if (output)
                plog("move data home completed", output);
            if (window.confirm("数据目录迁移完成。是否现在重启 Codex？")) {
                await electron_1.ipcRenderer.invoke("codexpp:restart-codex-after-home-import").catch(() => undefined);
            }
        }
        catch (e) {
            status.className = "min-w-0 text-xs text-token-charts-red";
            status.textContent = firstLine(String(e?.message || e || "迁移失败"));
        }
        finally {
            choose.disabled = false;
        }
    });
    action?.appendChild(choose);
    return row;
}
function xiaobaiToolboxConfigRow(config) {
    const row = document.createElement("div");
    row.className = "flex flex-col gap-3 p-3";
    const header = document.createElement("div");
    header.className = "flex min-w-0 items-start justify-between gap-4";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "小白AI工具箱";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = "配置 API Key 引导工具箱的启动路径；未运行时会按这里启动并带上模型引导参数。";
    left.appendChild(title);
    left.appendChild(desc);
    header.appendChild(left);
    row.appendChild(header);
    const fields = document.createElement("div");
    fields.className = "grid w-full grid-cols-1 gap-2";
    const isMac = config.platform === "darwin";
    const defaultPath = isMac ? "/Applications/XiaoBaiAIToolbox.app" : "";
    const defaultExecutable = isMac ? "XiaoBaiAIToolbox.app" : "XiaoBaiAIToolbox.exe";
    const pathInput = agentTextInput(config.xiaobaiToolbox?.path ?? defaultPath, defaultPath);
    const executableInput = agentTextInput(config.xiaobaiToolbox?.executable ?? defaultExecutable, defaultExecutable);
    const argsInput = agentTextInput((config.xiaobaiToolbox?.args ?? []).join(" "), "");
    fields.appendChild(labeledInlineInput("路径", pathInput));
    fields.appendChild(labeledInlineInput("可执行文件", executableInput));
    fields.appendChild(labeledInlineInput("默认参数", argsInput));
    row.appendChild(fields);
    const actions = document.createElement("div");
    actions.className = "flex min-w-0 items-center gap-2";
    const status = document.createElement("div");
    status.className = "min-w-0 flex-1 text-sm text-token-text-secondary";
    status.textContent = "启动时会追加：-model-provider 服务商 -auto-start-delay-ms 4000。";
    actions.appendChild(status);
    actions.appendChild(compactButton("保存", () => {
        status.className = "min-w-0 flex-1 text-sm text-token-text-secondary";
        status.textContent = "正在保存小白AI工具箱配置。";
        void electron_1.ipcRenderer.invoke("codexpp:set-xiaobai-toolbox-config", {
            path: pathInput.value.trim(),
            executable: executableInput.value.trim(),
            args: splitCommandArgs(argsInput.value),
        }).then(() => {
            status.className = "min-w-0 flex-1 text-sm text-token-charts-green";
            status.textContent = "已保存。";
        }).catch((e) => {
            status.className = "min-w-0 flex-1 text-sm text-token-charts-red";
            status.textContent = firstLine(formatAgentProviderCaughtError(e));
        });
    }));
    actions.appendChild(compactButton("测试启动", () => {
        status.className = "min-w-0 flex-1 text-sm text-token-text-secondary";
        status.textContent = "正在按当前配置启动小白AI工具箱。";
        void electron_1.ipcRenderer.invoke("codexpp:set-xiaobai-toolbox-config", {
            path: pathInput.value.trim(),
            executable: executableInput.value.trim(),
            args: splitCommandArgs(argsInput.value),
        }).then(() => electron_1.ipcRenderer.invoke("codexpp:open-xiaobai-toolbox", {
            provider: "deepseek",
            purpose: "api-registration",
        })).then(() => {
            status.className = "min-w-0 flex-1 text-sm text-token-charts-green";
            status.textContent = "已发送启动请求。";
        }).catch((e) => {
            status.className = "min-w-0 flex-1 text-sm text-token-charts-red";
            status.textContent = firstLine(formatAgentProviderCaughtError(e));
        });
    }));
    row.appendChild(actions);
    return row;
}
function labeledInlineInput(label, input) {
    const wrap = document.createElement("label");
    wrap.className = "grid min-w-0 grid-cols-[88px_minmax(0,1fr)] items-center gap-2 text-sm text-token-text-secondary";
    const text = document.createElement("span");
    text.textContent = label;
    wrap.appendChild(text);
    wrap.appendChild(input);
    return wrap;
}
function splitCommandArgs(value) {
    return value.split(/\s+/).map((item) => item.trim()).filter(Boolean);
}
function codexHomeImportRow(options = {}) {
    const row = document.createElement("div");
    row.className = "flex flex-col gap-3 p-3";
    const header = document.createElement("div");
    header.className = "flex min-w-0 items-start justify-between gap-4";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "导入原 Codex 数据";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = "把原 Codex 的历史会话导入增强版隔离历史库；Skills 和内置插件缓存会同步到增强版可用目录。不会修改原 Codex 目录、登录信息或模型配置。";
    left.appendChild(title);
    left.appendChild(desc);
    const stepPills = document.createElement("div");
    stepPills.className = "mt-1 flex flex-wrap gap-1 text-[11px] text-token-text-secondary";
    ["扫描", "确认", "备份", "导入", "完成"].forEach((step, index) => {
        const pill = document.createElement("span");
        pill.className = "rounded-full border border-token-border px-2 py-0.5 bg-token-foreground/5";
        pill.textContent = `${index + 1}. ${step}`;
        stepPills.appendChild(pill);
    });
    left.appendChild(stepPills);
    header.appendChild(left);
    row.appendChild(header);
    const sourceInput = agentTextInput("", "留空自动发现；或填写原 Codex 数据目录");
    row.appendChild(labeledInlineInput("源目录", sourceInput));
    const includeWrap = document.createElement("div");
    includeWrap.className = "flex flex-col gap-2 rounded-md border border-token-border bg-token-foreground/5 p-2";
    const includeTitle = document.createElement("div");
    includeTitle.className = "text-xs font-medium text-token-text-primary";
    includeTitle.textContent = "导入内容";
    includeWrap.appendChild(includeTitle);
    const includeGrid = document.createElement("div");
    includeGrid.className = "grid gap-2 text-xs text-token-text-secondary sm:grid-cols-2";
    const includeChecks = {};
    [
        ["sessions", "历史会话"],
        ["archivedSessions", "归档会话"],
        ["attachments", "附件"],
        ["generatedImages", "生成图片"],
        ["memories", "记忆文件"],
        ["skills", "Skills"],
        ["pluginCache", "内置插件缓存"],
        ["sessionIndex", "会话索引文件"],
    ].forEach(([key, label]) => {
        const item = document.createElement("label");
        item.className = "flex cursor-pointer select-none items-center gap-2";
        const input = document.createElement("input");
        input.type = "checkbox";
        input.checked = true;
        input.addEventListener("change", () => {
            if (lastScan) {
                void scan();
            }
        });
        includeChecks[key] = input;
        const text = document.createElement("span");
        text.textContent = label;
        item.appendChild(input);
        item.appendChild(text);
        includeGrid.appendChild(item);
    });
    includeWrap.appendChild(includeGrid);
    row.appendChild(includeWrap);
    const status = document.createElement("div");
    status.className = "min-h-5 text-sm text-token-text-secondary";
    status.textContent = "等待自动扫描，扫描完成后可直接导入。";
    row.appendChild(status);
    const detail = document.createElement("div");
    detail.className = "whitespace-pre-wrap rounded-md border border-token-border bg-token-foreground/5 p-2 text-xs text-token-text-secondary";
    detail.textContent = [
        "尚未扫描原 Codex 数据目录。",
        "",
        "说明：",
        "· 安装后不会自动扫描或导入历史数据。",
        "· 打开此窗口会自动查找官方 Codex 数据目录。",
        "· 点击“浏览目录”可手动选择原 Codex 数据目录。",
        "· 只有点击“开始导入”后，才会复制会话/Skills/插件缓存。",
    ].join("\n");
    row.appendChild(detail);
    const resultCards = document.createElement("div");
    resultCards.className = "grid gap-2 sm:grid-cols-3";
    resultCards.style.display = "none";
    row.appendChild(resultCards);
    const progressWrap = document.createElement("div");
    progressWrap.className = "flex flex-col gap-1";
    progressWrap.style.display = "none";
    const progressTrack = document.createElement("div");
    progressTrack.className = "h-2 overflow-hidden rounded-full bg-token-foreground/10";
    const progressBar = document.createElement("div");
    progressBar.className = "h-full rounded-full bg-token-main-surface-primary transition-all";
    progressBar.style.width = "0%";
    progressTrack.appendChild(progressBar);
    const progressText = document.createElement("div");
    progressText.className = "text-xs text-token-text-secondary";
    progressText.textContent = "等待导入。";
    progressWrap.appendChild(progressTrack);
    progressWrap.appendChild(progressText);
    row.appendChild(progressWrap);
    const actions = document.createElement("div");
    actions.className = "flex min-w-0 flex-wrap items-center gap-2";
    let lastScan = null;
    let lastScanSourceValue = "";
    let sourceConfirmedForImport = "";
    let pollingTimer = 0;
    let sourceChoiceDialogOpen = false;
    const chooseButton = compactButton("浏览目录", () => {
        void chooseSourceDirectory();
    });
    const importButton = compactButton("开始导入", () => {
        void runImport();
    });
    importButton.className =
        "user-select-none no-drag cursor-pointer pointer-events-auto inline-flex min-h-10 min-w-[96px] items-center justify-center whitespace-nowrap rounded-xl border border-transparent bg-token-text-primary px-4 py-0 text-sm font-semibold text-token-main-surface-primary shadow-sm transition enabled:hover:opacity-90 enabled:active:scale-[0.99] disabled:cursor-not-allowed disabled:opacity-40";
    importButton.disabled = true;
    Object.assign(importButton.style, {
        cursor: "not-allowed",
        pointerEvents: "auto",
    });
    let lastImportState = null;
    const importStateDetailButton = compactButton("查看上次导入详情", () => {
        if (!lastImportState) {
            window.alert("还没有上次导入记录。");
            return;
        }
        void showCodexHomeImportChoiceDialog({
            title: codexHomeImportStateDialogTitle(lastImportState),
            message: "这是上次导入任务留下的记录；打开配置页不会自动继续导入，也不会自动复制文件。",
            detail: renderCodexHomeImportStateDetail(lastImportState),
            buttons: [{ id: "ok", text: "知道了", primary: true }],
        });
    });
    importStateDetailButton.style.display = "none";
    const openBackupButton = compactButton("打开备份目录", () => {
        const backupDir = getCurrentImportBackupDir();
        if (!backupDir) {
            window.alert("还没有可打开的导入备份目录。");
            return;
        }
        void electron_1.ipcRenderer.invoke("codexpp:open-codex-home-import-backup", { backupDir }).then((response) => {
            if (!response?.ok) {
                window.alert(response?.error || "打开备份目录失败。");
            }
        });
    });
    openBackupButton.style.display = "none";
    const restoreBackupButton = compactButton("恢复导入前数据", () => {
        void restoreImportBackup();
    });
    restoreBackupButton.style.display = "none";
    actions.appendChild(chooseButton);
    actions.appendChild(importStateDetailButton);
    actions.appendChild(importButton);
    actions.appendChild(openBackupButton);
    actions.appendChild(restoreBackupButton);
    row.appendChild(actions);
    function currentImportInclude() {
        return Object.fromEntries(Object.entries(includeChecks).map(([key, input]) => [key, input.checked]));
    }
    function getCurrentImportBackupDir() {
        const stateBackup = detail.getAttribute("data-import-backup-dir") || "";
        return stateBackup.trim();
    }
    function setCurrentImportBackupDir(backupDir) {
        const value = typeof backupDir === "string" ? backupDir.trim() : "";
        if (value) {
            detail.setAttribute("data-import-backup-dir", value);
            openBackupButton.style.display = "";
            openBackupButton.disabled = false;
            restoreBackupButton.style.display = "";
            restoreBackupButton.disabled = false;
        }
        else {
            detail.removeAttribute("data-import-backup-dir");
            openBackupButton.style.display = "none";
            openBackupButton.disabled = true;
            restoreBackupButton.style.display = "none";
            restoreBackupButton.disabled = true;
        }
    }
    function setImportRunning(running) {
        chooseButton.disabled = running;
        importStateDetailButton.disabled = running || !lastImportState;
        importButton.disabled = running || !lastScan?.valid;
        importButton.style.cursor = importButton.disabled ? "not-allowed" : "pointer";
        openBackupButton.disabled = running || !getCurrentImportBackupDir();
        restoreBackupButton.disabled = running || !getCurrentImportBackupDir();
        sourceInput.disabled = running;
        Object.values(includeChecks).forEach((input) => {
            input.disabled = running;
        });
    }
    async function chooseSourceDirectory() {
        try {
            const response = await electron_1.ipcRenderer.invoke("codexpp:choose-codex-home-import-source", {
                current: sourceInput.value.trim() || lastScan?.sourceHome || "",
            });
            if (!response?.ok || !response.path)
                return;
            sourceInput.value = String(response.path);
            sourceConfirmedForImport = sourceInput.value.trim();
            void scan();
        }
        catch {
            const next = window.prompt("请输入原 Codex 数据目录。留空则自动发现。", sourceInput.value.trim() || lastScan?.sourceHome || "");
            if (next === null)
                return;
            sourceInput.value = next.trim();
            sourceConfirmedForImport = sourceInput.value.trim();
            void scan();
        }
    }
    async function scan() {
        const activeState = await getImportState();
        if (activeState?.status === "running") {
            renderCodexHomeImportState(activeState);
            startImportPolling();
            return null;
        }
        lastScanSourceValue = sourceInput.value.trim();
        if (sourceConfirmedForImport && sourceConfirmedForImport !== lastScanSourceValue) {
            sourceConfirmedForImport = "";
        }
        status.className = "min-h-5 text-sm text-token-text-secondary";
        status.textContent = "正在扫描原 Codex 数据目录。";
        detail.textContent = "扫描中…";
        resultCards.style.display = "none";
        importButton.disabled = true;
        try {
            lastScan = await electron_1.ipcRenderer.invoke("codexpp:scan-codex-home-import", {
                sourceHome: lastScanSourceValue,
                include: currentImportInclude(),
            });
            const candidates = validCodexHomeImportCandidates(lastScan);
            const hasMultipleSources = !lastScanSourceValue && candidates.length > 1;
            if (hasMultipleSources) {
                status.className = "min-h-5 text-sm text-token-text-secondary";
                status.textContent = "检测到多个可导入来源，点击“开始导入”后再选择目录。";
                detail.textContent = `检测到 ${candidates.length} 个可导入来源。候选目录会在点击“开始导入”后弹出；不会在当前页面底层显示。`;
                importButton.disabled = false;
                importButton.style.cursor = "pointer";
                return lastScan;
            }
            renderCodexHomeImportScan(detail, lastScan);
            if (lastScan?.valid) {
                status.className = "min-h-5 text-sm text-token-charts-green";
                status.textContent = "扫描完成，可按需导入。";
                importButton.disabled = false;
                importButton.style.cursor = "pointer";
            }
            else {
                status.className = "min-h-5 text-sm text-token-charts-red";
                status.textContent = lastScan?.disabledReason || "没有发现可导入的数据。";
                importButton.style.cursor = "not-allowed";
            }
            return lastScan;
        }
        catch (e) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(formatAgentProviderCaughtError(e));
            detail.textContent = "扫描失败。";
            return null;
        }
    }
    async function ensureFreshScan() {
        if (!lastScan || lastScanSourceValue !== sourceInput.value.trim()) {
            return await scan();
        }
        return lastScan;
    }
    async function chooseDiscoveredSource(scanResult) {
        const candidates = validCodexHomeImportCandidates(scanResult);
        if (candidates.length < 1 || sourceChoiceDialogOpen)
            return null;
        sourceChoiceDialogOpen = true;
        try {
            return await showCodexHomeImportSourcePickerDialog({
                title: "选择要导入的 Codex 数据目录",
                message: candidates.length > 1
                    ? "检测到多个可导入来源。请选择真正要导入的目录，然后点击“确定”。"
                    : "请确认要导入的原 Codex 数据目录，然后点击“确定”。",
                candidates,
                currentPath: sourceInput.value.trim() || scanResult?.sourceHome || "",
            });
        }
        finally {
            sourceChoiceDialogOpen = false;
        }
    }
    async function runImport() {
        let scanResult = await ensureFreshScan();
        if (!scanResult?.valid || !scanResult.sourceHome) {
            window.alert(scanResult?.disabledReason || "没有可导入的 Codex 数据目录。");
            return;
        }
        const autoDiscovered = !sourceInput.value.trim();
        const discoveredCandidates = validCodexHomeImportCandidates(scanResult);
        const importInclude = currentImportInclude();
        let sourceHome = sourceInput.value.trim() || scanResult.sourceHome;
        const closedImportManager = closeCodexHomeImportManagerDialog();
        if (autoDiscovered && discoveredCandidates.length > 1 && sourceConfirmedForImport !== scanResult.sourceHome) {
            const selectedPath = await chooseDiscoveredSource(scanResult);
            if (!selectedPath)
                return;
            sourceHome = selectedPath;
            if (document.body.contains(row))
                sourceInput.value = selectedPath;
            sourceConfirmedForImport = selectedPath;
        }
        else if (autoDiscovered && discoveredCandidates.length === 1 && discoveredCandidates[0]?.path) {
            sourceHome = String(discoveredCandidates[0].path);
            sourceConfirmedForImport = sourceHome;
            if (document.body.contains(row))
                sourceInput.value = sourceHome;
        }
        else if (!sourceHome) {
            window.alert("没有可导入的 Codex 数据目录。");
            return;
        }
        if (document.body.contains(row)) {
            status.className = "min-h-5 text-sm text-token-text-secondary";
            status.textContent = "正在打开外部导入进度窗口；导入会后台继续，不会关闭或重启 Codex。";
            setImportRunning(true);
        }
        try {
            const response = await electron_1.ipcRenderer.invoke("codexpp:start-codex-home-import", {
                sourceHome,
                include: importInclude,
            });
            if (response?.ok === false && response?.needsInstaller) {
                if (document.body.contains(row)) {
                    setImportRunning(false);
                    status.className = "min-h-5 text-sm text-token-charts-red";
                    status.textContent = response.error || "当前后台服务版本过旧，请安装最新版后再导入。";
                }
                const runtimeStatus = response.runtimeStatus || {};
                const openDownload = await showCodexHomeImportDialog({
                    title: "需要安装最新版",
                    message: "当前 watcher/service-host 版本过旧，不能安全执行离线导入。",
                    detail: [
                        `当前版本：${runtimeStatus.serviceHostVersion || "无法识别"}`,
                        `要求版本：${runtimeStatus.requiredVersion || "最新版"}`,
                        "",
                        "请到官网下载最新版 Codex汉化增强版安装包，覆盖安装后再回来导入。",
                        "覆盖安装不会覆盖 Codex 官方账号登录信息，也不会导入 auth/config。",
                    ].join("\n"),
                    confirmText: "打开下载页",
                    cancelText: "取消",
                });
                if (openDownload && response.downloadUrl) {
                    void electron_1.ipcRenderer.invoke("codexpp:open-external", response.downloadUrl);
                }
                return;
            }
            if (response?.ok === false) {
                if (document.body.contains(row)) {
                    setImportRunning(false);
                    status.className = "min-h-5 text-sm text-token-charts-red";
                    status.textContent = response.error || "启动导入失败。";
                }
                if (closedImportManager || !document.body.contains(row)) {
                    window.alert(response.error || "启动导入失败。");
                }
                if (response.state && document.body.contains(row)) {
                    renderCodexHomeImportState(response.state, { inlineDetail: true });
                }
                return;
            }
            const state = response?.state || null;
            if (document.body.contains(row)) {
                renderCodexHomeImportState(state, { inlineDetail: true });
                startImportPolling();
            }
        }
        catch (e) {
            if (document.body.contains(row)) {
                status.className = "min-h-5 text-sm text-token-charts-red";
                status.textContent = firstLine(formatAgentProviderCaughtError(e));
                setImportRunning(false);
            }
            if (closedImportManager || !document.body.contains(row)) {
                window.alert(firstLine(formatAgentProviderCaughtError(e)));
            }
        }
    }
    async function getImportState() {
        try {
            const response = await electron_1.ipcRenderer.invoke("codexpp:get-codex-home-import-state");
            return response?.state || null;
        }
        catch {
            return null;
        }
    }
    function startImportPolling() {
        stopImportPolling();
        const tick = async () => {
            const state = await getImportState();
            const running = renderCodexHomeImportState(state, { inlineDetail: true });
            if (running) {
                pollingTimer = window.setTimeout(tick, 800);
            }
        };
        pollingTimer = window.setTimeout(tick, 300);
    }
    function stopImportPolling() {
        if (pollingTimer) {
            window.clearTimeout(pollingTimer);
            pollingTimer = 0;
        }
    }
    function renderCodexHomeImportState(state, options = {}) {
        if (!state)
            return false;
        lastImportState = state;
        importStateDetailButton.style.display = "";
        importStateDetailButton.disabled = false;
        const running = state.status === "running";
        const percent = Math.max(0, Math.min(100, Number(state.percent || 0)));
        progressWrap.style.display = "flex";
        progressBar.style.width = `${percent}%`;
        progressText.textContent = [
            `${percent.toFixed(1)}%`,
            `${state.processedFiles || 0}/${state.totalFiles || 0} 个文件`,
            `复制 ${state.copiedFiles || 0}`,
            `跳过 ${state.skippedFiles || 0}`,
            `冲突 ${state.conflictFiles || 0}`,
            `备份 ${state.backedUpFiles || 0}`,
        ].join(" · ");
        setCurrentImportBackupDir(state.backupDir || "");
        setImportRunning(running);
        if (running) {
            status.className = "min-h-5 text-sm text-token-text-secondary";
            if (state.phase === "starting-offline-helper") {
                status.textContent = "正在打开外部导入进度窗口；导入会后台继续，不会关闭或重启 Codex。";
            }
            else {
                status.textContent = `正在导入到隔离历史库：${codexHomeImportPhaseLabel(state.phase)}。`;
            }
            detail.textContent = options.inlineDetail === false
                ? "检测到上次导入任务仍在运行。点击“查看上次导入详情”可查看完整进度记录。"
                : renderCodexHomeImportStateDetail(state);
            return true;
        }
        if (state.status === "completed") {
            progressBar.style.width = "100%";
            progressText.textContent = [
                "100.0%",
                `复制 ${state.copiedFiles || 0}`,
                `跳过 ${state.skippedFiles || 0}`,
                `冲突 ${state.conflictFiles || 0}`,
                `备份 ${state.backedUpFiles || 0}`,
            ].join(" · ");
            status.className = "min-h-5 text-sm text-token-charts-green";
            status.textContent = `导入完成：复制 ${state.copiedFiles || 0} 个文件，已写入隔离历史库，可在搜索页/关键词里查找。`;
            if (options.inlineDetail === false) {
                renderCodexHomeImportPreviousStateNotice(state);
            }
            else {
                detail.textContent = renderCodexHomeImportStateDetail(state);
                renderCodexHomeImportResultCards(resultCards, state);
            }
            return false;
        }
        if (state.status === "interrupted") {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = "上次导入没有正常结束。可以重新点击“开始导入”，已存在且相同的文件会自动跳过。";
            if (options.inlineDetail === false) {
                renderCodexHomeImportPreviousStateNotice(state);
            }
            else {
                detail.textContent = renderCodexHomeImportStateDetail(state);
                resultCards.style.display = "none";
            }
            return false;
        }
        if (state.status === "failed") {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = `导入失败：${state.error || "未知错误"}`;
            if (options.inlineDetail === false) {
                renderCodexHomeImportPreviousStateNotice(state);
            }
            else {
                detail.textContent = renderCodexHomeImportStateDetail(state);
                resultCards.style.display = "none";
            }
            return false;
        }
        return false;
    }
    function renderCodexHomeImportPreviousStateNotice(state) {
        progressWrap.style.display = "none";
        resultCards.style.display = "none";
        const label = codexHomeImportStateLabel(state);
        detail.textContent = [
            `检测到上次导入记录：${label}。`,
            "",
            "打开配置页不会自动继续导入，也不会自动复制文件。",
            "完整记录请点击“查看上次导入详情”。",
            "如果要重新导入，确认来源后直接点击“开始导入”。",
        ].join("\n");
    }
    void getImportState().then((state) => {
        if (state) {
            const running = renderCodexHomeImportState(state, { inlineDetail: false });
            if (running)
                startImportPolling();
        }
    });
    if (options.autoScan === true) {
        window.setTimeout(() => {
            if (!document.body.contains(row))
                return;
            sourceInput.value = "";
            sourceConfirmedForImport = "";
            void scan();
        }, 180);
    }
    window.addEventListener("beforeunload", stopImportPolling, { once: true });
    return row;
    async function restoreImportBackup() {
        const backupDir = getCurrentImportBackupDir();
        if (!backupDir) {
            window.alert("还没有可恢复的备份目录。");
            return;
        }
        const confirmed = await showCodexHomeImportDialog({
            title: "恢复导入前数据",
            message: "将用本次导入前的备份恢复增强版隔离历史库。不会修改原 Codex 目录，也不会恢复 auth.json/config.toml。",
            detail: `备份目录：${backupDir}\n\n恢复会删除隔离历史库中的导入白名单路径，再把备份放回去。`,
            confirmText: "确认恢复",
            cancelText: "取消",
        });
        if (!confirmed)
            return;
        setImportRunning(true);
        status.className = "min-h-5 text-sm text-token-text-secondary";
        status.textContent = "正在恢复导入前数据。";
        try {
            const result = await electron_1.ipcRenderer.invoke("codexpp:restore-codex-home-import-backup", { backupDir });
            if (!result?.ok) {
                throw new Error(result?.error || "恢复失败");
            }
            status.className = "min-h-5 text-sm text-token-charts-green";
            status.textContent = `恢复完成：恢复 ${result.restoredPaths || 0} 项，清理 ${result.removedPaths || 0} 项。`;
            detail.textContent = [
                "恢复完成",
                `备份目录：${backupDir}`,
                `恢复路径：${result.restoredPaths || 0}`,
                `清理路径：${result.removedPaths || 0}`,
                ...(Array.isArray(result.warnings) && result.warnings.length ? ["", "提示：", ...result.warnings] : []),
            ].join("\n");
        }
        catch (e) {
            status.className = "min-h-5 text-sm text-token-charts-red";
            status.textContent = firstLine(formatAgentProviderCaughtError(e));
        }
        finally {
            setImportRunning(false);
        }
    }
}
function showCodexHomeImportDialog(options) {
    return new Promise((resolve) => {
        const overlay = document.createElement("div");
        overlay.className = "fixed inset-0 z-[999999] flex items-center justify-center bg-black/40 p-4";
        const panel = document.createElement("div");
        panel.className = "w-full max-w-lg rounded-xl border border-token-border bg-token-main-surface-primary p-5 shadow-2xl";
        const title = document.createElement("div");
        title.className = "mb-2 flex items-center gap-2 text-base font-semibold text-token-text-primary";
        const icon = document.createElement("span");
        icon.className = "inline-flex h-5 w-5 items-center justify-center rounded-full border border-token-border text-xs";
        icon.textContent = "i";
        title.appendChild(icon);
        title.appendChild(document.createTextNode(options.title || "确认操作"));
        const message = document.createElement("div");
        message.className = "whitespace-pre-wrap text-sm leading-relaxed text-token-text-secondary";
        message.textContent = options.message || "";
        panel.appendChild(title);
        panel.appendChild(message);
        if (options.detail) {
            const detail = document.createElement("div");
            detail.className = "mt-3 max-h-56 overflow-auto whitespace-pre-wrap rounded-md border border-token-border bg-token-foreground/5 p-3 text-xs leading-relaxed text-token-text-secondary";
            detail.textContent = options.detail;
            panel.appendChild(detail);
        }
        const actions = document.createElement("div");
        actions.className = "mt-5 flex justify-end gap-2";
        const cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "rounded-md border border-token-border px-3 py-1.5 text-sm text-token-text-primary hover:bg-token-foreground/10";
        cancel.textContent = options.cancelText || "取消";
        const confirm = document.createElement("button");
        confirm.type = "button";
        confirm.className = "rounded-md bg-token-text-primary px-3 py-1.5 text-sm text-token-main-surface-primary hover:opacity-90";
        confirm.textContent = options.confirmText || "确定";
        actions.appendChild(cancel);
        actions.appendChild(confirm);
        panel.appendChild(actions);
        overlay.appendChild(panel);
        let done = false;
        const cleanup = (value) => {
            if (done)
                return;
            done = true;
            document.removeEventListener("keydown", onKeyDown, true);
            overlay.remove();
            resolve(value);
        };
        const onKeyDown = (event) => {
            if (event.key === "Escape") {
                event.preventDefault();
                cleanup(false);
            }
        };
        cancel.addEventListener("click", () => cleanup(false));
        confirm.addEventListener("click", () => cleanup(true));
        overlay.addEventListener("click", (event) => {
            if (event.target === overlay)
                cleanup(false);
        });
        document.addEventListener("keydown", onKeyDown, true);
        document.body.appendChild(overlay);
        confirm.focus();
    });
}
function showCodexHomeImportChoiceDialog(options) {
    return new Promise((resolve) => {
        const overlay = document.createElement("div");
        overlay.className = "fixed inset-0 z-[999999] flex items-center justify-center bg-black/40 p-4";
        const panel = document.createElement("div");
        panel.className = "w-full max-w-lg rounded-xl border border-token-border bg-token-main-surface-primary p-5 shadow-2xl";
        const title = document.createElement("div");
        title.className = "mb-2 text-base font-semibold text-token-text-primary";
        title.textContent = options.title || "请选择";
        const message = document.createElement("div");
        message.className = "whitespace-pre-wrap text-sm leading-relaxed text-token-text-secondary";
        message.textContent = options.message || "";
        panel.appendChild(title);
        panel.appendChild(message);
        if (options.detail) {
            const detail = document.createElement("div");
            detail.className = "mt-3 max-h-56 overflow-auto whitespace-pre-wrap rounded-md border border-token-border bg-token-foreground/5 p-3 text-xs leading-relaxed text-token-text-secondary";
            detail.textContent = options.detail;
            panel.appendChild(detail);
        }
        const actions = document.createElement("div");
        actions.className = "mt-5 flex flex-wrap justify-end gap-2";
        const buttons = Array.isArray(options.buttons) && options.buttons.length ? options.buttons : [{ id: "ok", text: "确定" }];
        let done = false;
        const cleanup = (value) => {
            if (done)
                return;
            done = true;
            document.removeEventListener("keydown", onKeyDown, true);
            overlay.remove();
            resolve(value);
        };
        const onKeyDown = (event) => {
            if (event.key === "Escape") {
                event.preventDefault();
                cleanup("cancel");
            }
        };
        buttons.forEach((button, index) => {
            const el = document.createElement("button");
            el.type = "button";
            el.className = button.primary
                ? "rounded-md bg-token-text-primary px-3 py-1.5 text-sm text-token-main-surface-primary hover:opacity-90"
                : "rounded-md border border-token-border px-3 py-1.5 text-sm text-token-text-primary hover:bg-token-foreground/10";
            el.textContent = button.text;
            el.addEventListener("click", () => cleanup(button.id));
            actions.appendChild(el);
            if (index === buttons.length - 1)
                window.setTimeout(() => el.focus(), 0);
        });
        panel.appendChild(actions);
        overlay.appendChild(panel);
        overlay.addEventListener("click", (event) => {
            if (event.target === overlay)
                cleanup("cancel");
        });
        document.addEventListener("keydown", onKeyDown, true);
        document.body.appendChild(overlay);
    });
}
function showCodexHomeImportSourcePickerDialog(options) {
    return new Promise((resolve) => {
        const candidates = Array.isArray(options.candidates)
            ? options.candidates.filter((item) => item?.path).slice().sort((a, b) => sourceCandidatePriority(a) - sourceCandidatePriority(b))
            : [];
        if (!candidates.length) {
            resolve(null);
            return;
        }
        const overlay = document.createElement("div");
        overlay.className = "fixed inset-0 z-[999999] flex items-center justify-center bg-black/40 p-4";
        overlay.style.zIndex = "2147483606";
        const panel = document.createElement("div");
        panel.className = "w-full max-w-2xl rounded-xl border border-token-border bg-token-main-surface-primary p-5 shadow-2xl";
        const title = document.createElement("div");
        title.className = "mb-2 text-base font-semibold text-token-text-primary";
        title.textContent = options.title || "选择目录";
        const message = document.createElement("div");
        message.className = "text-sm leading-relaxed text-token-text-secondary";
        message.textContent = options.message || "";
        panel.appendChild(title);
        panel.appendChild(message);
        const list = document.createElement("div");
        list.className = "mt-4 flex max-h-[360px] flex-col gap-2 overflow-auto";
        panel.appendChild(list);
        const actions = document.createElement("div");
        actions.className = "mt-5 flex items-center justify-between gap-3";
        const hint = document.createElement("div");
        hint.className = "min-w-0 text-xs text-token-text-secondary";
        hint.textContent = "只会导入到增强版隔离历史库，不会修改所选原目录。";
        const buttonWrap = document.createElement("div");
        buttonWrap.className = "flex shrink-0 justify-end gap-2";
        const cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "rounded-md border border-token-border px-3 py-1.5 text-sm text-token-text-primary hover:bg-token-foreground/10";
        cancel.textContent = "取消";
        const confirm = document.createElement("button");
        confirm.type = "button";
        confirm.className = "rounded-md bg-token-text-primary px-3 py-1.5 text-sm text-token-main-surface-primary hover:opacity-90 disabled:opacity-40";
        confirm.textContent = "确定";
        buttonWrap.appendChild(cancel);
        buttonWrap.appendChild(confirm);
        actions.appendChild(hint);
        actions.appendChild(buttonWrap);
        panel.appendChild(actions);
        overlay.appendChild(panel);
        let selectedPath = candidates.find((item) => isOfficialCodexHomeCandidate(item))?.path
            || candidates.find((item) => item.path === options.currentPath)?.path
            || candidates[0]?.path
            || "";
        let done = false;
        const rows = [];
        const refresh = () => {
            rows.forEach(({ row, radio, path }) => {
                const selected = path === selectedPath;
                radio.checked = selected;
                row.className = selected
                    ? "flex min-w-0 cursor-pointer items-start gap-3 rounded-lg border border-token-text-primary bg-token-foreground/10 px-3 py-3 text-left"
                    : "flex min-w-0 cursor-pointer items-start gap-3 rounded-lg border border-token-border bg-token-foreground/5 px-3 py-3 text-left hover:bg-token-foreground/10";
            });
            confirm.disabled = !selectedPath;
        };
        const cleanup = (value) => {
            if (done)
                return;
            done = true;
            document.removeEventListener("keydown", onKeyDown, true);
            overlay.remove();
            resolve(value || null);
        };
        const commit = () => {
            if (!selectedPath)
                return;
            cleanup(selectedPath);
        };
        const onKeyDown = (event) => {
            if (event.key === "Escape") {
                event.preventDefault();
                cleanup(null);
            }
            if (event.key === "Enter") {
                event.preventDefault();
                commit();
            }
        };
        candidates.forEach((candidate) => {
            const row = document.createElement("button");
            row.type = "button";
            const radio = document.createElement("input");
            radio.type = "radio";
            radio.name = `codex-home-import-source-${Date.now()}`;
            radio.className = "mt-0.5";
            radio.tabIndex = -1;
            const content = document.createElement("div");
            content.className = "min-w-0 flex-1";
            const label = document.createElement("div");
            label.className = "flex min-w-0 flex-wrap items-center gap-2 text-sm font-medium text-token-text-primary";
            const labelText = document.createElement("span");
            labelText.textContent = sourceCandidateDisplayLabel(candidate);
            label.appendChild(labelText);
            if (isOfficialCodexHomeCandidate(candidate)) {
                const badge = document.createElement("span");
                badge.className = "rounded-full border border-token-border bg-token-foreground/10 px-2 py-0.5 text-[11px] font-normal text-token-text-secondary";
                badge.textContent = "官方 · 推荐";
                label.appendChild(badge);
            }
            const path = document.createElement("div");
            path.className = "mt-1 break-all text-xs leading-relaxed text-token-text-secondary";
            path.textContent = candidate.path;
            const markers = document.createElement("div");
            markers.className = "mt-1 text-[11px] text-token-text-secondary";
            const markerText = sourceCandidateHint(candidate)
                || (Array.isArray(candidate.markers) && candidate.markers.length
                    ? `检测到：${candidate.markers.slice(0, 4).join("、")}`
                    : "检测到 Codex 数据特征");
            markers.textContent = markerText;
            content.appendChild(label);
            content.appendChild(path);
            content.appendChild(markers);
            row.appendChild(radio);
            row.appendChild(content);
            row.addEventListener("click", () => {
                selectedPath = candidate.path;
                refresh();
            });
            row.addEventListener("dblclick", () => {
                selectedPath = candidate.path;
                refresh();
                commit();
            });
            rows.push({ row, radio, path: candidate.path });
            list.appendChild(row);
        });
        cancel.addEventListener("click", () => cleanup(null));
        confirm.addEventListener("click", commit);
        overlay.addEventListener("click", (event) => {
            if (event.target === overlay)
                cleanup(null);
        });
        document.addEventListener("keydown", onKeyDown, true);
        document.body.appendChild(overlay);
        refresh();
        window.setTimeout(() => confirm.focus(), 0);
    });
}
function validCodexHomeImportCandidates(scan) {
    return Array.isArray(scan?.sourceCandidates) ? scan.sourceCandidates.filter((item) => item?.valid && item.path) : [];
}
function isOfficialCodexHomeCandidate(candidate) {
    return candidate?.kind === "default-home";
}
function sourceCandidatePriority(candidate) {
    if (isOfficialCodexHomeCandidate(candidate))
        return 0;
    if (candidate?.kind === "cc-switch")
        return 1;
    if (candidate?.kind === "custom")
        return 2;
    if (candidate?.kind === "env-code-home")
        return 9;
    return 5;
}
function sourceCandidateDisplayLabel(candidate) {
    if (candidate?.kind === "default-home")
        return "官方 Codex 目录（推荐）";
    if (candidate?.kind === "env-code-home")
        return "当前增强版 CODEX_HOME";
    if (candidate?.kind === "cc-switch")
        return "cc-switch 管理目录";
    if (candidate?.kind === "custom")
        return "手动指定目录";
    return sourceKindLabel(candidate?.kind);
}
function sourceCandidateHint(candidate) {
    if (candidate?.kind === "default-home")
        return "官方默认历史、插件和 Skills 数据目录，推荐优先从这里导入。";
    if (candidate?.kind === "env-code-home")
        return "这是当前增强版运行目录，通常不是要导入的官方历史来源。";
    if (candidate?.kind === "cc-switch")
        return "检测到 cc-switch 记录的 Codex 数据目录，可按需要选择。";
    return "";
}
function renderCodexHomeImportResultCards(container, state) {
    container.innerHTML = "";
    const cards = [
        ["会话/文件", `${state.copiedFiles || 0}`, `跳过 ${state.skippedFiles || 0} · 冲突 ${state.conflictFiles || 0}`],
        ["历史库", state.targetHome || "-", "会话隔离保存；可在搜索结果中恢复到左侧"],
        ["备份", `${state.backedUpFiles || 0}`, state.backupDir || "-"],
        ["进度", `${Number(state.percent || 0).toFixed(1)}%`, codexHomeImportStatusLabel(state.status)],
        ["提示", `${Array.isArray(state.warnings) ? state.warnings.length : 0}`, "可在详情中查看"],
    ];
    cards.forEach(([title, value, desc]) => {
        const card = document.createElement("div");
        card.className = "min-w-0 rounded-lg border border-token-border bg-token-foreground/5 p-3";
        const h = document.createElement("div");
        h.className = "text-xs text-token-text-secondary";
        h.textContent = title;
        const v = document.createElement("div");
        v.className = "mt-1 text-lg font-semibold text-token-text-primary";
        v.textContent = value;
        const d = document.createElement("div");
        d.className = "mt-1 truncate text-[11px] text-token-text-secondary";
        d.title = desc;
        d.textContent = desc;
        card.appendChild(h);
        card.appendChild(v);
        card.appendChild(d);
        container.appendChild(card);
    });
    container.style.display = "grid";
}
function renderCodexHomeImportStateDetail(state) {
    const lines = [
        `任务：${state.jobId || "-"}`,
        `状态：${codexHomeImportStatusLabel(state.status)} / ${codexHomeImportPhaseLabel(state.phase)}`,
        `来源：${state.sourceHome || "-"}`,
        `目标：${state.targetHome || "-"}`,
        `备份目录：${state.backupDir || "-"}`,
        `进度：${Number(state.percent || 0).toFixed(1)}%（${state.processedFiles || 0}/${state.totalFiles || 0} 个文件）`,
        `复制：${state.copiedFiles || 0}`,
        `跳过：${state.skippedFiles || 0}`,
        `冲突副本：${state.conflictFiles || 0}`,
        `备份文件：${state.backedUpFiles || 0}`,
        `历史库模式：会话隔离保存，不默认写入桌面 Codex 实时会话目录`,
        `可用资产：Skills / 内置插件缓存会同步到增强版实际 CODEX_HOME`,
    ];
    if (state.currentPath) {
        lines.push(`当前文件：${state.currentPath}`);
    }
    if (state.error) {
        lines.push("", `错误：${state.error}`);
    }
    if (Array.isArray(state.warnings) && state.warnings.length) {
        lines.push("", "提示：", ...state.warnings.slice(0, 6));
    }
    if (state.status === "interrupted") {
        lines.push("", "处理建议：重新扫描后再次导入。导入器会跳过已存在且内容相同的文件，冲突文件会保留为 .imported-时间戳 副本。");
    }
    return lines.join("\n");
}
function codexHomeImportStatusLabel(status) {
    if (status === "running")
        return "导入中";
    if (status === "completed")
        return "已完成";
    if (status === "interrupted")
        return "已中断";
    if (status === "failed")
        return "失败";
    return status || "未知";
}
function codexHomeImportStateLabel(state) {
    const status = codexHomeImportStatusLabel(state?.status);
    const percent = Number(state?.percent || 0).toFixed(1);
    return `${status}，进度 ${percent}%`;
}
function codexHomeImportStateDialogTitle(state) {
    return `上次导入详情：${codexHomeImportStatusLabel(state?.status)}`;
}
function codexHomeImportPhaseLabel(phase) {
    if (phase === "starting-offline-helper")
        return "交给外部离线导入助手";
    if (phase === "preparing")
        return "准备中";
    if (phase === "backing-up")
        return "备份历史库";
    if (phase === "copying")
        return "复制数据";
    if (phase === "indexing")
        return "整理历史库";
    if (phase === "completed")
        return "完成";
    if (phase === "failed")
        return "失败";
    if (phase === "interrupted")
        return "中断";
    return phase || "等待";
}
function renderCodexHomeImportScan(detail, scan) {
    if (!scan) {
        detail.textContent = "没有扫描结果。";
        return;
    }
    if (!scan.valid) {
        detail.textContent = [
            scan.disabledReason || "没有发现可导入的数据。",
            "可以改选源目录后重新点击“开始导入”。",
        ].join("\n");
        return;
    }
    detail.textContent = [
        `发现历史会话 ${scan.sessions || 0} 个，归档 ${scan.archivedSessions || 0} 个，Skills ${scan.skills || 0} 个，插件缓存 ${scan.pluginCacheItems || 0} 项。`,
        `预计复制 ${formatImportBytes(scan.estimatedBytes || 0)}，至少需要 ${formatImportBytes(scan.estimatedRequiredBytes || 0)}，当前可用 ${scan.availableBytes === null || scan.availableBytes === undefined ? "无法检测" : formatImportBytes(scan.availableBytes)}。`,
        "不会导入 auth/config/模型配置；确认无误后点击“开始导入”。",
    ].join("\n");
}
function renderCodexHomeImportScanDetail(scan) {
    if (!scan) {
        return "没有扫描结果。";
    }
    if (!scan.valid) {
        return [
            scan.disabledReason || "没有发现可导入的数据。",
            ...(scan.sourceHome ? [
                "",
                `来源：${scan.sourceHome}`,
                `目标：${scan.targetHome}`,
                `预计复制：${formatImportBytes(scan.estimatedBytes || 0)}`,
                `预计备份：${formatImportBytes(scan.estimatedBackupBytes || 0)}`,
                `预计至少需要：${formatImportBytes(scan.estimatedRequiredBytes || 0)}`,
                `当前可用空间：${scan.availableBytes === null || scan.availableBytes === undefined ? "无法检测" : formatImportBytes(scan.availableBytes)}`,
            ] : []),
            ...(Array.isArray(scan.warnings) && scan.warnings.length ? ["", "提示：", ...scan.warnings.slice(0, 10)] : []),
        ].join("\n").trim();
    }
    return [
        `来源：${scan.sourceHome}`,
        `目标：${scan.targetHome}`,
        "",
        "发现内容：",
        `发现历史会话：${scan.sessions || 0}`,
        `归档会话：${scan.archivedSessions || 0}`,
        `Skills：${scan.skills || 0}`,
        `插件缓存：${scan.pluginCacheItems || 0}`,
        `预计复制：${formatImportBytes(scan.estimatedBytes || 0)}`,
        `预计备份：${formatImportBytes(scan.estimatedBackupBytes || 0)}`,
        `预计至少需要：${formatImportBytes(scan.estimatedRequiredBytes || 0)}`,
        `当前可用空间：${scan.availableBytes === null || scan.availableBytes === undefined ? "无法检测" : formatImportBytes(scan.availableBytes)}`,
        "",
        "安全策略：",
        "不会修改原 Codex 目录",
        "不会导入 auth.json / config.toml / 模型配置",
        "会话导入到增强版隔离历史库，不默认写入桌面 Codex 实时会话目录",
        "Skills / 内置插件缓存会同步到增强版实际 CODEX_HOME，重启后可用",
        "不会把会话塞进 Codex 官方侧边栏，避免 VS Code 和桌面 Codex 抢同一个会话",
        "会先备份隔离历史库，再执行导入",
        "",
        "流程：扫描 → 确认 → 备份 → 导入 → 完成",
        "需要关闭 Codex：否",
        ...(Array.isArray(scan.warnings) && scan.warnings.length ? ["", "提示：", ...scan.warnings.slice(0, 6)] : []),
    ].join("\n");
}
function sourceKindLabel(kind) {
    if (kind === "custom")
        return "手动指定";
    if (kind === "env-code-home")
        return "CODEX_HOME";
    if (kind === "cc-switch")
        return "cc-switch";
    return "默认目录";
}
function formatImportBytes(bytes) {
    const value = Number(bytes || 0);
    if (value < 1024)
        return `${value} B`;
    if (value < 1024 * 1024)
        return `${(value / 1024).toFixed(1)} KB`;
    if (value < 1024 * 1024 * 1024)
        return `${(value / 1024 / 1024).toFixed(1)} MB`;
    return `${(value / 1024 / 1024 / 1024).toFixed(2)} GB`;
}
function codexPlusUpdateRow(config) {
    const check = config.updateCheck;
    const selfUpdate = config.selfUpdate;
    const currentVersion = config.version ?? check?.currentVersion ?? selfUpdate?.currentVersion;
    const latestVersion = check?.latestVersion ?? selfUpdate?.latestVersion ?? null;
    const checkedAt = check?.checkedAt ?? selfUpdate?.completedAt ?? selfUpdate?.checkedAt ?? null;
    const cacheMatchesRuntime = !check?.currentVersion || check.currentVersion === currentVersion;
    const installerReady = config.platform !== "win32" || Boolean(check?.installerUrl && check?.installerSha256 && Number(check?.installerBytes) > 0);
    const updateAvailable = cacheMatchesRuntime && check?.updateAvailable === true && installerReady;
    const updateRunning = updateAvailable && (selfUpdate?.status === "checking" || ["checking", "downloading", "verifying", "installing"].includes(selfUpdate?.downloadStage));
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    row.dataset.codexppUpdateRow = "true";
    const left = document.createElement("div");
    left.className = "flex min-w-0 items-start gap-3";
    left.appendChild(statusBadge(updateRunning ? "warn" : updateAvailable ? "warn" : "ok", updateRunning ? "下载中" : updateAvailable ? "可更新" : "最新"));
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "codex汉化增强版 更新";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = codexPlusUpdateSummary({
        currentVersion,
        latestVersion,
        checkedAt,
        updateAvailable,
        updateRunning,
        error: check?.error ?? selfUpdate?.error,
    });
    const stack = document.createElement("div");
    stack.className = "flex min-w-0 flex-col gap-1";
    stack.appendChild(title);
    stack.appendChild(desc);
    const initialProgress = selfUpdate?.downloadStage;
    // Create the progress surface as soon as a newer installer is confirmed.
    // That leaves a 0% target for the first IPC event, so the bar is visible
    // during the download instead of being created only after it finishes.
    // When there is no newer version, stale progress state stays hidden.
    if (updateAvailable) {
        const progressRoot = document.createElement("div");
        progressRoot.dataset.codexppNsisProgress = "true";
        progressRoot.className = "mt-1 flex min-w-0 flex-col gap-1";
        const progressTrack = document.createElement("div");
        progressTrack.className = "h-1.5 w-full overflow-hidden rounded-full bg-token-border";
        const progressBar = document.createElement("div");
        progressBar.dataset.codexppNsisProgressBar = "true";
        progressBar.className = "h-full rounded-full bg-token-text-primary transition-all";
        progressBar.style.width = `${Math.max(0, Math.min(100, Number(selfUpdate?.downloadPercent) || 0))}%`;
        progressTrack.appendChild(progressBar);
        const progressText = document.createElement("div");
        progressText.dataset.codexppNsisProgressText = "true";
        progressText.className = "text-xs text-token-text-secondary";
        progressText.textContent = initialProgress === "completed"
            ? "涓嬭浇瀹屾垚锛岀瓑寰呭畨瑁呭櫒鎺ュ管"
            : initialProgress === "failed"
                ? `涓嬭浇澶辫触锛?{selfUpdate?.error || "璇锋噾閲嶈瘯"}`
                : `涓嬭浇涓細${Number(selfUpdate?.downloadPercent) || 0}%`;
        progressRoot.append(progressTrack, progressText);
        stack.appendChild(progressRoot);
    }
    left.appendChild(stack);
    row.appendChild(left);
    const actions = document.createElement("div");
    actions.className = "flex shrink-0 items-center gap-2";
    actions.appendChild(compactButton("立即检查", () => {
        row.style.opacity = "0.65";
        void electron_1.ipcRenderer
            .invoke("codexpp:check-codexpp-update", true)
            .then((check) => {
            setSidebarCodexPlusPlusUpdateButton(check);
            refreshConfigCard(row);
        })
            .catch((e) => plog("codex汉化增强版 release check failed", String(e)))
            .finally(() => {
            row.style.opacity = "";
        });
    }));
    const updateButton = compactButton(updateRunning ? "下载中" : "下载更新", () => {
        row.style.opacity = "0.65";
        const buttons = actions.querySelectorAll("button");
        buttons.forEach((button) => (button.disabled = true));
        updateButton.textContent = "下载中";
        updateButton.title = "更新进程已启动，请等待下载完成；完成后会提示重启 Codex。";
        const updateRequest = config.platform === "win32"
            ? electron_1.ipcRenderer.invoke("codexpp:run-codexpp-nsis-update")
            : electron_1.ipcRenderer.invoke("codexpp:run-codexpp-update");
        void updateRequest
            .then(() => {
            refreshSidebarCodexPlusPlusUpdateButton(true);
            setTimeout(() => refreshConfigCard(row), 1500);
        })
            .catch((e) => {
            plog("codex汉化增强版 self-update failed", String(e));
            void refreshConfigCard(row);
        })
            .finally(() => {
            row.style.opacity = "";
        });
    });
    updateButton.disabled = !updateAvailable || updateRunning;
    if (!updateAvailable)
        updateButton.title = "当前已是最新版或尚未检查到可用更新。";
    if (updateRunning)
        updateButton.title = "更新进程正在运行，请等待下载完成；完成后会提示重启 Codex。";
    actions.appendChild(updateButton);
    row.appendChild(actions);
    return row;
}
function releaseNotesRow(check) {
    const row = document.createElement("div");
    row.className = "flex flex-col gap-2 p-3";
    const title = document.createElement("div");
    title.className = "text-sm text-token-text-primary";
    title.textContent = "最新发布说明";
    row.appendChild(title);
    const body = document.createElement("div");
    body.className =
        "max-h-60 overflow-auto rounded-md border border-token-border bg-token-foreground/5 p-3 text-sm text-token-text-secondary";
    body.appendChild(renderReleaseNotesMarkdown(localizeReleaseNotes(check.releaseNotes?.trim() || check.error || "")));
    row.appendChild(body);
    return row;
}
function renderReleaseNotesMarkdown(markdown) {
    const root = document.createElement("div");
    root.className = "flex flex-col gap-2";
    const lines = markdown.replace(/\r\n?/g, "\n").split("\n");
    let paragraph = [];
    let list = null;
    let codeLines = null;
    const flushParagraph = () => {
        if (paragraph.length === 0)
            return;
        const p = document.createElement("p");
        p.className = "m-0 leading-5";
        appendInlineMarkdown(p, paragraph.join(" ").trim());
        root.appendChild(p);
        paragraph = [];
    };
    const flushList = () => {
        if (!list)
            return;
        root.appendChild(list);
        list = null;
    };
    const flushCode = () => {
        if (!codeLines)
            return;
        const pre = document.createElement("pre");
        pre.className =
            "m-0 overflow-auto rounded-md border border-token-border bg-token-foreground/10 p-2 text-xs text-token-text-primary";
        const code = document.createElement("code");
        code.textContent = codeLines.join("\n");
        pre.appendChild(code);
        root.appendChild(pre);
        codeLines = null;
    };
    for (const line of lines) {
        if (line.trim().startsWith("```")) {
            if (codeLines)
                flushCode();
            else {
                flushParagraph();
                flushList();
                codeLines = [];
            }
            continue;
        }
        if (codeLines) {
            codeLines.push(line);
            continue;
        }
        const trimmed = line.trim();
        if (!trimmed) {
            flushParagraph();
            flushList();
            continue;
        }
        const heading = /^(#{1,3})\s+(.+)$/.exec(trimmed);
        if (heading) {
            flushParagraph();
            flushList();
            const h = document.createElement(heading[1].length === 1 ? "h3" : "h4");
            h.className = "m-0 text-sm font-medium text-token-text-primary";
            appendInlineMarkdown(h, heading[2]);
            root.appendChild(h);
            continue;
        }
        const unordered = /^[-*]\s+(.+)$/.exec(trimmed);
        const ordered = /^\d+[.)]\s+(.+)$/.exec(trimmed);
        if (unordered || ordered) {
            flushParagraph();
            const wantOrdered = Boolean(ordered);
            if (!list || (wantOrdered && list.tagName !== "OL") || (!wantOrdered && list.tagName !== "UL")) {
                flushList();
                list = document.createElement(wantOrdered ? "ol" : "ul");
                list.className = wantOrdered
                    ? "m-0 list-decimal space-y-1 pl-5 leading-5"
                    : "m-0 list-disc space-y-1 pl-5 leading-5";
            }
            const li = document.createElement("li");
            appendInlineMarkdown(li, (unordered ?? ordered)?.[1] ?? "");
            list.appendChild(li);
            continue;
        }
        const quote = /^>\s?(.+)$/.exec(trimmed);
        if (quote) {
            flushParagraph();
            flushList();
            const blockquote = document.createElement("blockquote");
            blockquote.className = "m-0 border-l-2 border-token-border pl-3 leading-5";
            appendInlineMarkdown(blockquote, quote[1]);
            root.appendChild(blockquote);
            continue;
        }
        paragraph.push(trimmed);
    }
    flushParagraph();
    flushList();
    flushCode();
    return root;
}
function appendInlineMarkdown(parent, text) {
    const pattern = /(`([^`]+)`|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)|\*\*([^*]+)\*\*|\*([^*]+)\*)/g;
    let lastIndex = 0;
    for (const match of text.matchAll(pattern)) {
        if (match.index === undefined)
            continue;
        appendText(parent, text.slice(lastIndex, match.index));
        if (match[2] !== undefined) {
            const code = document.createElement("code");
            code.className =
                "rounded border border-token-border bg-token-foreground/10 px-1 py-0.5 text-xs text-token-text-primary";
            code.textContent = match[2];
            parent.appendChild(code);
        }
        else if (match[3] !== undefined && match[4] !== undefined) {
            const a = document.createElement("a");
            a.className = "text-token-text-primary underline underline-offset-2";
            a.href = match[4];
            a.target = "_blank";
            a.rel = "noopener noreferrer";
            a.textContent = match[3];
            parent.appendChild(a);
        }
        else if (match[5] !== undefined) {
            const strong = document.createElement("strong");
            strong.className = "font-medium text-token-text-primary";
            strong.textContent = match[5];
            parent.appendChild(strong);
        }
        else if (match[6] !== undefined) {
            const em = document.createElement("em");
            em.textContent = match[6];
            parent.appendChild(em);
        }
        lastIndex = match.index + match[0].length;
    }
    appendText(parent, text.slice(lastIndex));
}
function appendText(parent, text) {
    if (text)
        parent.appendChild(document.createTextNode(text));
}
function statusBadge(status, label) {
    const badge = document.createElement("span");
    const tone = status === "ok"
        ? "border-token-charts-green text-token-charts-green"
        : status === "warn"
            ? "border-token-charts-yellow text-token-charts-yellow"
            : "border-token-charts-red text-token-charts-red";
    badge.className = `inline-flex shrink-0 items-center rounded-full border px-2 py-0.5 text-xs font-medium ${tone}`;
    badge.textContent = label ? localizeWatcherText(label) : (status === "ok" ? "正常" : status === "warn" ? "需检查" : "错误");
    return badge;
}
function localizeWatcherText(text) {
    return text
        .replace(/^scheduled-task$/i, "计划任务")
        .replace(/^windows-service$/i, "Windows 服务")
        .replace(/^launchd$/i, "launchd")
        .replace(/^Auto-repair watcher needs review$/i, "服务需要检查")
        .replace(/^Auto-repair watcher is healthy$/i, "服务正常")
        .replace(/^Auto-repair watcher failed$/i, "服务失败")
        .replace(/(\d+) failing check\(s\), (\d+) warning\(s\)\./i, "$1 项检查失败，$2 项警告。")
        .replace(/^watcher task$/i, "后台任务")
        .replace(/^watcher log$/i, "服务日志")
        .replace(/^Plugin switch$/i, "插件总开关")
        .replace(/^Windows service$/i, "Windows 服务")
        .replace(/^service state$/i, "服务状态")
        .replace(/^legacy scheduled tasks$/i, "旧计划任务")
        .replace(/^disabled in codex-plusplus config$/i, "已在 codex汉化增强版 配置中关闭")
        .replace(/^skipped because plugin switch is off$/i, "插件总开关已关闭，已跳过")
        .replace(/^installed but not running$/i, "已安装但未运行")
        .replace(/^old watcher tasks still exist$/i, "仍有旧计划任务残留")
        .replace(/^removed$/i, "已移除")
        .replace(/^install state$/i, "安装状态")
        .replace(/^runtime$/i, "runtime")
        .replace(/^repair state$/i, "修复状态");
}
function codexPlusUpdateSummary(status) {
    const parts = [];
    parts.push(`当前版本：v${status.currentVersion ?? "未知"}`);
    parts.push(`最新版本：${status.latestVersion ? `v${status.latestVersion}` : "未获取"}`);
    parts.push(`检查时间：${status.checkedAt ? new Date(status.checkedAt).toLocaleString() : "尚未检查"}`);
    parts.push(`状态：${status.updateRunning ? "正在下载/更新" : status.updateAvailable ? "有可用更新" : "暂无可用更新"}`);
    if (status.error)
        parts.push(`错误：${status.error}`);
    return parts.join(" ");
}

function updateNsisProgressRows(progress) {
    if (!progress || typeof progress !== "object")
        return;
    document.querySelectorAll("[data-codexpp-nsis-progress]").forEach((root) => {
        const bar = root.querySelector("[data-codexpp-nsis-progress-bar]");
        const text = root.querySelector("[data-codexpp-nsis-progress-text]");
        const percent = Math.max(0, Math.min(100, Number(progress.percent) || 0));
        if (bar)
            bar.style.width = `${percent}%`;
        if (text)
            text.textContent = progress.stage === "failed"
                ? `涓嬭浇澶辫触锛?{progress.error || "璇锋噾閲嶈瘯"}`
                : progress.stage === "installing"
                    ? "瀹夎鍣ㄥ惎鍔ㄤ腑…"
                    : progress.stage === "completed"
                        ? "涓嬭浇瀹屾垚锛岀瓑寰呭畨瑁呭櫒鎺ュ管"
                        : `涓嬭浇涓細${percent}% (${formatImportBytes(Number(progress.downloadedBytes) || 0)} / ${formatImportBytes(Number(progress.totalBytes) || 0)})`;
    });
}
function updateChannelSummary(config) {
    if (config.updateChannel === "custom") {
        return `${config.updateRepo || defaultCodexPlusPlusReleaseRepo()} ${config.updateRef || "（未设置 ref）"}`;
    }
    if (config.updateChannel === "prerelease") {
        return "使用最新发布的 GitHub release，包括预发布版本。";
    }
    return "使用最新稳定版 GitHub release。";
}
function defaultCodexPlusPlusReleaseRepo() {
    return process.platform === "darwin"
        ? "pluscodex888/codex-plusplus-release-mac"
        : "pluscodex888/codex-plusplus-release";
}
function refreshConfigCard(row) {
    const host = row.closest("[data-codexpp-config-card]");
    if (!host)
        return;
    host.textContent = "";
    const loadingCard = roundedCard();
    loadingCard.appendChild(rowSimple("正在刷新", "正在加载当前 codex汉化增强版 更新状态。"));
    host.appendChild(loadingCard);
    void loadCodexPlusPlusConfig()
        .then((config) => {
        host.textContent = "";
        renderCodexPlusPlusConfig(host, config);
    })
        .catch((e) => {
        host.textContent = "";
        const errorCard = roundedCard();
        errorCard.appendChild(rowSimple("无法刷新更新设置", String(e)));
        host.appendChild(errorCard);
    });
}
function scheduleRemoteControlConfigRefresh(status) {
    state.remoteControlConfigPendingStatus = status;
    if (state.remoteControlConfigRefreshTimer !== null)
        return;
    state.remoteControlConfigRefreshTimer = setTimeout(() => {
        state.remoteControlConfigRefreshTimer = null;
        const nextStatus = state.remoteControlConfigPendingStatus;
        state.remoteControlConfigPendingStatus = null;
        const row = document.querySelector("[data-codexpp-remote-control-policy-row]");
        if (!row || !nextStatus)
            return;
        const nextSignature = remoteControlPolicySignature(nextStatus);
        if (row.dataset.codexppRemoteControlPolicySignature === nextSignature)
            return;
        row.replaceWith(remoteControlPolicyRow(nextStatus));
    }, 250);
}
function officialCodexAutoUpdateRow(config, managed = true) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "自动升级 Codex 主体";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = managed
        ? "开启后，后台服务会在 Codex 关闭时按升级索引拉取升级包；优先差分包，必要时回退全量包，升级结束后自动恢复插件。"
        : "当前 Codex 尚未建立可验证的安装器绑定；可以先保存自动升级偏好，安装器完成接管后自动生效。主体更新执行仍会校验目标身份。";
    left.appendChild(title);
    left.appendChild(desc);
    row.appendChild(left);
    const control = switchControl(config.codexAutoUpdate, async (next) => {
        await electron_1.ipcRenderer.invoke("codexpp:set-official-codex-auto-update", next);
        refreshConfigCard(row);
    });
    if (!managed) {
        control.title = "偏好会立即保存；安装器完成接管后自动升级才会执行。";
    }
    row.appendChild(control);
    return row;
}
function officialCodexUpdateRow(state, detectedCurrentVersion = null, managed = true) {
    const upToDate = managed && officialCodexIsUpToDate(state);
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 items-start gap-3";
    left.appendChild(statusBadge(managed && state ? officialCodexUpdateTone(state) : "warn", !managed ? "未验证" : state ? officialCodexUpdateStatusLabel(state) : "未检查"));
    const stack = document.createElement("div");
    stack.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = "Codex 主体更新";
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = officialCodexUpdateSummary(state, detectedCurrentVersion, managed);
    const progress = document.createElement("div");
    progress.className = "text-token-text-secondary min-w-0 text-xs";
    progress.textContent = `更新进度：${officialCodexUpdateProgressText(state, managed)}`;
    stack.appendChild(title);
    stack.appendChild(desc);
    stack.appendChild(progress);
    left.appendChild(stack);
    row.appendChild(left);
    const action = document.createElement("div");
    action.className = "flex shrink-0 items-center gap-2";
    const updateButton = compactButton("检查并下载更新", () => {
        if (!managed)
            return;
        row.style.opacity = "0.65";
        updateButton.disabled = true;
        progress.textContent = "更新进度：正在准备主体更新，请在更新窗口查看下载进度。";
        void electron_1.ipcRenderer
            .invoke("codexpp:run-official-codex-update")
            .catch((e) => {
            plog("official Codex update start failed", String(e));
            progress.textContent = `更新启动失败：${String(e)}。可以重试。`;
            updateButton.disabled = !managed || upToDate;
        })
            .finally(() => { row.style.opacity = ""; });
    });
    updateButton.disabled = !managed || upToDate;
    if (!managed) {
        updateButton.title = "当前 Codex 路径未由安装器接管，只能查看版本与状态，不能执行主体更新。";
    }
    else if (upToDate)
        updateButton.title = "当前 Codex 主体已是最新版。";
    action.appendChild(updateButton);
    row.appendChild(action);
    return row;
}
function officialCodexUpdateSummary(state, detectedCurrentVersion = null, managed = true) {
    const parts = [
        `当前版本：${detectedCurrentVersion ?? "未知"}`,
        `最新版本：${officialCodexLatestVersion(state) ?? "未获取"}`,
        `检查时间：${officialCodexUpdateCheckedAt(state)}`,
        `状态：${!managed ? "当前安装绑定未通过验证，更新操作已禁用" : state ? officialCodexUpdateReadableStatus(state) : "尚未检查"}`,
    ];
    if (managed && state?.status === "failed")
        parts.push(`错误：${state.error ?? "未知错误"}`);
    return parts.join(" ");
}
function officialCodexUpdateCheckedAt(state) {
    const value = state?.completedAt ?? state?.checkedAt;
    if (!value)
        return "尚未检查";
    const checkedAt = new Date(value);
    return Number.isNaN(checkedAt.getTime()) ? "尚未检查" : checkedAt.toLocaleString();
}
function officialCodexUpdateProgressText(state, managed = true) {
    if (!managed)
        return "未开始（当前安装绑定未通过验证）";
    const status = state?.status;
    if (!status)
        return "尚未开始";
    if (status === "checking") {
        const percent = Number.isFinite(state?.downloadPercent) ? ` ${state.downloadPercent}%` : "";
        return `正在检查并下载更新${percent}`;
    }
    if (status === "disabled")
        return "已暂停";
    if (status === "throttled")
        return "等待下次检查";
    if (status === "skipped-running")
        return "等待 Codex 退出";
    if (status === "prepared")
        return "升级包已准备";
    if (status === "repair-pending")
        return "新版本已安装，等待增强修复";
    if (officialCodexIsInitialThrottle(state))
        return "等待首次远程检查";
    if (status === "updated" && !officialCodexIsUpToDate(state))
        return "安装完成，等待重启切换";
    if (status === "updated")
        return "已完成";
    return "失败";
}
function officialCodexCurrentVersion(state) {
    return state?.currentVersion ?? null;
}
function officialCodexLatestVersion(state) {
    return state?.latestVersion ?? null;
}
function officialCodexIsInitialThrottle(state) {
    return state?.status === "updated" && state?.source === "initial install" && !officialCodexLatestVersion(state);
}
function officialCodexIsUpToDate(state) {
    const current = officialCodexCurrentVersion(state);
    const latest = officialCodexLatestVersion(state);
    return Boolean(state?.status === "updated" && current && latest && current === latest);
}
function officialCodexUpdateReadableStatus(state) {
    const status = state?.status;
    if (status === "checking")
        return "检查中";
    if (status === "disabled")
        return "自动升级已关闭";
    if (status === "throttled")
        return "等待下次检查";
    if (status === "skipped-running")
        return "等待 Codex 退出后升级";
    if (status === "prepared")
        return "已准备升级";
    if (status === "repair-pending")
        return "新版本已安装，等待增强修复";
    if (officialCodexIsInitialThrottle(state))
        return "等待首次远程检查";
    if (status === "updated" && !officialCodexIsUpToDate(state))
        return "新版本已安装，等待重启切换";
    if (status === "updated")
        return "已是最新版";
    return "检查或升级失败";
}
function officialCodexUpdateTone(state) {
    const status = state?.status;
    if (status === "failed")
        return "error";
    if (status === "updated" && officialCodexIsUpToDate(state))
        return "ok";
    return "warn";
}
function officialCodexUpdateStatusLabel(state) {
    const status = state?.status;
    if (status === "checking")
        return "检查中";
    if (status === "disabled")
        return "已关闭";
    if (status === "throttled")
        return "等待下次";
    if (status === "skipped-running")
        return "已跳过";
    if (status === "prepared")
        return "已准备";
    if (status === "repair-pending")
        return "待修复";
    if (officialCodexIsInitialThrottle(state))
        return "待首检";
    if (status === "updated" && !officialCodexIsUpToDate(state))
        return "待重启";
    if (status === "updated")
        return "已完成";
    return "失败";
}
function uninstallRow() {
    const row = actionRow("卸载 codex汉化增强版", "复制卸载命令。完全退出 Codex 后，在终端中运行它。");
    const action = row.querySelector("[data-codexpp-row-actions]");
    action?.appendChild(compactButton("复制命令", () => {
        void electron_1.ipcRenderer
            .invoke("codexpp:copy-text", "node ~/.codex-plusplus/source/packages/installer/dist/cli.js uninstall")
            .catch((e) => plog("copy uninstall command failed", String(e)));
    }));
    return row;
}
function reportBugRow() {
    const row = actionRow("AiOpenTool", "打开 AiOpenTool 获取反馈、支持和工具箱相关信息。");
    const action = row.querySelector("[data-codexpp-row-actions]");
    action?.appendChild(compactButton("打开 AiOpenTool", () => {
        void electron_1.ipcRenderer.invoke("codexpp:open-answer-site");
    }));
    return row;
}
function actionRow(titleText, description) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-col gap-1";
    const title = document.createElement("div");
    title.className = "min-w-0 text-sm text-token-text-primary";
    title.textContent = titleText;
    const desc = document.createElement("div");
    desc.className = "text-token-text-secondary min-w-0 text-sm";
    desc.textContent = description;
    left.appendChild(title);
    left.appendChild(desc);
    row.appendChild(left);
    const actions = document.createElement("div");
    actions.dataset.codexppRowActions = "true";
    actions.className = "flex shrink-0 items-center gap-2";
    row.appendChild(actions);
    return row;
}
function renderTweakStorePage(sectionsWrap, headerActions) {
    const section = document.createElement("section");
    section.className = "flex flex-col gap-4";
    const source = document.createElement("span");
    source.hidden = true;
    source.dataset.codexppStoreSource = "true";
    source.textContent = "正在加载在线插件索引";
    const actions = document.createElement("div");
    actions.className = "flex shrink-0 items-center gap-2";
    const refreshBtn = storeIconButton(refreshIconSvg(), "刷新插件商店", () => {
        refreshBtn.disabled = true;
        updateStoreUpdateBadge(null);
        grid.textContent = "";
        renderTweakStoreGhostGrid(grid);
        refreshTweakStoreGrid(grid, source, refreshBtn, true);
    });
    actions.appendChild(refreshBtn);
    if (headerActions) {
        headerActions.replaceChildren(actions);
    }
    const grid = document.createElement("div");
    grid.dataset.codexppStoreGrid = "true";
    grid.className = "grid gap-4";
    if (state.tweakStore) {
        grid.dataset.codexppStore = JSON.stringify(state.tweakStore);
        renderTweakStoreGrid(grid, source);
    }
    else {
        renderTweakStoreGhostGrid(grid);
    }
    section.appendChild(source);
    section.appendChild(grid);
    sectionsWrap.appendChild(section);
    refreshTweakStoreGrid(grid, source, refreshBtn);
}
function refreshTweakStoreGrid(grid, source, refreshBtn, force = false) {
    void getTweakStore(force)
        .then((store) => {
        grid.dataset.codexppStore = JSON.stringify(store);
        renderTweakStoreGrid(grid, source);
    })
        .catch((e) => {
        grid.dataset.codexppStore = "";
        grid.removeAttribute("aria-busy");
        source.textContent = "在线插件索引不可用";
        updateStoreUpdateBadge(null);
        grid.textContent = "";
        grid.appendChild(storeMessageCard("无法加载插件商店", String(e)));
    })
        .finally(() => {
        if (refreshBtn)
            refreshBtn.disabled = false;
    });
}
function getTweakStore(force = false) {
    if (!force) {
        if (state.tweakStore)
            return Promise.resolve(state.tweakStore);
        if (state.tweakStorePromise)
            return state.tweakStorePromise;
    }
    state.tweakStoreError = null;
    const promise = electron_1.ipcRenderer
        .invoke("codexpp:get-tweak-store")
        .then((store) => {
        state.tweakStore = store;
        return state.tweakStore;
    })
        .catch((e) => {
        state.tweakStoreError = e;
        throw e;
    })
        .finally(() => {
        if (state.tweakStorePromise === promise)
            state.tweakStorePromise = null;
    });
    state.tweakStorePromise = promise;
    return promise;
}
function renderTweakStoreGrid(grid, source) {
    const store = parseStoreDataset(grid);
    if (!store)
        return;
    const entries = store.entries;
    const companions = Array.isArray(store.companions) ? store.companions : [];
    grid.removeAttribute("aria-busy");
    source.textContent = `刷新时间：${new Date(store.fetchedAt).toLocaleString()}`;
    updateStoreUpdateBadge(outdatedInstalledStoreCount(entries));
    grid.textContent = "";
    if (companions.length === 0 && store.entries.length === 0) {
        grid.appendChild(storeMessageCard("暂无插件", "当前没有可安装插件。"));
        return;
    }
    for (const companion of companions)
        grid.appendChild(companionStoreCard(companion));
    for (const entry of entries)
        grid.appendChild(tweakStoreCard(entry));
}
function parseStoreDataset(grid) {
    const raw = grid.dataset.codexppStore;
    if (!raw)
        return null;
    try {
        return JSON.parse(raw);
    }
    catch {
        return null;
    }
}
function tweakStoreCard(entry) {
    const shell = tweakStoreCardShell();
    const { card, left, stack, versions, actions } = shell;
    left.insertBefore(storeAvatar(entry), stack);
    const titleRow = tweakStoreTitleRow();
    const title = document.createElement("div");
    title.className = "min-w-0 text-lg font-semibold leading-7 text-token-foreground";
    title.textContent = storeEntryDisplayName(entry);
    titleRow.appendChild(title);
    titleRow.appendChild(verifiedSafeBadge());
    stack.appendChild(titleRow);
    if (entry.manifest.description) {
        const desc = tweakStoreDescription();
        desc.textContent = storeEntryDisplayDescription(entry) ?? "";
        stack.appendChild(desc);
    }
    stack.appendChild(tweakStoreReadMoreButton(entry.repo));
    versions.appendChild(tweakStoreVersionBadge(entry));
    if (entry.releaseUrl) {
        actions.appendChild(compactButton("版本", () => {
            void electron_1.ipcRenderer.invoke("codexpp:open-external", entry.releaseUrl);
        }));
    }
    const hasUpdate = !!entry.installed && entry.installed.version !== entry.manifest.version;
    if (entry.installed && !hasUpdate) {
        actions.appendChild(storeStatusPill("已安装"));
    }
    else if (entry.platform && !entry.platform.compatible) {
        card.classList.add("opacity-70");
        actions.appendChild(storeStatusPill(platformLockedLabel(entry.platform)));
    }
    else if (entry.runtime && !entry.runtime.compatible) {
        card.classList.add("opacity-70");
        actions.appendChild(storeStatusPill(runtimeLockedLabel(entry.runtime)));
    }
    else {
        const installLabel = entry.installed ? "更新" : "安装";
        if (hasUpdate)
            actions.appendChild(storeStatusPill("有可用更新", "info"));
        const installButton = storeInstallButton(installLabel, (button) => {
            const grid = card.closest("[data-codexpp-store-grid]");
            const source = grid?.parentElement?.querySelector("[data-codexpp-store-source]");
            showStoreButtonLoading(button, entry.installed ? "更新中" : "安装中");
            actions.querySelectorAll("button").forEach((button) => (button.disabled = true));
            void electron_1.ipcRenderer
                .invoke("codexpp:install-store-tweak", entry.id)
                .then(() => {
                showStoreToast(`${storeEntryDisplayName(entry)} 已安装。`);
                showStoreButtonInstalled(button);
                versions.replaceChildren(tweakStoreVersionBadge(entry, entry.manifest.version));
                updateStoreUpdateBadge(Math.max(0, currentStoreUpdateBadgeCount() - 1));
                setTimeout(() => {
                    actions.replaceChildren(storeStatusPill("已安装"));
                    if (grid && source)
                        refreshTweakStoreGrid(grid, source, undefined, true);
                }, 900);
            })
                .catch((e) => {
                resetStoreInstallButton(button, installLabel);
                actions.querySelectorAll("button").forEach((button) => (button.disabled = false));
                showStoreCardMessage(card, String(e.message ?? e));
            });
        });
        actions.appendChild(installButton);
    }
    return card;
}
function companionStoreCard(entry) {
    const shell = tweakStoreCardShell();
    const { card, left, stack, versions, actions } = shell;
    left.insertBefore(companionStoreAvatar(entry), stack);
    const titleRow = tweakStoreTitleRow();
    const title = document.createElement("div");
    title.className = "min-w-0 text-lg font-semibold leading-7 text-token-foreground";
    title.textContent = companionStoreName(entry);
    titleRow.appendChild(title);
    titleRow.appendChild(companionStoreBadge());
    stack.appendChild(titleRow);
    const desc = tweakStoreDescription();
    desc.textContent = entry.description || "";
    stack.appendChild(desc);
    stack.appendChild(companionStoreReadMoreButton(entry.homepage));
    versions.appendChild(companionStoreVersionBadge(entry));
    const opensApp = entry.action !== "install";
    const hasUpdate = !!entry.installedVersion && entry.installedVersion !== entry.version;
    actions.appendChild(storeStatusPill(entry.installedVersion ? (hasUpdate ? "有可用更新" : "已安装") : (opensApp ? "随增强版安装/修复" : "可安装"), hasUpdate ? "info" : undefined));
    if (!opensApp && entry.installedVersion && !hasUpdate) {
        return card;
    }
    const actionLabel = opensApp ? "打开" : (hasUpdate ? "更新" : "安装");
    const actionButton = storeInstallButton(actionLabel, (button) => {
        showStoreButtonLoading(button, opensApp ? "打开中" : (hasUpdate ? "更新中" : "安装中"));
        actions.querySelectorAll("button").forEach((button) => (button.disabled = true));
        void electron_1.ipcRenderer
            .invoke(opensApp ? "codexpp:open-xiaobai-toolbox" : "codexpp:install-companion-plugin", opensApp ? { ensureWindow: true } : entry.id)
            .then((result) => {
            resetStoreInstallButton(button, actionLabel);
            actions.querySelectorAll("button").forEach((button) => (button.disabled = false));
            if (result?.ok === false) {
                showStoreCardMessage(card, result.message || `${companionStoreName(entry)}操作失败。`);
                return;
            }
            if (opensApp) {
                showStoreToast(`${companionStoreName(entry)}已打开。`);
                return;
            }
            versions.replaceChildren(companionStoreVersionBadge({ ...entry, installedVersion: result?.version || entry.version }));
            actions.replaceChildren(storeStatusPill("已安装"));
            showStoreToast(`${companionStoreName(entry)}已安装，请新建任务后使用。`);
        })
            .catch((e) => {
            resetStoreInstallButton(button, actionLabel);
            actions.querySelectorAll("button").forEach((button) => (button.disabled = false));
            showStoreCardMessage(card, String(e.message ?? e));
        });
    });
    actions.appendChild(actionButton);
    return card;
}
function platformLockedLabel(platform) {
    const supported = platform.supported ?? [];
    if (supported.includes("win32"))
        return "仅 Windows";
    if (supported.includes("darwin"))
        return "仅 macOS";
    if (supported.includes("linux"))
        return "仅 Linux";
    return "不可用";
}
function runtimeLockedLabel(runtime) {
    return runtime.required ? `需要 codex汉化增强版 ${runtime.required}` : "需要更新版本的 codex汉化增强版";
}
function showStoreCardMessage(card, message) {
    card.querySelector("[data-codexpp-store-card-message]")?.remove();
    const notice = document.createElement("div");
    notice.dataset.codexppStoreCardMessage = "true";
    notice.className =
        "rounded-lg border border-token-border/50 bg-token-foreground/5 px-3 py-2 text-sm leading-5 text-token-description-foreground";
    notice.textContent = message;
    const actions = card.lastElementChild;
    if (actions)
        card.insertBefore(notice, actions);
    else
        card.appendChild(notice);
}
function tweakStoreCardShell() {
    const card = document.createElement("div");
    card.className =
        "border-token-border/40 flex min-h-[190px] flex-col justify-between gap-4 rounded-2xl border p-4 transition-colors hover:bg-token-foreground/5";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-1 items-start gap-3";
    const stack = document.createElement("div");
    stack.className = "flex min-w-0 flex-1 flex-col gap-2";
    left.appendChild(stack);
    card.appendChild(left);
    const footer = document.createElement("div");
    footer.className = "mt-auto flex min-w-0 flex-wrap items-center justify-between gap-2";
    const versions = document.createElement("div");
    versions.className = "flex min-w-0 flex-1 items-center gap-2";
    footer.appendChild(versions);
    const actions = document.createElement("div");
    actions.className = "flex shrink-0 items-center justify-end gap-2";
    footer.appendChild(actions);
    card.appendChild(footer);
    return { card, left, stack, versions, actions };
}
function tweakStoreTitleRow() {
    const titleRow = document.createElement("div");
    titleRow.className = "flex min-w-0 items-start justify-between gap-3";
    return titleRow;
}
function tweakStoreDescription() {
    const desc = document.createElement("div");
    desc.className = "line-clamp-3 min-w-0 text-sm leading-5 text-token-text-secondary";
    return desc;
}
function tweakStoreReadMoreButton(repo) {
    const readMore = document.createElement("button");
    readMore.type = "button";
    readMore.className =
        "inline-flex w-fit items-center gap-1 text-sm font-medium text-token-text-link-foreground hover:underline";
    readMore.innerHTML =
        `查看详情` +
            `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">` +
            `<path d="M6 3.5h6.5V10M12.25 3.75 4 12" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"/>` +
            `</svg>`;
    readMore.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        void electron_1.ipcRenderer.invoke("codexpp:open-external", `https://github.com/${repo}`);
    });
    return readMore;
}
function renderTweakStoreGhostGrid(grid) {
    grid.setAttribute("aria-busy", "true");
    grid.textContent = "";
    grid.appendChild(tweakStoreGhostCard());
}
function tweakStoreGhostCard() {
    const { card, left, stack, versions, actions } = tweakStoreCardShell();
    card.classList.add("pointer-events-none");
    card.setAttribute("aria-hidden", "true");
    left.insertBefore(storeAvatarGhost(), stack);
    const titleRow = tweakStoreTitleRow();
    const title = document.createElement("div");
    title.className = "min-w-0 text-lg font-semibold leading-7 text-token-foreground";
    title.appendChild(ghostBlock("my-1 h-5 w-44 rounded-md"));
    titleRow.appendChild(title);
    titleRow.appendChild(verifiedSafeGhostBadge());
    stack.appendChild(titleRow);
    const desc = tweakStoreDescription();
    desc.appendChild(ghostBlock("mt-1 h-3 w-full rounded"));
    desc.appendChild(ghostBlock("mt-2 h-3 w-11/12 rounded"));
    desc.appendChild(ghostBlock("mt-2 h-3 w-7/12 rounded"));
    stack.appendChild(desc);
    const readMore = tweakStoreReadMoreButton("");
    readMore.replaceChildren(ghostBlock("h-5 w-24 rounded"));
    stack.appendChild(readMore);
    versions.appendChild(storeVersionGhostBadge());
    actions.appendChild(storeStatusGhostPill());
    return card;
}
function storeAvatarGhost() {
    const avatar = document.createElement("div");
    avatar.className =
        "flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-token-border-default bg-transparent text-token-description-foreground";
    avatar.appendChild(ghostBlock("h-full w-full"));
    return avatar;
}
function verifiedSafeGhostBadge() {
    const badge = verifiedSafeBadge();
    badge.replaceChildren(ghostBlock("h-[13px] w-[13px] rounded-sm"), ghostBlock("h-3 w-20 rounded"));
    return badge;
}
function storeStatusGhostPill() {
    const pill = storeStatusPill("已安装");
    pill.classList.add("animate-pulse");
    pill.style.color = "transparent";
    return pill;
}
function storeVersionGhostBadge() {
    const badge = storeVersionBadgeShell(false);
    badge.appendChild(ghostBlock("h-3 w-36 rounded"));
    return badge;
}
function ghostBlock(className) {
    const block = document.createElement("div");
    block.className = `animate-pulse bg-token-foreground/10 ${className}`;
    block.setAttribute("aria-hidden", "true");
    return block;
}
function storeAvatar(entry) {
    const avatar = document.createElement("div");
    avatar.className =
        "flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-token-border-default bg-transparent text-token-description-foreground";
    const initial = (entry.manifest.name?.[0] ?? "?").toUpperCase();
    const fallback = document.createElement("span");
    fallback.textContent = initial;
    avatar.appendChild(fallback);
    const iconUrl = storeEntryIconUrl(entry);
    if (iconUrl) {
        const img = document.createElement("img");
        img.alt = "";
        img.className = "h-full w-full object-cover";
        img.style.display = "none";
        img.addEventListener("load", () => {
            fallback.remove();
            img.style.display = "";
        });
        img.addEventListener("error", () => {
            img.remove();
        });
        img.src = iconUrl;
        avatar.appendChild(img);
    }
    return avatar;
}
function companionStoreAvatar(entry) {
    const avatar = document.createElement("div");
    avatar.className =
        "flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-blue-500/30 bg-blue-500/10 text-sm font-semibold text-blue-500";
    avatar.textContent = companionStoreName(entry).slice(0, 1) || "小";
    return avatar;
}
function companionStoreName(entry) {
    return typeof entry.name === "string" && entry.name.trim() ? entry.name.trim() : "小白AI工具箱";
}
function companionStoreBadge() {
    const badge = verifiedSafeBadge();
    const label = badge.querySelector("span");
    if (label)
        label.textContent = "内置插件";
    return badge;
}
function companionStoreReadMoreButton(homepage) {
    const readMore = document.createElement("button");
    readMore.type = "button";
    readMore.className =
        "inline-flex w-fit items-center gap-1 text-sm font-medium text-token-text-link-foreground hover:underline";
    readMore.innerHTML =
        `查看详情` +
            `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">` +
            `<path d="M6 3.5h6.5V10M12.25 3.75 4 12" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"/>` +
            `</svg>`;
    readMore.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        void electron_1.ipcRenderer.invoke("codexpp:open-external", homepage || "https://example.invalid/");
    });
    return readMore;
}
function companionStoreVersionBadge(entry) {
    const installed = typeof entry.installedVersion === "string" && entry.installedVersion.trim()
        ? entry.installedVersion.trim()
        : null;
    const bundled = typeof entry.version === "string" && entry.version.trim() ? entry.version.trim() : "unknown";
    const badge = storeVersionBadgeShell(false);
    const label = document.createElement("span");
    label.className = "truncate";
    label.textContent = installed ? `已安装 v${installed} · 内置 v${bundled}` : `内置 v${bundled}`;
    badge.title = installed ? `已安装版本 ${installed}。内置插件版本 ${bundled}。` : `内置插件版本 ${bundled}。`;
    badge.appendChild(label);
    return badge;
}
function storeEntryIconUrl(entry) {
    const iconUrl = entry.manifest.iconUrl?.trim();
    if (!iconUrl)
        return null;
    if (/^(https?:|data:)/i.test(iconUrl))
        return iconUrl;
    const rel = iconUrl.replace(/^\.?\//, "");
    if (!rel || rel.startsWith("../"))
        return null;
    return `https://raw.githubusercontent.com/${entry.repo}/${entry.approvedCommitSha}/${rel}`;
}
function sidebarUpdatePillButton() {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.dataset.codexppSidebarUpdate = "true";
    btn.className =
        "user-select-none no-drag cursor-interaction inline-flex shrink-0 items-center justify-center whitespace-nowrap";
    Object.assign(btn.style, {
        display: "none",
        height: "20px",
        borderRadius: "9999px",
        border: "0",
        background: "#0A84FF",
        color: "#FFFFFF",
        padding: "0 8px",
        fontSize: "10px",
        fontWeight: "700",
        lineHeight: "20px",
        letterSpacing: "0",
        textTransform: "none",
        boxShadow: "0 1px 2px rgba(0, 0, 0, 0.18)",
    });
    btn.textContent = "更新";
    btn.title = "打开 codex汉化增强版 更新";
    btn.addEventListener("mouseenter", () => {
        btn.style.background = "#0071E3";
    });
    btn.addEventListener("mouseleave", () => {
        btn.style.background = "#0A84FF";
    });
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        activatePage({ kind: "config" });
    });
    return btn;
}
function refreshSidebarCodexPlusPlusUpdateButton(force = false) {
    const btn = state.codexPlusPlusUpdateButton;
    if (!btn)
        return;
    void electron_1.ipcRenderer
        .invoke("codexpp:check-codexpp-update", force)
        .then((check) => setSidebarCodexPlusPlusUpdateButton(check))
        .catch((e) => {
        plog("codex汉化增强版 sidebar release check failed", String(e));
        setSidebarCodexPlusPlusUpdateButton(null);
    });
}
function setSidebarCodexPlusPlusUpdateButton(check) {
    const btn = state.codexPlusPlusUpdateButton;
    if (!btn)
        return;
    const updateAvailable = check?.updateAvailable === true;
    btn.style.display = updateAvailable ? "inline-flex" : "none";
    btn.hidden = !updateAvailable;
    delete btn.dataset.codexppReleaseUrl;
    btn.title =
        updateAvailable && check?.latestVersion
            ? `查看 codex汉化增强版 ${check.latestVersion} 更新设置`
            : "查看 codex汉化增强版 更新设置";
}
function updateStoreUpdateBadge(count) {
    const badge = document.querySelector("[data-codexpp-store-update-badge]");
    if (!badge)
        return;
    badge.dataset.codexppStoreUpdateCount = count === null ? "" : String(count);
    applyStoreUpdateBadgeStyle(badge, count);
    badge.hidden = count === null || count <= 0;
    badge.textContent = count && count > 0 ? String(count) : "";
    badge.title =
        count && count > 0
            ? `${count} 个已安装插件可以更新`
            : "已安装插件均为最新";
}
function applyStoreUpdateBadgeStyle(badge, count) {
    const hasUpdates = !!count && count > 0;
    Object.assign(badge.style, {
        minWidth: "24px",
        height: "20px",
        borderRadius: "9999px",
        border: "0",
        background: hasUpdates ? "#0A84FF" : "transparent",
        color: "#FFFFFF",
        padding: "0 7px",
        fontSize: "12px",
        fontWeight: "700",
        lineHeight: "20px",
        letterSpacing: "0",
        boxShadow: hasUpdates ? "0 1px 2px rgba(0, 0, 0, 0.22)" : "none",
    });
}
function currentStoreUpdateBadgeCount() {
    const badge = document.querySelector("[data-codexpp-store-update-badge]");
    const raw = badge?.dataset.codexppStoreUpdateCount;
    const parsed = raw ? Number(raw) : 0;
    return Number.isFinite(parsed) ? parsed : 0;
}
function outdatedInstalledStoreCount(entries) {
    return entries.filter((entry) => !!entry.installed && entry.installed.version !== entry.manifest.version).length;
}
function storeToolbarButton(label, onClick, variant = "secondary") {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
        variant === "primary"
            ? "border-token-border user-select-none no-drag cursor-interaction flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border border-token-border bg-token-bg-fog px-2 py-0 text-sm text-token-button-tertiary-foreground enabled:hover:bg-token-list-hover-background disabled:cursor-not-allowed disabled:opacity-40"
            : "border-token-border user-select-none no-drag cursor-interaction flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border border-transparent bg-token-foreground/5 px-2 py-0 text-sm text-token-foreground enabled:hover:bg-token-foreground/10 disabled:cursor-not-allowed disabled:opacity-40";
    btn.textContent = label;
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        onClick();
    });
    return btn;
}
function storeIconButton(iconSvg, label, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
        "border-token-border user-select-none no-drag cursor-interaction flex h-8 w-8 items-center justify-center rounded-lg border border-transparent bg-token-foreground/5 p-0 text-token-foreground enabled:hover:bg-token-foreground/10 disabled:cursor-not-allowed disabled:opacity-40";
    btn.innerHTML = iconSvg;
    btn.setAttribute("aria-label", label);
    btn.title = label;
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        onClick();
    });
    return btn;
}
function refreshIconSvg() {
    return (`<svg width="18" height="18" viewBox="0 0 20 20" fill="none" class="icon-xs" aria-hidden="true">` +
        `<path d="M4.4 9.35A5.65 5.65 0 0 1 14 5.3L15.75 7M15.75 3.75V7h-3.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>` +
        `<path d="M15.6 10.65A5.65 5.65 0 0 1 6 14.7L4.25 13M4.25 16.25V13H7.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>` +
        `</svg>`);
}
function verifiedSafeBadge() {
    const badge = document.createElement("span");
    badge.className =
        "inline-flex h-6 shrink-0 items-center gap-1.5 rounded-md border border-token-border/30 bg-transparent px-2 text-xs font-medium text-token-description-foreground";
    badge.innerHTML =
        `<svg width="13" height="13" viewBox="0 0 14 14" fill="none" class="text-blue-500" aria-hidden="true">` +
            `<path d="M7 1.75 11.25 3.4v3.2c0 2.6-1.65 4.25-4.25 5.4-2.6-1.15-4.25-2.8-4.25-5.4V3.4L7 1.75Z" stroke="currentColor" stroke-width="1.15" stroke-linejoin="round"/>` +
            `<path d="M4.85 7.05 6.3 8.45l2.85-3.05" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round"/>` +
            `</svg>` +
            `<span>已安全审核</span>`;
    return badge;
}
function tweakStoreVersionBadge(entry, installedOverride) {
    const installed = installedOverride ?? entry.installed?.version ?? null;
    const latest = entry.manifest.version;
    const hasUpdate = !!installed && installed !== latest;
    const badge = storeVersionBadgeShell(hasUpdate);
    const label = document.createElement("span");
    label.className = "truncate";
    label.textContent = installed
        ? `已安装 v${installed} · 最新 v${latest}`
        : `最新 v${latest}`;
    badge.title = installed
        ? `已安装版本 ${installed}。最新审核版本 ${latest}。`
        : `最新审核版本 ${latest}。`;
    badge.appendChild(label);
    return badge;
}
function storeVersionBadgeShell(hasUpdate) {
    const badge = document.createElement("span");
    badge.className = [
        "inline-flex h-8 min-w-0 max-w-full items-center rounded-lg border px-2.5 text-xs font-medium",
        hasUpdate
            ? "border-blue-500/30 bg-blue-500/10 text-token-foreground"
            : "border-token-border/40 bg-token-foreground/5 text-token-description-foreground",
    ].join(" ");
    return badge;
}
function storeStatusPill(label, tone = "neutral") {
    const pill = document.createElement("span");
    pill.className = [
        "inline-flex h-8 items-center justify-center whitespace-nowrap rounded-lg px-3 text-sm font-medium",
        tone === "info"
            ? "border border-blue-500/30 bg-blue-500/10 text-token-foreground"
            : "bg-token-foreground/5 text-token-description-foreground",
    ].join(" ");
    pill.textContent = label;
    return pill;
}
function storeInstallButton(label, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
        storeInstallButtonClass();
    btn.textContent = label;
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        onClick(btn);
    });
    return btn;
}
function storeInstallButtonClass(extra = "") {
    return [
        "border-token-border user-select-none no-drag cursor-interaction flex h-8 min-w-[82px] items-center justify-center gap-1.5 whitespace-nowrap rounded-lg border border-blue-500/40 bg-blue-500 px-3 py-0 text-sm font-medium text-token-foreground shadow-sm transition-colors enabled:hover:bg-blue-600 disabled:cursor-not-allowed disabled:opacity-80",
        extra,
    ].filter(Boolean).join(" ");
}
function showStoreButtonLoading(button, label) {
    button.className = storeInstallButtonClass();
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
    button.innerHTML =
        `<svg class="animate-spin" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">` +
            `<circle cx="8" cy="8" r="5.5" stroke="currentColor" stroke-width="2" opacity=".25"/>` +
            `<path d="M13.5 8A5.5 5.5 0 0 0 8 2.5" stroke="currentColor" stroke-width="2" stroke-linecap="round"/>` +
            `</svg>` +
            `<span>${label}</span>`;
}
function showStoreButtonInstalled(button) {
    button.className = storeInstallButtonClass("border-blue-500 bg-blue-500");
    button.disabled = true;
    button.removeAttribute("aria-busy");
    button.innerHTML =
        `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">` +
            `<path d="M3.75 8.15 6.65 11 12.25 5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>` +
            `</svg>` +
            `<span>已安装</span>`;
}
function resetStoreInstallButton(button, label) {
    button.className = storeInstallButtonClass();
    button.disabled = false;
    button.removeAttribute("aria-busy");
    button.textContent = label;
}
function showStoreToast(message) {
    let host = document.querySelector("[data-codexpp-store-toast-host]");
    if (!host) {
        host = document.createElement("div");
        host.dataset.codexppStoreToastHost = "true";
        host.className = "pointer-events-none fixed bottom-5 right-5 z-[9999] flex flex-col items-end gap-2";
        document.body.appendChild(host);
    }
    const toast = document.createElement("div");
    toast.className =
        "translate-y-2 rounded-xl border border-token-border/50 bg-token-main-surface-primary px-3 py-2 text-sm font-medium text-token-foreground opacity-0 shadow-lg transition-all duration-200";
    toast.textContent = message;
    host.appendChild(toast);
    requestAnimationFrame(() => {
        toast.classList.remove("translate-y-2", "opacity-0");
    });
    setTimeout(() => {
        toast.classList.add("translate-y-2", "opacity-0");
        setTimeout(() => {
            toast.remove();
            if (host && host.childElementCount === 0)
                host.remove();
        }, 220);
    }, 2600);
}
function storeMessageCard(title, description) {
    const card = document.createElement("div");
    card.className =
        "border-token-border/40 flex min-h-[84px] flex-col justify-center gap-1 rounded-2xl border p-4 text-sm";
    const t = document.createElement("div");
    t.className = "font-medium text-token-text-primary";
    t.textContent = title;
    card.appendChild(t);
    if (description) {
        const d = document.createElement("div");
        d.className = "text-token-text-secondary";
        d.textContent = description;
        card.appendChild(d);
    }
    return card;
}
function shortSha(value) {
    return value.slice(0, 7);
}
function renderTweaksPage(sectionsWrap) {
    const openBtn = openInPlaceButton("打开插件文件夹", () => {
        void electron_1.ipcRenderer.invoke("codexpp:reveal", tweaksPath());
    });
    const reloadBtn = openInPlaceButton("强制重载", () => {
        // Full page refresh — same as DevTools Cmd-R / our CDP Page.reload.
        // Main re-discovers tweaks first so the new renderer comes up with a
        // fresh tweak set; then location.reload restarts the renderer so the
        // preload re-initializes against it.
        void electron_1.ipcRenderer
            .invoke("codexpp:reload-tweaks")
            .catch((e) => plog("force reload (main) failed", String(e)))
            .finally(() => {
            location.reload();
        });
    });
    // Drop the diagonal-arrow icon from the reload button — it implies "open
    // out of app" which doesn't fit. Replace its trailing svg with a refresh.
    const reloadSvg = reloadBtn.querySelector("svg");
    if (reloadSvg) {
        reloadSvg.outerHTML =
            `<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-2xs" aria-hidden="true">` +
                `<path d="M4 10a6 6 0 0 1 10.24-4.24L16 7.5M16 4v3.5h-3.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>` +
                `<path d="M16 10a6 6 0 0 1-10.24 4.24L4 12.5M4 16v-3.5h3.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>` +
                `</svg>`;
    }
    const trailing = document.createElement("div");
    trailing.className = "flex items-center gap-2";
    trailing.appendChild(reloadBtn);
    trailing.appendChild(openBtn);
    if (state.listedTweaks.length === 0) {
        const section = document.createElement("section");
        section.className = "flex flex-col gap-2";
        section.appendChild(sectionTitle("已安装插件", trailing));
        const card = roundedCard();
        card.appendChild(rowSimple("尚未安装插件", `把插件文件夹放入 ${tweaksPath()}，然后重载。`));
        section.appendChild(card);
        sectionsWrap.appendChild(section);
        return;
    }
    // Group registered SettingsSections by tweak id (prefix split at ":").
    const sectionsByTweak = new Map();
    for (const s of state.sections.values()) {
        const tweakId = s.id.split(":")[0];
        if (!sectionsByTweak.has(tweakId))
            sectionsByTweak.set(tweakId, []);
        sectionsByTweak.get(tweakId).push(s);
    }
    const pagesByTweak = new Map();
    for (const p of state.pages.values()) {
        if (!pagesByTweak.has(p.tweakId))
            pagesByTweak.set(p.tweakId, []);
        pagesByTweak.get(p.tweakId).push(p);
    }
    const wrap = document.createElement("section");
    wrap.className = "flex flex-col gap-2";
    wrap.appendChild(sectionTitle("已安装插件", trailing));
    const card = roundedCard();
    for (const t of state.listedTweaks) {
        card.appendChild(tweakRow(t, sectionsByTweak.get(t.manifest.id) ?? [], pagesByTweak.get(t.manifest.id) ?? []));
    }
    wrap.appendChild(card);
    sectionsWrap.appendChild(wrap);
}
function tweakRow(t, sections, pages) {
    const m = t.manifest;
    // Outer cell wraps the header row + (optional) nested sections so the
    // parent card's divider stays between *tweaks*, not between header and
    // body of the same tweak.
    const cell = document.createElement("div");
    cell.className = "flex flex-col";
    if (!t.enabled)
        cell.style.opacity = "0.7";
    const header = document.createElement("div");
    header.className = "flex items-start justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 flex-1 items-start gap-3";
    // ── Avatar ─────────────────────────────────────────────────────────────
    const avatar = document.createElement("div");
    avatar.className =
        "flex shrink-0 items-center justify-center rounded-md border border-token-border overflow-hidden text-token-text-secondary";
    avatar.style.width = "56px";
    avatar.style.height = "56px";
    avatar.style.backgroundColor = "var(--color-token-bg-fog, transparent)";
    if (m.iconUrl) {
        const img = document.createElement("img");
        img.alt = "";
        img.className = "size-full object-contain";
        // Initial: show fallback initial in case the icon fails to load.
        const initial = (m.name?.[0] ?? "?").toUpperCase();
        const fallback = document.createElement("span");
        fallback.className = "text-xl font-medium";
        fallback.textContent = initial;
        avatar.appendChild(fallback);
        img.style.display = "none";
        img.addEventListener("load", () => {
            fallback.remove();
            img.style.display = "";
        });
        img.addEventListener("error", () => {
            img.remove();
        });
        void resolveIconUrl(m.iconUrl, t.dir).then((url) => {
            if (url)
                img.src = url;
            else
                img.remove();
        });
        avatar.appendChild(img);
    }
    else {
        const initial = (m.name?.[0] ?? "?").toUpperCase();
        const span = document.createElement("span");
        span.className = "text-xl font-medium";
        span.textContent = initial;
        avatar.appendChild(span);
    }
    left.appendChild(avatar);
    // ── Text stack ────────────────────────────────────────────────────────
    const stack = document.createElement("div");
    stack.className = "flex min-w-0 flex-col gap-0.5";
    const titleRow = document.createElement("div");
    titleRow.className = "flex items-center gap-2";
    const name = document.createElement("div");
    name.className = "min-w-0 text-sm font-medium text-token-text-primary";
    name.textContent = tweakDisplayName(m);
    titleRow.appendChild(name);
    if (m.version) {
        const ver = document.createElement("span");
        ver.className =
            "text-token-text-secondary text-xs font-normal tabular-nums";
        ver.textContent = `v${m.version}`;
        titleRow.appendChild(ver);
    }
    if (t.update?.updateAvailable) {
        const badge = document.createElement("span");
        badge.className =
            "rounded-full border border-token-border bg-token-foreground/5 px-2 py-0.5 text-[11px] font-medium text-token-text-primary";
        badge.textContent = "有可用更新";
        titleRow.appendChild(badge);
    }
    stack.appendChild(titleRow);
    if (m.description) {
        const desc = document.createElement("div");
        desc.className = "text-token-text-secondary min-w-0 text-sm";
        desc.textContent = tweakDisplayDescription(m) ?? "";
        stack.appendChild(desc);
    }
    const meta = document.createElement("div");
    meta.className = "flex items-center gap-2 text-xs text-token-text-secondary";
    const authorEl = renderAuthor(m.author);
    if (authorEl)
        meta.appendChild(authorEl);
    if (m.githubRepo) {
        if (meta.children.length > 0)
            meta.appendChild(dot());
        const repo = document.createElement("button");
        repo.type = "button";
        repo.className = "inline-flex text-token-text-link-foreground hover:underline";
        repo.textContent = m.githubRepo;
        repo.addEventListener("click", (e) => {
            e.preventDefault();
            e.stopPropagation();
            void electron_1.ipcRenderer.invoke("codexpp:open-external", `https://github.com/${m.githubRepo}`);
        });
        meta.appendChild(repo);
    }
    if (m.homepage) {
        if (meta.children.length > 0)
            meta.appendChild(dot());
        const link = document.createElement("a");
        link.href = m.homepage;
        link.target = "_blank";
        link.rel = "noreferrer";
        link.className = "inline-flex text-token-text-link-foreground hover:underline";
        link.textContent = "主页";
        meta.appendChild(link);
    }
    if (meta.children.length > 0)
        stack.appendChild(meta);
    // Tags row (if any) — small pill chips below the meta line.
    if (m.tags && m.tags.length > 0) {
        const tagsRow = document.createElement("div");
        tagsRow.className = "flex flex-wrap items-center gap-1 pt-0.5";
        for (const tag of m.tags) {
            const pill = document.createElement("span");
            pill.className =
                "rounded-full border border-token-border bg-token-foreground/5 px-2 py-0.5 text-[11px] text-token-text-secondary";
            pill.textContent = tag;
            tagsRow.appendChild(pill);
        }
        stack.appendChild(tagsRow);
    }
    left.appendChild(stack);
    header.appendChild(left);
    // ── Toggle ────────────────────────────────────────────────────────────
    const right = document.createElement("div");
    right.className = "flex shrink-0 items-center gap-2 pt-0.5";
    if (t.enabled && pages.length > 0) {
        const configureBtn = compactButton("配置", () => {
            activatePage({ kind: "registered", id: pages[0].id });
        });
        configureBtn.title = pages.length === 1
            ? `打开 ${pages[0].page.title}`
            : `打开 ${pages.map((p) => p.page.title).join(", ")}`;
        right.appendChild(configureBtn);
    }
    if (t.update?.updateAvailable && t.update.releaseUrl) {
        right.appendChild(compactButton("查看版本", () => {
            void electron_1.ipcRenderer.invoke("codexpp:open-external", t.update.releaseUrl);
        }));
    }
    right.appendChild(switchControl(t.enabled, async (next) => {
        await electron_1.ipcRenderer.invoke("codexpp:set-tweak-enabled", m.id, next);
        // The main process broadcasts a reload which will re-fetch the list
        // and re-render. We don't optimistically toggle to avoid drift.
    }));
    header.appendChild(right);
    cell.appendChild(header);
    // If the tweak is enabled and registered settings sections, render those
    // bodies as nested rows beneath the header inside the same cell.
    if (t.enabled && sections.length > 0) {
        const nested = document.createElement("div");
        nested.className =
            "flex flex-col divide-y-[0.5px] divide-token-border border-t-[0.5px] border-token-border";
        for (const s of sections) {
            const body = document.createElement("div");
            body.className = "p-3";
            try {
                s.render(body);
            }
            catch (e) {
                body.textContent = `渲染插件设置区域出错：${e.message}`;
            }
            nested.appendChild(body);
        }
        cell.appendChild(nested);
    }
    return cell;
}
function renderAuthor(author) {
    if (!author)
        return null;
    const wrap = document.createElement("span");
    wrap.className = "inline-flex items-center gap-1";
    if (typeof author === "string") {
        wrap.textContent = `作者：${author}`;
        return wrap;
    }
    wrap.appendChild(document.createTextNode("作者："));
    if (author.url) {
        const a = document.createElement("a");
        a.href = author.url;
        a.target = "_blank";
        a.rel = "noreferrer";
        a.className = "inline-flex text-token-text-link-foreground hover:underline";
        a.textContent = author.name;
        wrap.appendChild(a);
    }
    else {
        const span = document.createElement("span");
        span.textContent = author.name;
        wrap.appendChild(span);
    }
    return wrap;
}
// ───────────────────────────────────────────────────────────── components ──
/** The full panel shell (toolbar + scroll + heading + sections wrap). */
function panelShell(title, subtitle, options) {
    const outer = document.createElement("div");
    outer.className = "main-surface flex h-full min-h-0 flex-col";
    const toolbar = document.createElement("div");
    toolbar.className =
        "draggable flex items-center px-panel electron:h-toolbar extension:h-toolbar-sm";
    outer.appendChild(toolbar);
    const scroll = document.createElement("div");
    scroll.className = "flex-1 overflow-y-auto p-panel";
    outer.appendChild(scroll);
    const inner = document.createElement("div");
    inner.className =
        options?.wide
            ? "mx-auto flex w-full max-w-5xl flex-col electron:min-w-[calc(320px*var(--codex-window-zoom))]"
            : "mx-auto flex w-full flex-col max-w-2xl electron:min-w-[calc(320px*var(--codex-window-zoom))]";
    scroll.appendChild(inner);
    const headerWrap = document.createElement("div");
    headerWrap.className = "flex items-center justify-between gap-3 pb-panel";
    const headerInner = document.createElement("div");
    headerInner.className = "flex min-w-0 flex-1 flex-col gap-1.5 pb-panel";
    const titleLine = document.createElement("div");
    titleLine.className = "flex min-w-0 items-center gap-2";
    const heading = document.createElement("div");
    heading.className = "electron:heading-lg heading-base truncate";
    heading.textContent = title;
    titleLine.appendChild(heading);
    const headerTitleActions = document.createElement("div");
    headerTitleActions.className = "flex shrink-0 items-center gap-2";
    titleLine.appendChild(headerTitleActions);
    headerInner.appendChild(titleLine);
    let subtitleElement;
    if (subtitle) {
        const sub = document.createElement("div");
        sub.className = "text-token-text-secondary text-sm";
        sub.textContent = subtitle;
        headerInner.appendChild(sub);
        subtitleElement = sub;
    }
    headerWrap.appendChild(headerInner);
    const headerActions = document.createElement("div");
    headerActions.className = "flex shrink-0 items-center gap-2";
    headerWrap.appendChild(headerActions);
    inner.appendChild(headerWrap);
    const sectionsWrap = document.createElement("div");
    sectionsWrap.className = "flex flex-col gap-[var(--padding-panel)]";
    inner.appendChild(sectionsWrap);
    return { outer, sectionsWrap, subtitle: subtitleElement, headerActions, headerTitleActions };
}
function sectionTitle(text, trailing) {
    const titleRow = document.createElement("div");
    titleRow.className =
        "flex h-toolbar items-center justify-between gap-2 px-0 py-0";
    const titleInner = document.createElement("div");
    titleInner.className = "flex min-w-0 flex-1 flex-col gap-1";
    const t = document.createElement("div");
    t.className = "text-base font-medium text-token-text-primary";
    t.textContent = text;
    titleInner.appendChild(t);
    titleRow.appendChild(titleInner);
    if (trailing) {
        const right = document.createElement("div");
        right.className = "flex items-center gap-2";
        right.appendChild(trailing);
        titleRow.appendChild(right);
    }
    return titleRow;
}
/**
 * Codex's "Open config.toml"-style trailing button: ghost border, muted
 * label, top-right diagonal arrow icon. Markup mirrors Configuration panel.
 */
function openInPlaceButton(label, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
        "border-token-border user-select-none no-drag cursor-interaction flex items-center gap-1 border whitespace-nowrap focus:outline-none disabled:cursor-not-allowed disabled:opacity-40 rounded-lg text-token-description-foreground enabled:hover:bg-token-list-hover-background data-[state=open]:bg-token-list-hover-background border-transparent h-token-button-composer px-2 py-0 text-base leading-[18px]";
    btn.innerHTML =
        `${label}` +
            `<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-2xs" aria-hidden="true">` +
            `<path d="M14.3349 13.3301V6.60645L5.47065 15.4707C5.21095 15.7304 4.78895 15.7304 4.52925 15.4707C4.26955 15.211 4.26955 14.789 4.52925 14.5293L13.3935 5.66504H6.66011C6.29284 5.66504 5.99507 5.36727 5.99507 5C5.99507 4.63273 6.29284 4.33496 6.66011 4.33496H14.9999L15.1337 4.34863C15.4369 4.41057 15.665 4.67857 15.665 5V13.3301C15.6649 13.6973 15.3672 13.9951 14.9999 13.9951C14.6327 13.9951 14.335 13.6973 14.3349 13.3301Z" fill="currentColor"></path>` +
            `</svg>`;
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        onClick();
    });
    return btn;
}
function compactButton(label, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className =
        "border-token-border user-select-none no-drag cursor-interaction inline-flex h-8 items-center whitespace-nowrap rounded-lg border px-2 text-sm text-token-text-primary enabled:hover:bg-token-list-hover-background disabled:cursor-not-allowed disabled:opacity-40";
    btn.textContent = label;
    btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        onClick();
    });
    return btn;
}
function roundedCard() {
    const card = document.createElement("div");
    card.className =
        "border-token-border flex flex-col divide-y-[0.5px] divide-token-border rounded-lg border";
    card.setAttribute("style", "background-color: var(--color-background-panel, var(--color-token-bg-fog));");
    return card;
}
function rowSimple(title, description) {
    const row = document.createElement("div");
    row.className = "flex items-center justify-between gap-4 p-3";
    const left = document.createElement("div");
    left.className = "flex min-w-0 items-center gap-3";
    const stack = document.createElement("div");
    stack.className = "flex min-w-0 flex-col gap-1";
    if (title) {
        const t = document.createElement("div");
        t.className = "min-w-0 text-sm text-token-text-primary";
        t.textContent = title;
        stack.appendChild(t);
    }
    if (description) {
        const d = document.createElement("div");
        d.className = "text-token-text-secondary min-w-0 text-sm";
        d.textContent = description;
        stack.appendChild(d);
    }
    left.appendChild(stack);
    row.appendChild(left);
    return row;
}
/**
 * Codex-styled toggle switch. Markup mirrors the General > Permissions row
 * switch we captured: outer button (role=switch), inner pill, sliding knob.
 */
function switchControl(initial, onChange, requireTrusted = false) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.setAttribute("role", "switch");
    // Do not rely on the official renderer shipping Tailwind's h-5/w-8 and
    // h-4/w-4 utilities. 26.810 removed those generated classes, which made
    // every enhanced empty-span switch collapse to 0x0 even though its state
    // and IPC handler were still healthy.
    Object.assign(btn.style, {
        alignItems: "center",
        background: "transparent",
        border: "0",
        cursor: "pointer",
        display: "inline-flex",
        flexShrink: "0",
        height: "20px",
        justifyContent: "center",
        minHeight: "20px",
        minWidth: "32px",
        padding: "0",
        width: "32px",
    });
    const pill = document.createElement("span");
    const knob = document.createElement("span");
    knob.className =
        "rounded-full border border-[color:var(--gray-0)] bg-[color:var(--gray-0)] shadow-sm transition-transform duration-200 ease-out h-4 w-4";
    Object.assign(knob.style, {
        backgroundColor: "var(--gray-0, #ffffff)",
        borderRadius: "9999px",
        boxShadow: "0 1px 2px rgba(0, 0, 0, 0.24)",
        display: "block",
        flexShrink: "0",
        height: "16px",
        width: "16px",
    });
    pill.appendChild(knob);
    const apply = (on) => {
        btn.setAttribute("aria-checked", String(on));
        btn.dataset.state = on ? "checked" : "unchecked";
        btn.className =
            "inline-flex items-center text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-token-focus-border focus-visible:rounded-full cursor-interaction";
        pill.className = `relative inline-flex shrink-0 items-center rounded-full transition-colors duration-200 ease-out h-5 w-8 ${on ? "bg-token-charts-blue" : "bg-token-foreground/20"}`;
        Object.assign(pill.style, {
            alignItems: "center",
            backgroundColor: on
                ? "var(--color-token-charts-blue, var(--blue-500, #0285ff))"
                : "rgba(127, 127, 127, 0.35)",
            borderRadius: "9999px",
            display: "inline-flex",
            flexShrink: "0",
            height: "20px",
            position: "relative",
            width: "32px",
        });
        pill.dataset.state = on ? "checked" : "unchecked";
        knob.dataset.state = on ? "checked" : "unchecked";
        knob.style.transform = on ? "translateX(14px)" : "translateX(2px)";
    };
    apply(initial);
    btn.appendChild(pill);
    btn.addEventListener("click", async (e) => {
        if (requireTrusted && !e.isTrusted)
            return;
        e.preventDefault();
        e.stopPropagation();
        const next = btn.getAttribute("aria-checked") !== "true";
        apply(next);
        btn.disabled = true;
        try {
            await onChange(next);
        }
        finally {
            btn.disabled = false;
        }
    });
    return btn;
}
function dot() {
    const s = document.createElement("span");
    s.className = "text-token-description-foreground";
    s.textContent = "·";
    return s;
}
// ──────────────────────────────────────────────────────────────── icons ──
function configIconSvg() {
    // Sliders / settings glyph. 20x20 currentColor.
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M3 5h9M15 5h2M3 10h2M8 10h9M3 15h11M17 15h0" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>` +
        `<circle cx="13" cy="5" r="1.6" fill="currentColor"/>` +
        `<circle cx="6" cy="10" r="1.6" fill="currentColor"/>` +
        `<circle cx="15" cy="15" r="1.6" fill="currentColor"/>` +
        `</svg>`);
}
function tweaksIconSvg() {
    // Sparkles / "++" glyph for tweaks.
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M10 2.5 L11.4 8.6 L17.5 10 L11.4 11.4 L10 17.5 L8.6 11.4 L2.5 10 L8.6 8.6 Z" fill="currentColor"/>` +
        `<path d="M15.5 3 L16 5 L18 5.5 L16 6 L15.5 8 L15 6 L13 5.5 L15 5 Z" fill="currentColor" opacity="0.7"/>` +
        `</svg>`);
}
function storeIconSvg() {
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M4 8.2 5.1 4.5A1.5 1.5 0 0 1 6.55 3.4h6.9a1.5 1.5 0 0 1 1.45 1.1L16 8.2" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/>` +
        `<path d="M4.5 8h11v7.5A1.5 1.5 0 0 1 14 17H6a1.5 1.5 0 0 1-1.5-1.5V8Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/>` +
        `<path d="M7.5 8v1a2.5 2.5 0 0 0 5 0V8" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>` +
        `</svg>`);
}
function agentProviderIconSvg() {
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M10 3.25a6.75 6.75 0 1 0 0 13.5 6.75 6.75 0 0 0 0-13.5Z" stroke="currentColor" stroke-width="1.45"/>` +
        `<path d="M6.6 10h6.8M10 6.6v6.8" stroke="currentColor" stroke-width="1.45" stroke-linecap="round"/>` +
        `<path d="M4.6 7.75h10.8M4.6 12.25h10.8" stroke="currentColor" stroke-width="1.1" stroke-linecap="round" opacity="0.65"/>` +
        `</svg>`);
}
function usageIconSvg() {
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M3.5 16.5h13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>` +
        `<path d="M5 14V9.5h2.5V14H5Zm3.75 0V5.5h2.5V14h-2.5Zm3.75 0V7.5H15V14h-2.5Z" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round"/>` +
        `</svg>`);
}
function defaultPageIconSvg() {
    // Document/page glyph for tweak-registered pages without their own icon.
    return (`<svg width="20" height="20" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg" class="icon-sm inline-block align-middle" aria-hidden="true">` +
        `<path d="M5 3h7l3 3v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/>` +
        `<path d="M12 3v3a1 1 0 0 0 1 1h2" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/>` +
        `<path d="M7 11h6M7 14h4" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>` +
        `</svg>`);
}
async function resolveIconUrl(url, tweakDir) {
    if (/^(https?:|data:)/.test(url))
        return url;
    // Relative path → ask main to read the file and return a data: URL.
    // Renderer is sandboxed so file:// won't load directly.
    const rel = url.startsWith("./") ? url.slice(2) : url;
    try {
        return (await electron_1.ipcRenderer.invoke("codexpp:read-tweak-asset", tweakDir, rel));
    }
    catch (e) {
        plog("icon load failed", { url, tweakDir, err: String(e) });
        return null;
    }
}
// ─────────────────────────────────────────────────────── DOM heuristics ──
function findSidebarItemsGroup() {
    const currentMount = enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId);
    if (currentMount)
        return currentMount.container;
    // A registered legacy settings page must mount through its own layout,
    // never by treating conversation text or an account menu as navigation.
    if (enhanced_settings_layout_1.enhancedSettingsBinding(state.officialRuntimeFingerprintId)?.legacyLayout)
        return null;
    const currentSettingsRoot = currentSettingsNavigationRoot();
    if (currentSettingsRoot)
        return currentSettingsRoot;
    const current1007Item = document.querySelector("[data-settings-panel-slug]");
    const current1007Root = current1007Item?.closest("nav, aside, [role='navigation'], [class*='sidebar-navigation']");
    if (current1007Root instanceof HTMLElement &&
        !current1007Root.dataset.codexpp &&
        isSettingsSidebarCandidate(current1007Root)) {
        return current1007Root;
    }
    const candidates = Array.from(document.querySelectorAll("aside,nav,[role='navigation'],div"));
    let best = null;
    let bestScore = -1;
    let bestArea = Number.POSITIVE_INFINITY;
    for (const candidate of candidates) {
        if (candidate.dataset.codexpp)
            continue;
        if (!isSettingsSidebarCandidate(candidate))
            continue;
        const labels = codexPpSettingsLabelsFrom(candidate);
        const score = codexPpSettingsLabelScore(labels);
        const rect = candidate.getBoundingClientRect();
        const area = rect.width * rect.height;
        const weighted = score.core * 100 + score.total;
        if (weighted > bestScore || (weighted === bestScore && area < bestArea)) {
            best = candidate;
            bestScore = weighted;
            bestArea = area;
        }
    }
    return best;
}
const FORBIDDEN_SETTINGS_SIDEBAR_SELECTOR = [
    "[role='menu']",
    "[data-composer-overlay-floating-ui='true']",
    "[data-codexpp-slash-menu='true']",
    "[data-codexpp-overlay-noise='true']",
    ".composer-home-top-menu",
    ".vertical-scroll-fade-mask",
    "[class*='[container-name:home-main-content]']",
].join(",");
function isForbiddenSettingsSidebarSurface(node) {
    if (!node)
        return false;
    const el = node instanceof HTMLElement ? node : node.parentElement;
    if (!el)
        return false;
    // A 26.1007 settings sidebar contains menu-like navigation descendants,
    // but its data-settings-panel-slug markers are the authoritative surface
    // discriminator. Do not remove our group merely because it sits inside
    // that native navigation tree.
    const currentSettingsRoot = el.closest("nav, aside, [role='navigation'], [class*='sidebar-navigation']");
    if (currentSettingsRoot instanceof HTMLElement && isCurrentSettingsSidebarRoot(currentSettingsRoot))
        return false;
    if (el.closest(FORBIDDEN_SETTINGS_SIDEBAR_SELECTOR))
        return true;
    if (el.querySelector("[role='menuitem'], [data-list-navigation-item='true'], [cmdk-item]"))
        return true;
    return false;
}
function isSettingsSidebarCandidate(el) {
    // 26.1007 exposes a product-owned slug on every settings item. This
    // marker is stronger than the generic menu descendants used by the
    // historical shell, so accept its own sidebar before legacy exclusions.
    if (isCurrentSettingsSidebarRoot(el)) {
        const markedRect = codexPpVisibleBox(el);
        return !!markedRect
            && markedRect.width >= 120
            && markedRect.width <= 620
            && markedRect.height >= 80
            && markedRect.left <= window.innerWidth * 0.65;
    }
    if (isForbiddenSettingsSidebarSurface(el))
        return false;
    const rect = codexPpVisibleBox(el);
    if (!rect)
        return false;
    // Current Codex Settings sidebar: left column, not the main content panel.
    if (rect.width < 120 || rect.width > 620)
        return false;
    if (rect.height < 80)
        return false;
    if (rect.left > window.innerWidth * 0.65)
        return false;
    const labels = codexPpSettingsLabelsFrom(el);
    if (hasMainAppSidebarSignals(labels) && !hasCodexPpSettingsOnlySignal(labels)) {
        return false;
    }
    return isCodexPpSettingsLabelSet(labels);
}
function removeMisplacedSettingsGroups() {
    const groups = document.querySelectorAll("[data-codexpp='nav-group'], [data-codexpp='pages-group'], [data-codexpp='native-nav-header']");
    for (const group of Array.from(groups)) {
        if (isCodexPpInjectedSettingsGroupPlacementValid(group))
            continue;
        resetCodexPpInjectedSettingsGroupState(group);
        group.remove();
    }
}
function isCodexPpInjectedSettingsGroupPlacementValid(group) {
    const boundMount = enhanced_settings_layout_1.currentSettingsMount(state.officialRuntimeFingerprintId);
    if (boundMount?.binding.legacyLayout && group.parentElement === boundMount.container)
        return true;
    if (isForbiddenSettingsSidebarSurface(group))
        return false;
    let node = group.parentElement;
    for (let depth = 0; node && depth < 4; depth++) {
        if (isForbiddenSettingsSidebarSurface(node))
            return false;
        if (isSettingsSidebarCandidate(node))
            return true;
        node = node.parentElement;
    }
    return false;
}
function resetCodexPpInjectedSettingsGroupState(group) {
    if (state.navGroup === group || (state.navGroup && group.contains(state.navGroup))) {
        state.navGroup = null;
        state.navButtons = null;
        state.codexPlusPlusUpdateButton = null;
        state.settingsNavReadyFingerprint = null;
    }
    if (state.pagesGroup === group || (state.pagesGroup && group.contains(state.pagesGroup))) {
        state.pagesGroup = null;
        state.pagesGroupKey = null;
        for (const p of state.pages.values())
            p.navButton = null;
    }
    if (state.nativeNavHeader === group || (state.nativeNavHeader && group.contains(state.nativeNavHeader))) {
        state.nativeNavHeader = null;
    }
    if (state.sidebarRoot && state.sidebarRoot.contains(group)) {
        state.sidebarRoot = null;
    }
}
function findContentArea() {
    const currentContent = enhanced_settings_layout_1.currentSettingsContentHost(state.officialRuntimeFingerprintId);
    if (currentContent) return currentContent;
    const sidebar = findSidebarItemsGroup();
    if (!sidebar)
        return null;
    const sidebarRect = sidebar.getBoundingClientRect();
    const reusablePanel = document.querySelector('[data-codexpp="tweaks-panel"]');
    if (reusablePanel?.parentElement)
        return reusablePanel.parentElement;
    const candidates = [];
    let parent = sidebar.parentElement;
    let depth = 0;
    while (parent && depth < 8) {
        for (const child of Array.from(parent.children)) {
            if (child === sidebar || child.contains(sidebar))
                continue;
            if (sidebar.contains(child))
                continue;
            const r = codexPpVisibleBox(child);
            if (!r)
                continue;
            if (r.width < 300 || r.height < 200)
                continue;
            // The settings content area is the large panel to the right of the
            // settings sidebar. Avoid selecting scroll/blank siblings inside the
            // sidebar itself, which causes provider pages to render in the left nav.
            const rightOfSidebar = r.left >= sidebarRect.right - 8;
            const meaningfullyWiderThanSidebar = r.width >= Math.max(360, sidebarRect.width * 1.05);
            if (!rightOfSidebar && !meaningfullyWiderThanSidebar)
                continue;
            const text = compactSettingsText(child.textContent ?? "");
            const nativeSettingsSignal = /工作模式|权限|默认权限|常规|General|Permissions|Work mode/i.test(text) ? 5000 : 0;
            const rightBias = Math.max(0, r.left - sidebarRect.left);
            const score = nativeSettingsSignal + rightBias + r.width + r.height - depth * 100;
            candidates.push({ el: child, score });
        }
        parent = parent.parentElement;
        depth += 1;
    }
    candidates.sort((a, b) => b.score - a.score);
    return candidates[0]?.el ?? null;
}
function maybeLogSettingsSidebarMiss() {
    try {
        const labels = codexPpSettingsLabelsFrom(document);
        if (!hasCodexPpSettingsOnlySignal(labels))
            return;
        const fingerprint = `${location.href}|${labels.slice(0, 24).join("|")}`;
        if (state.settingsSidebarMissFingerprint === fingerprint)
            return;
        state.settingsSidebarMissFingerprint = fingerprint;
        plog("settings sidebar not detected", {
            url: location.href,
            labelCount: labels.length,
            labels: summarizeSettingsLabels(labels, 12),
        });
    }
    catch (e) {
        plog("settings sidebar miss diagnostic failed", String(e));
    }
}
function settingsSidebarMissCandidates() {
    const candidates = Array.from(document.querySelectorAll("aside,nav,[role='navigation'],div"));
    const diagnostics = [];
    for (const el of candidates) {
        if (el.dataset.codexpp)
            continue;
        const rect = codexPpVisibleBox(el);
        if (!rect)
            continue;
        if (rect.width < 80 || rect.height < 40)
            continue;
        if (rect.left > window.innerWidth * 0.8)
            continue;
        const labels = codexPpSettingsLabelsFrom(el);
        const score = codexPpSettingsLabelScore(labels);
        const mainAppSignals = hasMainAppSidebarSignals(labels);
        if (score.core === 0 && score.total === 0 && !mainAppSignals)
            continue;
        diagnostics.push({
            ...describe(el),
            left: Math.round(rect.left),
            top: Math.round(rect.top),
            core: score.core,
            total: score.total,
            mainAppSignals,
            forbidden: isForbiddenSettingsSidebarSurface(el),
            labels: summarizeSettingsLabels(labels, 16),
        });
    }
    diagnostics.sort((a, b) => (b.core * 100 + b.total) - (a.core * 100 + a.total));
    return diagnostics.slice(0, 8);
}
function maybeDumpDom() {
    try {
        if (!CODEXPP_SETTINGS_DOM_DEBUG)
            return;
        if (!state.settingsSurfaceVisible && !hasPotentialSettingsSurface())
            return;
        const sidebar = findSidebarItemsGroup();
        if (sidebar && !state.sidebarDumped) {
            state.sidebarDumped = true;
            const sbRoot = sidebar.parentElement ?? sidebar;
            plog(`codex sidebar HTML`, sbRoot.outerHTML.slice(0, 32000));
        }
        const content = findContentArea();
        if (!content) {
            if (state.fingerprint !== location.href) {
                state.fingerprint = location.href;
                plog("dom probe (no content)", {
                    url: location.href,
                    sidebar: sidebar ? describe(sidebar) : null,
                });
            }
            return;
        }
        let panel = null;
        for (const child of Array.from(content.children)) {
            if (child.dataset.codexpp === "tweaks-panel")
                continue;
            if (child.style.display === "none")
                continue;
            panel = child;
            break;
        }
        const activeNav = sidebar
            ? Array.from(sidebar.querySelectorAll("button, a")).find((b) => b.getAttribute("aria-current") === "page" ||
                b.getAttribute("data-active") === "true" ||
                b.getAttribute("aria-selected") === "true" ||
                b.classList.contains("active"))
            : null;
        const heading = panel?.querySelector("h1, h2, h3, [class*='heading']");
        const fingerprint = `${activeNav?.textContent ?? ""}|${heading?.textContent ?? ""}|${panel?.children.length ?? 0}`;
        if (state.fingerprint === fingerprint)
            return;
        state.fingerprint = fingerprint;
        plog("dom probe", {
            url: location.href,
            activeNav: activeNav?.textContent?.trim() ?? null,
            heading: heading?.textContent?.trim() ?? null,
            content: describe(content),
        });
        if (panel) {
            const html = panel.outerHTML;
            plog(`codex panel HTML (${activeNav?.textContent?.trim() ?? "?"})`, html.slice(0, 32000));
        }
    }
    catch (e) {
        plog("dom probe failed", String(e));
    }
}
function describe(el) {
    return {
        tag: el.tagName,
        cls: el.className.slice(0, 120),
        id: el.id || undefined,
        children: el.children.length,
        rect: (() => {
            const r = el.getBoundingClientRect();
            return { w: Math.round(r.width), h: Math.round(r.height) };
        })(),
    };
}
function tweaksPath() {
    return (window.__codexpp_tweaks_dir__ ??
        "<user dir>/tweaks");
}
//# sourceMappingURL=settings-injector.js.map
export { startSettingsInjector, registerSection, clearSections, registerPage, setListedTweaks };
