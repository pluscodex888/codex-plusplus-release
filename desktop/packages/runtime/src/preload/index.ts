import "./quota-error-recharge-entry";
import "./transcript-recovery-entry";
import {startChannelPanelBridge} from "./channel-panel-bridge";
import {startTeamSideHistory, stopTeamSideHistory} from "./team-side-history";
import {startTeamProjectEntry, stopTeamProjectEntry} from "./team-project-entry";
/**
 * Renderer preload entry. Runs in an isolated world before Codex's page JS.
 * Responsibilities:
 *   1. Install a React DevTools-shaped global hook to capture the renderer
 *      reference when React mounts. We use this for fiber walking.
 *   2. After DOMContentLoaded, kick off settings-injection logic.
 *   3. Discover renderer-scoped tweaks (via IPC to main) and start them.
 *   4. Listen for `codexpp:tweaks-changed` from main (filesystem watcher) and
 *      hot-reload tweaks without dropping the page.
 */

import { ipcRenderer } from "electron";
import { installReactHook } from "./react-hook";
import { startSettingsInjector } from "./settings-injector";
import { startTweakHost, teardownTweakHost } from "./tweak-host";
import { mountManager } from "./manager";
import { startXiaobaiChatGuide, stopXiaobaiChatGuide } from "./xiaobai-chat-guide";
import { subscribeXiaobaiLaunchBubble } from "./xiaobai-launch-bubble";
import { startModelAccessSidebarInjector } from "./model-access-sidebar";
import { startSubagentModelLabels } from "./subagent-model-label";
import { SUBAGENT_MODEL_LABEL_CHANNEL, type SubagentModelLabel } from "../subagent-model-label";
import {
  startNonOfficialBalanceSidebarInjector,
} from "./non-official-balance-sidebar";
import {
  renderQuotaRedPacketEvidencePreview,
  startQuotaRedPacketCard,
  stopQuotaRedPacketCard,
} from "./quota-red-packet-card";
import { startGeneratedImagePreviewBridge } from "./generated-image-preview";
import { startConversationFileManager } from "./conversation-file-manager";
import {
  startAiOpenToolRelayLatencyIndicator,
} from "./aiopentool-relay-latency";
import { startCodexSessionSidebarVisibilityFilter } from "./session-source-sidebar-filter";
import { startNonOfficialNavigationFilter } from "./non-official-navigation-filter";
import { applyOfficialModelCatalogLoadReasoningPatch } from "../model-catalog-compat";
import type { OfficialModelCatalogLoadPatchModeV1 } from "../official-client-runtime-fingerprints";

const BROWSER_UI_CONNECT_PORT = "codexpp:browser-ui-connect-app-host";
const BROWSER_UI_BRIDGE_REQUEST = "codexpp:browser-ui-bridge-request";
const BROWSER_UI_BRIDGE_RESPONSE = "codexpp:browser-ui-bridge-response";
const BROWSER_UI_MESSAGE_FOR_VIEW = "codexpp:browser-ui-message-for-view";
const BROWSER_UI_WORKER_MESSAGE = "codexpp:browser-ui-worker-message";
const BROWSER_UI_SYSTEM_THEME = "codexpp:browser-ui-system-theme";
const QUOTA_RED_PACKET_EVIDENCE_PREVIEW =
  "codexpp:quota-red-packet-evidence-preview";

const DESKTOP_MESSAGE_FROM_VIEW = "codex_desktop:message-from-view";
const DESKTOP_MESSAGE_FOR_VIEW = "codex_desktop:message-for-view";
const DESKTOP_SHOW_CONTEXT_MENU = "codex_desktop:show-context-menu";
const DESKTOP_SHOW_APPLICATION_MENU = "codex_desktop:show-application-menu";
const DESKTOP_GET_SENTRY_INIT_OPTIONS = "codex_desktop:get-sentry-init-options";
const DESKTOP_GET_BUILD_FLAVOR = "codex_desktop:get-build-flavor";
const DESKTOP_GET_USES_OWL_APP_SHELL = "codex_desktop:get-uses-owl-app-shell";
const DESKTOP_GET_SYSTEM_THEME_VARIANT = "codex_desktop:get-system-theme-variant";
const DESKTOP_GET_SHARED_OBJECT_SNAPSHOT = "codex_desktop:get-shared-object-snapshot";
const DESKTOP_GET_FAST_MODE_ROLLOUT_METRICS = "codex_desktop:get-fast-mode-rollout-metrics";
const DESKTOP_SYSTEM_THEME_UPDATED = "codex_desktop:system-theme-variant-updated";
const DESKTOP_TRIGGER_SENTRY_TEST = "codex_desktop:trigger-sentry-test";
const OFFICIAL_APP_SERVER_REQUEST_TYPE = "mcp-request";
const OFFICIAL_APP_SERVER_RESPONSE_TYPE = "mcp-response";
const OFFICIAL_MODEL_LIST_METHOD = "model/list";
const OFFICIAL_AUTH_STATUS_METHOD = "getAuthStatus";
const OFFICIAL_MODEL_UNLOCK_STATSIG_CONFIG_ID = "107580212";
const OFFICIAL_I18N_STATSIG_CONFIG_ID = "72216192";
const OFFICIAL_I18N_LOCALE_SOURCE = "IDE";
const OFFICIAL_STATSIG_EVALUATION_KEY_FRAGMENT = "statsig.cached.evaluations.";
const OFFICIAL_STATSIG_LAST_MODIFIED_KEY = "statsig.last_modified_time.evaluations";
const OFFICIAL_MODEL_CATALOG_MANAGED_MODELS_KEY = "codexpp.model-catalog-managed-models-v1";
const OFFICIAL_MODEL_CATALOG_COLD_RELOAD_KEY = "codexpp.model-catalog-cold-reload-v1";
const COMPOSER_MODEL_CATALOG_RECONCILE_REQUEST = "codexpp:composer-model-catalog-reconcile-request";
const COMPOSER_MODEL_CATALOG_RECONCILE_COMPLETE = "codexpp:composer-model-catalog-reconcile-complete";

const AI_OPEN_TOOL_BENEFIT_RELAY_SOURCE = "aiopentool-benefit";
const ACTIVE_MODEL_CATALOG_POLICY_SYNC_CHANNEL = "codexpp:get-active-model-catalog-policy-sync";
const ACTIVE_AI_OPEN_TOOL_MODEL_CATALOG_REFRESH_CHANNEL = "codexpp:refresh-active-aiopentool-model-catalog-on-picker-open";
const OFFICIAL_GPT56_SOL_MODEL = "gpt-5.6-sol";
const OFFICIAL_GPT56_ALIAS_MODEL = "gpt-5.6";
const OFFICIAL_GPT56_TERRA_MODEL = "gpt-5.6-terra";
const OFFICIAL_GPT56_LUNA_MODEL = "gpt-5.6-luna";
const OFFICIAL_GPT56_ALLOWED_MODELS = [
  OFFICIAL_GPT56_SOL_MODEL,
  OFFICIAL_GPT56_TERRA_MODEL,
  OFFICIAL_GPT56_LUNA_MODEL,
] as const;
const OFFICIAL_GPT56_OBSOLETE_MODELS = [OFFICIAL_GPT56_ALIAS_MODEL, "gpt-5.6-codex"] as const;
const OFFICIAL_GPT56_LEGACY_DEFAULT_MODEL = "gpt-5.5";
type PreloadDiagnosticSlice =
  | "all"
  | "preboot-only"
  | "boot-only"
  | "boot-ui-only"
  | "boot-feature-only"
  | "boot-settings-only"
  | "boot-sidebar-bubble-only";
const PRELOAD_DIAGNOSTIC_SLICE = readPreloadDiagnosticSlice();

let featureRuntimeStarted = false;
let subagentModelLabels: ReturnType<typeof startSubagentModelLabels> | undefined;
let reloadSubscribed = false;
let officialGpt56BridgeRequestPatchInstalled = false;
let officialDesktopIpcRendererInvokePatchInstalled = false;
let officialModelListIpcRendererResponsePatchInstalled = false;
let officialModelListExistingIpcRendererResponsePatchLogged = false;
const officialGpt56ModelListRequestIds = new Set<string>();
const officialModelListIpcRendererListeners = new WeakMap<object, Parameters<typeof ipcRenderer.on>[1]>();
let officialApiAuthStatusShimCache: { checkedAt: number; enabled: boolean } | null = null;


ipcRenderer.on(QUOTA_RED_PACKET_EVIDENCE_PREVIEW, () => {
  renderQuotaRedPacketEvidencePreview();
});
interface ActiveModelCatalogPolicy {
  activeProvider: string;
  models: string[];
  defaultModel: string | null;
  injectOfficialGpt56: boolean;
  authoritativeCatalog: boolean;
  providerLoggedOut: boolean;
  officialModelCatalogLoadPatchMode: OfficialModelCatalogLoadPatchModeV1;
  checkedAt: number;
}
let activeModelCatalogPolicyCache: ActiveModelCatalogPolicy | null = null;
const authoritativeModelListRequestPolicies = new Map<string, ActiveModelCatalogPolicy>();

function desktopWorkerFromViewChannel(workerId: string): string {
  return `codex_desktop:worker:${workerId}:from-view`;
}

function desktopWorkerForViewChannel(workerId: string): string {
  return `codex_desktop:worker:${workerId}:for-view`;
}

// File-log preload progress so we can diagnose without DevTools. Best-effort:
// failures here must never throw because we'd take the page down with us.
//
// Codex's renderer is sandboxed (sandbox: true), so `require("node:fs")` is
// unavailable. We forward log lines to main via IPC; main writes the file.
function fileLog(stage: string, extra?: unknown): void {
  const msg = `[codex-plusplus preload] ${stage}${
    extra === undefined ? "" : " " + safeStringify(extra)
  }`;
  try {
    console.error(msg);
  } catch {}
  try {
    ipcRenderer.send("codexpp:preload-log", "info", msg);
  } catch {}
}
function safeStringify(v: unknown): string {
  try {
    return typeof v === "string" ? v : JSON.stringify(v);
  } catch {
    return String(v);
  }
}

fileLog("preload entry", { url: location.href, diagnosticSlice: PRELOAD_DIAGNOSTIC_SLICE });

try {
  installRendererCrashLogger();
  fileLog("renderer crash logger installed");
} catch (e) {
  fileLog("renderer crash logger FAILED", String(e));
}

if (
  PRELOAD_DIAGNOSTIC_SLICE !== "boot-only" &&
  PRELOAD_DIAGNOSTIC_SLICE !== "boot-ui-only" &&
  PRELOAD_DIAGNOSTIC_SLICE !== "boot-feature-only" &&
  PRELOAD_DIAGNOSTIC_SLICE !== "boot-settings-only" &&
  PRELOAD_DIAGNOSTIC_SLICE !== "boot-sidebar-bubble-only"
) {
  try {
    installBrowserUiHostBridge();
    fileLog("browser UI host bridge installed");
  } catch (e) {
    fileLog("browser UI host bridge FAILED", String(e));
  }

  if (preloadDocumentSupportsApplicationBoot()) {
    try {
      installOfficialGpt56UnlockPatch();
      fileLog("official GPT-5.6 unlock patch installed");
    } catch (e) {
      fileLog("official GPT-5.6 unlock patch FAILED", String(e));
    }
  } else {
    fileLog("official GPT-5.6 unlock patch skipped for non-application document");
  }

  // React hook must be installed *before* Codex's bundle runs.
  try {
    installReactHook();
    fileLog("react hook installed");
  } catch (e) {
    fileLog("react hook FAILED", String(e));
  }
} else {
  fileLog("preboot patch group skipped for diagnostic bisection");
}

if (PRELOAD_DIAGNOSTIC_SLICE !== "preboot-only") {
  queueMicrotask(() => {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", boot, { once: true });
    } else {
      boot();
    }
  });
} else {
  fileLog("post-DOM boot group skipped for diagnostic bisection");
}

function readPreloadDiagnosticSlice(): PreloadDiagnosticSlice {
  const value = process.env.CODEXPP_PRELOAD_DIAGNOSTIC_SLICE?.trim().toLowerCase();
  return value === "preboot-only" ||
      value === "boot-only" ||
      value === "boot-ui-only" ||
      value === "boot-feature-only" ||
      value === "boot-settings-only" ||
      value === "boot-sidebar-bubble-only"
    ? value
    : "all";
}

function errorLikeToLog(value: unknown): Record<string, unknown> {
  if (value instanceof Error) {
    return {
      name: value.name,
      message: value.message,
      stack: value.stack,
    };
  }
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    return {
      name: typeof record.name === "string" ? record.name : undefined,
      message: typeof record.message === "string" ? record.message : safeStringify(value),
      stack: typeof record.stack === "string" ? record.stack : undefined,
    };
  }
  return { message: String(value) };
}

function installRendererCrashLogger(): void {
  window.addEventListener("error", (event) => {
    fileLog("renderer window.error", {
      message: event.message,
      filename: event.filename,
      lineno: event.lineno,
      colno: event.colno,
      error: errorLikeToLog(event.error),
      url: location.href,
    });
  });
  window.addEventListener("unhandledrejection", (event) => {
    fileLog("renderer unhandledrejection", {
      reason: errorLikeToLog(event.reason),
      url: location.href,
    });
  });
}

function installOfficialGpt56UnlockPatch(): void {
  window.addEventListener(COMPOSER_MODEL_CATALOG_RECONCILE_REQUEST, (event) => {
    const detail = event instanceof CustomEvent ? asRecord(event.detail) : null;
    const requestId = textValue(detail?.requestId) ?? null;
    void reconcileComposerModelCatalogCache(requestId);
  });
  const initialPolicy = readActiveModelCatalogPolicySync("preload-start-sync");
  if (initialPolicy) patchOfficialStatsigCache("preload-start-sync", initialPolicy);
  void reconcileActiveModelCatalogCache("preload-start");
  for (const delayMs of [250, 1_000, 3_000, 8_000, 15_000, 30_000, 45_000]) {
    setTimeout(() => void reconcileActiveModelCatalogCache(`preload-delay-${delayMs}`), delayMs);
  }
  installOfficialDesktopIpcRendererInvokePatch();
  installOfficialModelListRendererResponsePatch();
  installOfficialModelListIpcRendererResponsePatch();
  scheduleOfficialModelListRequestCapturePatch();
}

async function reconcileComposerModelCatalogCache(requestId: string | null): Promise<void> {
  const policy = await readActiveModelCatalogPolicy("composer-model-picker");
  const patch = patchOfficialStatsigCache("composer-model-picker", policy);
  // The main-chat picker is hot-reconciled by settings-injector. A renderer
  // reload here used to look like a full Codex restart and could interrupt the
  // active conversation merely because the user opened the model menu.
  const reloadScheduled = false;
  window.dispatchEvent(new CustomEvent(COMPOSER_MODEL_CATALOG_RECONCILE_COMPLETE, {
    detail: {
      requestId,
      activeProvider: policy.activeProvider,
      models: policy.models,
      defaultModel: policy.defaultModel,
      modelChanged: patch.modelChanged,
      reloadScheduled,
    },
  }));
}

function readActiveModelCatalogPolicySync(reason: string): ActiveModelCatalogPolicy | null {
  try {
    const snapshot = asRecord(ipcRenderer.sendSync(ACTIVE_MODEL_CATALOG_POLICY_SYNC_CHANNEL));
    if (!snapshot) throw new Error("active model catalog policy snapshot is unavailable");
    const policy = activeModelCatalogPolicyFromSnapshot(snapshot);
    activeModelCatalogPolicyCache = policy;
    fileLog("active model catalog policy synchronized", {
      reason,
      activeProvider: policy.activeProvider,
      modelCount: policy.models.length,
      authoritativeCatalog: policy.authoritativeCatalog,
    });
    return policy;
  } catch (e) {
    fileLog("active model catalog policy sync failed", {
      reason,
      ...errorLikeToLog(e),
    });
    return null;
  }
}

async function reconcileActiveModelCatalogCache(reason: string): Promise<ActiveModelCatalogPolicy> {
  const policy = await readActiveModelCatalogPolicy(reason);
  const patch = patchOfficialStatsigCache(reason, policy);
  if (policy.authoritativeCatalog && patch.modelChanged) {
    scheduleAuthoritativeStatsigColdReload(policy);
  }
  return policy;
}

async function readActiveModelCatalogPolicy(reason: string): Promise<ActiveModelCatalogPolicy> {
  try {
    const active = await ipcRenderer.invoke("codexpp:get-active-agent-provider");
    const activeProvider = typeof active === "string" ? active : "codex-native";
    const config = activeProvider === "codex-native"
      ? null
      : asRecord(await ipcRenderer.invoke("codexpp:get-agent-provider-config", activeProvider));
    const policy = activeModelCatalogPolicyFromSnapshot({
      activeProvider,
      model: config?.model ?? null,
      availableModels: Array.isArray(config?.availableModels) ? config.availableModels : [],
      relaySource: config?.relaySource ?? null,
    });
    activeModelCatalogPolicyCache = policy;
    return policy;
  } catch (e) {
    fileLog("active model catalog provider check failed", {
      reason,
      ...errorLikeToLog(e),
    });
    const policy = {
      activeProvider: "unknown",
      models: [],
      defaultModel: null,
      injectOfficialGpt56: false,
      authoritativeCatalog: false,
      providerLoggedOut: false,
      officialModelCatalogLoadPatchMode:
        activeModelCatalogPolicyCache?.officialModelCatalogLoadPatchMode ??
        "preserve-native-reasoning-shape-v1",
      checkedAt: Date.now(),
    };
    activeModelCatalogPolicyCache = policy;
    return policy;
  }
}

function activeModelCatalogPolicyFromSnapshot(snapshotInput: unknown): ActiveModelCatalogPolicy {
  const snapshot = asRecord(snapshotInput) ?? {};
  const activeProvider = textValue(snapshot.activeProvider) ?? "unknown";
  const officialModelCatalogLoadPatchMode =
    snapshot.officialModelCatalogLoadPatchMode === "ensure-selectable-reasoning-objects-v1"
      ? "ensure-selectable-reasoning-objects-v1"
      : snapshot.officialModelCatalogLoadPatchMode === "preserve-native-reasoning-shape-v1"
        ? "preserve-native-reasoning-shape-v1"
        : activeModelCatalogPolicyCache?.officialModelCatalogLoadPatchMode ??
          "preserve-native-reasoning-shape-v1";
  if (activeProvider === "codex-native") {
    return {
      activeProvider,
      models: [],
      defaultModel: null,
      injectOfficialGpt56: false,
      authoritativeCatalog: false,
      providerLoggedOut: snapshot.providerLoggedOut === true,
      officialModelCatalogLoadPatchMode,
      checkedAt: Date.now(),
    };
  }

  const configuredModels = Array.isArray(snapshot.availableModels)
    ? snapshot.availableModels.map(activeModelCatalogEntryId).filter((model): model is string => Boolean(model))
    : [];
  const configuredModel = textValue(snapshot.model);
  const authoritativeRemoteCatalog =
    activeProvider === "deepseek" ||
    activeProvider === "qwen" ||
    activeProvider === "zhipu" ||
    activeProvider === "relay";
  const models = uniqueModelIds(
    configuredModels.length > 0
      ? configuredModels
      : configuredModel && !authoritativeRemoteCatalog
        ? [configuredModel]
        : [],
  );
  const defaultModel = configuredModel
    ? models.find((model) => model.toLowerCase() === configuredModel.toLowerCase()) ?? models[0] ?? null
    : models[0] ?? null;
  return {
    activeProvider,
    models,
    defaultModel,
    injectOfficialGpt56: false,
    authoritativeCatalog: authoritativeRemoteCatalog,
    providerLoggedOut: snapshot.providerLoggedOut === true,
    officialModelCatalogLoadPatchMode,
    checkedAt: Date.now(),
  };
}

function activeModelCatalogEntryId(value: unknown): string | null {
  if (typeof value === "string") return value.trim() || null;
  const record = asRecord(value);
  return textValue(record?.id) ?? textValue(record?.model) ?? textValue(record?.slug) ?? null;
}

function uniqueModelIds(values: readonly string[]): string[] {
  const result: string[] = [];
  const seen = new Set<string>();
  for (const value of values) {
    const model = value.trim();
    const key = model.toLowerCase();
    if (!model || seen.has(key)) continue;
    seen.add(key);
    result.push(model);
  }
  return result;
}

function readPreviouslyManagedModelIds(storage: Storage): string[] {
  try {
    const value = JSON.parse(storage.getItem(OFFICIAL_MODEL_CATALOG_MANAGED_MODELS_KEY) ?? "[]");
    return Array.isArray(value)
      ? uniqueModelIds(value.filter((item): item is string => typeof item === "string"))
      : [];
  } catch {
    return [];
  }
}

function scheduleAuthoritativeStatsigColdReload(
  policy: ActiveModelCatalogPolicy,
  force = false,
): boolean {
  // A logged-out AiOpenTool relay intentionally has an empty catalog until
  // the user signs in again. Reloading the renderer in that state creates a
  // boot/model-list loop and leaves the page stuck on its loading shell.
  if (policy.providerLoggedOut && policy.models.length === 0) {
    fileLog("authoritative model catalog reload suppressed while provider is logged out", {
      activeProvider: policy.activeProvider,
      modelCount: policy.models.length,
    });
    return false;
  }
  try {
    const marker = JSON.stringify({
      activeProvider: policy.activeProvider,
      defaultModel: policy.defaultModel,
      models: policy.models,
    });
    if (!force && window.sessionStorage.getItem(OFFICIAL_MODEL_CATALOG_COLD_RELOAD_KEY) === marker) return false;
    window.sessionStorage.setItem(OFFICIAL_MODEL_CATALOG_COLD_RELOAD_KEY, marker);
    fileLog("authoritative model catalog converged; scheduling one renderer reload", {
      activeProvider: policy.activeProvider,
      modelCount: policy.models.length,
    });
    setTimeout(() => window.location.reload(), 25);
    return true;
  } catch (error) {
    fileLog("authoritative model catalog reload scheduling failed", errorLikeToLog(error));
    return false;
  }
}

interface OfficialStatsigCachePatchResult {
  modelChanged: boolean;
  i18nChanged: boolean;
  changedKeyCount: number;
}

function patchOfficialStatsigCache(
  reason: string,
  policy: ActiveModelCatalogPolicy,
): OfficialStatsigCachePatchResult {
  const unchanged: OfficialStatsigCachePatchResult = {
    modelChanged: false,
    i18nChanged: false,
    changedKeyCount: 0,
  };
  try {
    const storage = window.localStorage;
    if (!storage) return unchanged;
    const previouslyManagedModels = readPreviouslyManagedModelIds(storage);
    const keys: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const key = storage.key(i);
      if (key?.includes(OFFICIAL_STATSIG_EVALUATION_KEY_FRAGMENT)) keys.push(key);
    }
    const changedKeys: string[] = [];
    let gpt56Changed = 0;
    let i18nChanged = 0;
    for (const key of keys) {
      const raw = storage.getItem(key);
      if (!raw) continue;
      const gpt56Patch = patchOfficialGpt56StatsigEvaluationText(raw, policy, previouslyManagedModels);
      const i18nPatch = patchOfficialI18nStatsigEvaluationText(gpt56Patch.text);
      if (!gpt56Patch.changed && !i18nPatch.changed) continue;
      storage.setItem(key, i18nPatch.text);
      changedKeys.push(key);
      if (gpt56Patch.changed) gpt56Changed += 1;
      if (i18nPatch.changed) i18nChanged += 1;
    }
    if (changedKeys.length > 0) {
      touchOfficialStatsigLastModified(storage, changedKeys);
      fileLog("official statsig cache patched", {
        reason,
        activeProvider: policy.activeProvider,
        changed: changedKeys.length,
        gpt56Changed,
        i18nChanged,
        modelConfigId: OFFICIAL_MODEL_UNLOCK_STATSIG_CONFIG_ID,
        i18nConfigId: OFFICIAL_I18N_STATSIG_CONFIG_ID,
        models: policy.models,
      });
    }
    storage.setItem(OFFICIAL_MODEL_CATALOG_MANAGED_MODELS_KEY, JSON.stringify(policy.models));
    return {
      modelChanged: gpt56Changed > 0,
      i18nChanged: i18nChanged > 0,
      changedKeyCount: changedKeys.length,
    };
  } catch (e) {
    fileLog("official GPT-5.6 statsig cache patch failed", errorLikeToLog(e));
    return unchanged;
  }
}

function patchOfficialGpt56StatsigEvaluationText(
  raw: string,
  policy: ActiveModelCatalogPolicy,
  previouslyManagedModels: readonly string[],
): { changed: boolean; text: string } {
  const { prefix, text } = splitLocalStorageJsonPrefix(raw);
  const outer = asRecord(JSON.parse(text));
  if (!outer || typeof outer.data !== "string") return { changed: false, text: raw };
  const data = asRecord(JSON.parse(outer.data));
  const dynamicConfigs = asRecord(data?.dynamic_configs);
  const config = asRecord(dynamicConfigs?.[OFFICIAL_MODEL_UNLOCK_STATSIG_CONFIG_ID]);
  if (!data || !config || !("value" in config)) return { changed: false, text: raw };

  const rawValue = config.value;
  const value = typeof rawValue === "string" ? asRecord(JSON.parse(rawValue)) : asRecord(rawValue);
  if (!value) return { changed: false, text: raw };

  const rawAvailableModels = Array.isArray(value.available_models) ? value.available_models : [];
  const desiredModelIds = new Set(policy.models.map((model) => model.toLowerCase()));
  const removedModelIds = new Set([
    ...previouslyManagedModels.filter((model) => !desiredModelIds.has(model.toLowerCase())),
    ...OFFICIAL_GPT56_ALLOWED_MODELS.filter((model) => !desiredModelIds.has(model.toLowerCase())),
    ...OFFICIAL_GPT56_OBSOLETE_MODELS,
  ].map((model) => model.toLowerCase()));
  const availableModels = policy.authoritativeCatalog
    ? [...policy.models]
    : rawAvailableModels.filter((model): model is string =>
        typeof model === "string" && !removedModelIds.has(model.toLowerCase())
      );
  let changed = JSON.stringify(availableModels) !== JSON.stringify(rawAvailableModels);
  if (!policy.authoritativeCatalog) {
    for (const model of policy.models) {
      if (!availableModels.some((current) => current.toLowerCase() === model.toLowerCase())) {
        availableModels.push(model);
        changed = true;
      }
    }
  }
  if (changed) value.available_models = availableModels;
  const defaultModel = textValue(value.default_model);
  const defaultModelStillAvailable = defaultModel
    ? !removedModelIds.has(defaultModel.toLowerCase()) &&
      availableModels.some((model) => model.toLowerCase() === defaultModel.toLowerCase())
    : false;
  const nextDefaultModel = policy.defaultModel ??
    (!policy.authoritativeCatalog && defaultModelStillAvailable ? defaultModel : availableModels[0]);
  if (nextDefaultModel && defaultModel !== nextDefaultModel) {
    value.default_model = nextDefaultModel;
    changed = true;
  } else if (!nextDefaultModel && "default_model" in value) {
    delete value.default_model;
    changed = true;
  }
  if (!changed) return { changed: false, text: raw };

  config.value = typeof rawValue === "string" ? JSON.stringify(value) : value;
  outer.data = JSON.stringify(data);
  return { changed: true, text: `${prefix}${JSON.stringify(outer)}` };
}

function patchOfficialI18nStatsigEvaluationText(raw: string): { changed: boolean; text: string } {
  const { prefix, text } = splitLocalStorageJsonPrefix(raw);
  const outer = asRecord(JSON.parse(text));
  if (!outer || typeof outer.data !== "string") return { changed: false, text: raw };
  const data = asRecord(JSON.parse(outer.data));
  const layerConfigs = asRecord(data?.layer_configs);
  if (!data || !layerConfigs) return { changed: false, text: raw };
  const existingConfig = asRecord(layerConfigs[OFFICIAL_I18N_STATSIG_CONFIG_ID]);
  const config = existingConfig ?? {
    name: OFFICIAL_I18N_STATSIG_CONFIG_ID,
    rule_id: "default",
    secondary_exposures: [],
    undelegated_secondary_exposures: [],
    version: 11,
    value: {},
    id_type: "userID",
    is_device_based: false,
    explicit_parameters: [],
  };
  if (!existingConfig) layerConfigs[OFFICIAL_I18N_STATSIG_CONFIG_ID] = config;

  const rawValue = config.value;
  const value = typeof rawValue === "string" ? asRecord(JSON.parse(rawValue)) : asRecord(rawValue);
  if (!value) return { changed: false, text: raw };

  let changed = !existingConfig;
  if (value.enable_i18n !== true) {
    value.enable_i18n = true;
    changed = true;
  }
  if (value.locale_source !== OFFICIAL_I18N_LOCALE_SOURCE) {
    value.locale_source = OFFICIAL_I18N_LOCALE_SOURCE;
    changed = true;
  }
  if (!changed) return { changed: false, text: raw };

  config.value = typeof rawValue === "string" ? JSON.stringify(value) : value;
  outer.data = JSON.stringify(data);
  return { changed: true, text: prefix + JSON.stringify(outer) };
}

function splitLocalStorageJsonPrefix(raw: string): { prefix: string; text: string } {
  return raw.charCodeAt(0) <= 1 ? { prefix: raw.slice(0, 1), text: raw.slice(1) } : { prefix: "", text: raw };
}

function touchOfficialStatsigLastModified(storage: Storage, changedKeys: readonly string[]): void {
  try {
    const raw = storage.getItem(OFFICIAL_STATSIG_LAST_MODIFIED_KEY);
    if (!raw) return;
    const { prefix, text } = splitLocalStorageJsonPrefix(raw);
    const parsed = asRecord(JSON.parse(text));
    if (!parsed) return;
    const now = Date.now();
    for (const key of changedKeys) {
      const markerIndex = key.indexOf(OFFICIAL_STATSIG_EVALUATION_KEY_FRAGMENT);
      const hash = markerIndex >= 0 ? key.slice(markerIndex) : key;
      parsed[hash] = now;
    }
    storage.setItem(OFFICIAL_STATSIG_LAST_MODIFIED_KEY, `${prefix}${JSON.stringify(parsed)}`);
  } catch {}
}

function installOfficialModelListRendererResponsePatch(): void {
  window.addEventListener("message", (event) => {
    try {
      patchOfficialGpt56ModelListResponseMessage(event.data, "window-message", true);
    } catch (e) {
      fileLog("official GPT-5.6 model/list response patch failed", errorLikeToLog(e));
    }
  }, true);
}

function installOfficialModelListIpcRendererResponsePatch(): void {
  if (officialModelListIpcRendererResponsePatchInstalled) return;
  const ipc = ipcRenderer as unknown as {
    on: typeof ipcRenderer.on;
    addListener: typeof ipcRenderer.addListener;
    once: typeof ipcRenderer.once;
    __codexppOfficialModelListIpcRendererResponsePatchInstalled?: boolean;
  };
  if (ipc.__codexppOfficialModelListIpcRendererResponsePatchInstalled === true) {
    officialModelListIpcRendererResponsePatchInstalled = true;
    return;
  }
  const originalOn = ipcRenderer.on.bind(ipcRenderer);
  const originalAddListener = ipcRenderer.addListener.bind(ipcRenderer);
  const originalOnce = ipcRenderer.once.bind(ipcRenderer);
  ipc.on = ((channel: string, listener: Parameters<typeof ipcRenderer.on>[1]) =>
    originalOn(channel, wrapOfficialModelListIpcRendererListener(channel, listener))) as typeof ipcRenderer.on;
  ipc.addListener = ((channel: string, listener: Parameters<typeof ipcRenderer.addListener>[1]) =>
    originalAddListener(channel, wrapOfficialModelListIpcRendererListener(channel, listener))) as typeof ipcRenderer.addListener;
  ipc.once = ((channel: string, listener: Parameters<typeof ipcRenderer.once>[1]) =>
    originalOnce(channel, wrapOfficialModelListIpcRendererListener(channel, listener))) as typeof ipcRenderer.once;
  ipc.__codexppOfficialModelListIpcRendererResponsePatchInstalled = true;
  officialModelListIpcRendererResponsePatchInstalled = true;
  wrapExistingOfficialModelListIpcRendererListeners("install");
  for (const delayMs of [250, 1_000, 3_000]) {
    setTimeout(() => wrapExistingOfficialModelListIpcRendererListeners(`delay-${delayMs}`), delayMs);
  }
  fileLog("official GPT-5.6 ipcRenderer model/list response patch installed");
}

function wrapOfficialModelListIpcRendererListener(
  channel: string,
  listener: Parameters<typeof ipcRenderer.on>[1],
): Parameters<typeof ipcRenderer.on>[1] {
  if (channel !== DESKTOP_MESSAGE_FOR_VIEW || typeof listener !== "function") return listener;
  try {
    const listenerCache = officialModelListIpcRendererListeners;
    if (!listenerCache || typeof listenerCache.get !== "function" || typeof listenerCache.set !== "function") {
      fileLog("official GPT-5.6 ipcRenderer listener cache unavailable; leaving listener unchanged");
      return listener;
    }
    const cached = listenerCache.get(listener as unknown as object);
    if (cached) return cached;
    const wrapped = ((event: unknown, ...args: unknown[]) => {
      const nextArgs = args.length > 0
        ? [patchOfficialGpt56ModelListResponseMessage(args[0], "ipcRenderer"), ...args.slice(1)]
        : args;
      return (listener as unknown as (...innerArgs: unknown[]) => unknown)(event, ...nextArgs);
    }) as Parameters<typeof ipcRenderer.on>[1];
    listenerCache.set(listener as unknown as object, wrapped);
    listenerCache.set(wrapped as unknown as object, wrapped);
    return wrapped;
  } catch (e) {
    fileLog("official GPT-5.6 ipcRenderer listener wrap skipped", errorLikeToLog(e));
    return listener;
  }
}

function wrapExistingOfficialModelListIpcRendererListeners(reason: string): void {
  try {
    const listeners = ipcRenderer.listeners(DESKTOP_MESSAGE_FOR_VIEW) as Parameters<typeof ipcRenderer.on>[1][];
    let wrappedCount = 0;
    for (const listener of listeners) {
      const wrapped = wrapOfficialModelListIpcRendererListener(DESKTOP_MESSAGE_FOR_VIEW, listener);
      if (wrapped === listener) continue;
      ipcRenderer.removeListener(DESKTOP_MESSAGE_FOR_VIEW, listener);
      ipcRenderer.on(DESKTOP_MESSAGE_FOR_VIEW, wrapped);
      wrappedCount += 1;
    }
    if (wrappedCount > 0 || !officialModelListExistingIpcRendererResponsePatchLogged || reason.startsWith("delay-")) {
      officialModelListExistingIpcRendererResponsePatchLogged = true;
      fileLog("official GPT-5.6 existing ipcRenderer model/list listeners wrapped", {
        reason,
        total: listeners.length,
        wrapped: wrappedCount,
      });
    }
  } catch (e) {
    fileLog("official GPT-5.6 existing ipcRenderer model/list listener wrap failed", errorLikeToLog(e));
  }
}

function installOfficialDesktopIpcRendererInvokePatch(): void {
  if (officialDesktopIpcRendererInvokePatchInstalled) return;
  const ipc = ipcRenderer as unknown as {
    invoke: typeof ipcRenderer.invoke;
    __codexppOfficialDesktopInvokePatchInstalled?: boolean;
  };
  if (ipc.__codexppOfficialDesktopInvokePatchInstalled === true) {
    officialDesktopIpcRendererInvokePatchInstalled = true;
    return;
  }
  const originalInvoke = ipcRenderer.invoke.bind(ipcRenderer);
  ipc.invoke = (async (channel: string, ...args: unknown[]) => {
    if (channel === DESKTOP_MESSAGE_FROM_VIEW && args.length > 0) {
      await rememberOfficialModelListRendererRequest(args[0]);
      if (await maybeRespondToOfficialApiAuthStatusRequest(args[0])) return undefined;
    }
    return originalInvoke(channel, ...args);
  }) as typeof ipcRenderer.invoke;
  ipc.__codexppOfficialDesktopInvokePatchInstalled = true;
  officialDesktopIpcRendererInvokePatchInstalled = true;
  fileLog("official desktop ipcRenderer.invoke patch installed");
}

function scheduleOfficialModelListRequestCapturePatch(): void {
  const tryPatch = (attempt: number) => {
    if (officialGpt56BridgeRequestPatchInstalled) return;
    const bridge = (window as unknown as {
      electronBridge?: { sendMessageFromView?: (message: unknown) => Promise<unknown> };
    }).electronBridge;
    if (!bridge || typeof bridge.sendMessageFromView !== "function") {
      if (attempt < 40) setTimeout(() => tryPatch(attempt + 1), 50);
      return;
    }
    const original = bridge.sendMessageFromView;
    try {
      bridge.sendMessageFromView = async function patchedSendMessageFromView(this: unknown, message: unknown) {
        await rememberOfficialModelListRendererRequest(message);
        if (await maybeRespondToOfficialApiAuthStatusRequest(message)) return undefined;
        return original.call(this, message);
      };
      officialGpt56BridgeRequestPatchInstalled = true;
      fileLog("official GPT-5.6 model/list request capture installed");
    } catch (e) {
      fileLog("official GPT-5.6 model/list request capture failed", errorLikeToLog(e));
    }
  };
  tryPatch(0);
}

async function rememberOfficialModelListRendererRequest(message: unknown): Promise<void> {
  const record = asRecord(message);
  if (!record || record.type !== OFFICIAL_APP_SERVER_REQUEST_TYPE) return;
  const request = asRecord(record.request);
  if (!request || textValue(request.method) !== OFFICIAL_MODEL_LIST_METHOD) return;
  try {
    await ipcRenderer.invoke(ACTIVE_AI_OPEN_TOOL_MODEL_CATALOG_REFRESH_CHANNEL);
  } catch (error) {
    fileLog("AiOpenTool model picker catalog refresh failed", errorLikeToLog(error));
  }
  const policy = await reconcileActiveModelCatalogCache("model-list-request");
  const id = textValue(request.id);
  if (id && policy.authoritativeCatalog) {
    authoritativeModelListRequestPolicies.set(id, policy);
  } else if (id) {
    authoritativeModelListRequestPolicies.delete(id);
  }
  if (id && policy.injectOfficialGpt56) {
    officialGpt56ModelListRequestIds.add(id);
  } else if (id) {
    officialGpt56ModelListRequestIds.delete(id);
  }
}

async function maybeRespondToOfficialApiAuthStatusRequest(message: unknown): Promise<boolean> {
  const record = asRecord(message);
  if (!record || record.type !== OFFICIAL_APP_SERVER_REQUEST_TYPE) return false;
  const request = asRecord(record.request);
  if (!request || textValue(request.method) !== OFFICIAL_AUTH_STATUS_METHOD) return false;
  const id = textValue(request.id);
  if (!id) return false;
  if (!(await shouldShimOfficialApiAuthStatus())) return false;
  const hostId = textValue(record.hostId) ?? "local";
  const response = {
    type: OFFICIAL_APP_SERVER_RESPONSE_TYPE,
    hostId,
    message: {
      id,
      result: {
        openAIAuth: null,
        authMethod: "apikey",
        requiresAuth: false,
        email: null,
        planAtLogin: null,
        accountId: null,
        userId: null,
      },
    },
  };
  queueMicrotask(() => {
    window.dispatchEvent(new MessageEvent("message", { data: response }));
  });
  fileLog("official auth status shimmed for API provider", { id, hostId, authMethod: "apikey" });
  return true;
}

async function shouldShimOfficialApiAuthStatus(): Promise<boolean> {
  const now = Date.now();
  if (officialApiAuthStatusShimCache && now - officialApiAuthStatusShimCache.checkedAt < 2_000) {
    return officialApiAuthStatusShimCache.enabled;
  }
  let enabled = false;
  try {
    const active = await ipcRenderer.invoke("codexpp:get-active-agent-provider");
    enabled = typeof active === "string" && active !== "codex-native";
  } catch (e) {
    fileLog("official auth status shim provider check failed", errorLikeToLog(e));
  }
  officialApiAuthStatusShimCache = { checkedAt: now, enabled };
  return enabled;
}

function looksLikeOfficialModelListResult(result: unknown): boolean {
  const record = asRecord(result);
  const models = Array.isArray(record?.models) ? record.models : Array.isArray(result) ? result : null;
  if (!models) return false;
  const ids = new Set(models.map((entry) => officialModelEntryId(entry)?.toLowerCase()).filter(Boolean));
  return (
    ids.has(OFFICIAL_GPT56_LEGACY_DEFAULT_MODEL) &&
    OFFICIAL_GPT56_ALLOWED_MODELS.some((model) => !ids.has(model))
  );
}

function patchOfficialGpt56ModelListResponseMessage(
  message: unknown,
  source: string,
  mutate = false,
): unknown {
  const record = asRecord(message);
  if (!record || record.type !== OFFICIAL_APP_SERVER_RESPONSE_TYPE) return message;
  const responseField = getOfficialAppServerResponseField(record);
  if (!responseField) return message;
  const response = asRecord(record[responseField]);
  const responseId = textValue(response?.id);
  const result = response?.result;
  const authoritativePolicy = responseId ? authoritativeModelListRequestPolicies.get(responseId) ?? null : null;
  if (responseId) authoritativeModelListRequestPolicies.delete(responseId);
  const shouldPatchOfficial = activeModelCatalogPolicyCache?.injectOfficialGpt56 === true && Boolean(
    (responseId && officialGpt56ModelListRequestIds.delete(responseId)) ||
    looksLikeOfficialModelListResult(result),
  );
  if ((!shouldPatchOfficial && !authoritativePolicy) || !response) return message;
  const patched = authoritativePolicy
    ? patchAuthoritativeModelListResult(result, authoritativePolicy)
    : patchOfficialGpt56ModelListResult(result);
  if (patched === result) return message;
  const authoritativeOutput = authoritativePolicy
    ? authoritativeModelListOutputSummary(patched)
    : null;
  fileLog(authoritativePolicy
    ? "AiOpenTool authoritative model/list response patched"
    : "official GPT-5.6 model/list response patched", {
    source,
    responseId,
    ...(authoritativePolicy
      ? {
          applied: authoritativeOutput?.shape !== "unknown",
          responseShape: authoritativeOutput?.shape ?? "unknown",
          expectedModelCount: authoritativePolicy.models.length,
          actualModelCount: authoritativeOutput?.models.length ?? 0,
          exactMatch: authoritativeOutput
            ? modelIdSetsExactlyEqual(authoritativePolicy.models, authoritativeOutput.models)
            : false,
        }
      : { model: OFFICIAL_GPT56_SOL_MODEL }),
  });
  if (mutate) {
    response.result = patched;
    return message;
  }
  return {
    ...record,
    [responseField]: {
      ...response,
      result: patched,
    },
  };
}

function patchAuthoritativeModelListResult(
  result: unknown,
  policy: ActiveModelCatalogPolicy,
): unknown {
  const allowedModels = uniqueModelIds(policy.models);
  if (Array.isArray(result)) {
    return patchAuthoritativeModelListArray(
      result,
      allowedModels,
      policy.defaultModel,
      policy.officialModelCatalogLoadPatchMode,
    );
  }
  const record = asRecord(result);
  if (!record) return result;
  const listField = Array.isArray(record.models)
    ? "models"
    : Array.isArray(record.data)
      ? "data"
      : null;
  const models = listField ? record[listField] as unknown[] : null;
  if (!listField || !models) return result;
  const patchedModels = patchAuthoritativeModelListArray(
    models,
    allowedModels,
    policy.defaultModel,
    policy.officialModelCatalogLoadPatchMode,
  );
  const selectedModel = authoritativeDefaultModel(policy.defaultModel, allowedModels);
  const selectedEntry = asRecord(
    patchedModels.find((entry) => officialModelEntryId(entry) === selectedModel),
  ) ?? {};
  const patched: Record<string, unknown> = {
    ...record,
    [listField]: patchedModels,
  };
  if (listField === "models") {
    patched.availableModels = [...allowedModels];
    patched.available_models = [...allowedModels];
    patched.defaultModel = patchAuthoritativeDefaultValue(record.defaultModel, selectedEntry, selectedModel);
    patched.default_model = patchAuthoritativeDefaultValue(record.default_model, selectedEntry, selectedModel);
  } else {
    if ("nextCursor" in patched) patched.nextCursor = null;
    if ("next_cursor" in patched) patched.next_cursor = null;
  }
  return patched;
}

function patchAuthoritativeModelListArray(
  models: unknown[],
  allowedModels: readonly string[],
  requestedDefault: string | null,
  reasoningPatchMode: OfficialModelCatalogLoadPatchModeV1,
): unknown[] {
  const byId = new Map<string, Record<string, unknown>>();
  for (const entry of models) {
    const record = asRecord(entry);
    const id = officialModelEntryId(record);
    if (record && id && !byId.has(id.toLowerCase())) byId.set(id.toLowerCase(), record);
  }
  const base = asRecord(models[0]) ?? {};
  const selectedModel = authoritativeDefaultModel(requestedDefault, allowedModels);
  return allowedModels.map((modelId) => {
    const existing = byId.get(modelId.toLowerCase());
    const next: Record<string, unknown> = {
      ...(existing ?? base),
      id: modelId,
      slug: modelId,
      model: modelId,
    };
    const displayName = authoritativeModelDisplayName(modelId, existing);
    next.name = displayName;
    next.displayName = displayName;
    next.display_name = displayName;
    if ("title" in next) next.title = displayName;
    if ("label" in next) next.label = displayName;
    if ("description" in next) next.description = modelId;
    for (const key of ["upgrade", "upgradeInfo", "upgrade_info"]) {
      if (key in next) next[key] = null;
    }
    if ("isDefault" in next) next.isDefault = modelId === selectedModel;
    if ("is_default" in next) next.is_default = modelId === selectedModel;
    if ("hidden" in next) next.hidden = false;
    const sanitized = stripUnsupportedAuthoritativeReasoning(next);
    const fallback = stripUnsupportedAuthoritativeReasoning(existing ?? base);
    return normalizeAuthoritativeModelReasoning(applyOfficialModelCatalogLoadReasoningPatch(
      sanitized,
      fallback,
      reasoningPatchMode,
    ));
  });
}

function authoritativeModelDisplayName(
  modelId: string,
  existing: Record<string, unknown> | undefined,
): string {
  if (OFFICIAL_GPT56_ALLOWED_MODELS.includes(
    modelId.toLowerCase() as typeof OFFICIAL_GPT56_ALLOWED_MODELS[number],
  )) {
    return officialGpt56ModelLabel(modelId.toLowerCase());
  }
  if (existing && officialModelEntryId(existing)?.toLowerCase() === modelId.toLowerCase()) {
    for (const value of [
      existing.display_name,
      existing.displayName,
      existing.name,
      existing.label,
      existing.title,
    ]) {
      const label = textValue(value);
      if (label) return label;
    }
  }
  return modelId;
}

function normalizeAuthoritativeModelReasoning(entry: Record<string, unknown>): Record<string, unknown> {
  const next = { ...entry };
  const supportedKeys = [
    "supportedReasoningEfforts",
    "supported_reasoning_efforts",
    "supportedReasoningLevels",
    "supported_reasoning_levels",
  ];
  const allowed = supportedKeys.flatMap((key) => {
    const values = next[key];
    if (!Array.isArray(values)) return [];
    return values.map((value) => {
      if (typeof value === "string") return value.trim().toLowerCase();
      const record = asRecord(value);
      return (textValue(record?.reasoningEffort) ?? textValue(record?.reasoning_effort) ??
        textValue(record?.effort) ?? textValue(record?.level))?.toLowerCase() ?? null;
    }).filter((value): value is string => Boolean(value));
  });
  const fallback = ["high", "medium", "low", "minimal"]
    .find((value) => allowed.includes(value)) ?? allowed[0] ?? "high";
  for (const key of [
    "defaultReasoningEffort",
    "default_reasoning_effort",
    "defaultReasoningLevel",
    "default_reasoning_level",
  ]) {
    if (!(key in next)) continue;
    const current = textValue(next[key])?.toLowerCase();
    if (!current || !allowed.includes(current)) next[key] = fallback;
  }
  return next;
}

function authoritativeDefaultModel(requested: string | null, models: readonly string[]): string | null {
  if (!requested) return models[0] ?? null;
  return models.find((model) => model.toLowerCase() === requested.toLowerCase()) ?? models[0] ?? null;
}

function patchAuthoritativeDefaultValue(
  value: unknown,
  selectedEntry: Record<string, unknown>,
  selectedModel: string | null,
): unknown {
  if (!selectedModel) return null;
  if (typeof value === "string") return selectedModel;
  const record = asRecord(value);
  return record ? { ...record, ...selectedEntry, id: selectedModel, slug: selectedModel, model: selectedModel } : selectedEntry;
}

function authoritativeModelListOutputSummary(result: unknown): {
  shape: "array" | "models" | "data" | "unknown";
  models: string[];
} {
  const record = asRecord(result);
  const shape = Array.isArray(result)
    ? "array"
    : Array.isArray(record?.models)
      ? "models"
      : Array.isArray(record?.data)
        ? "data"
        : "unknown";
  const entries = shape === "array"
    ? result as unknown[]
    : shape === "models"
      ? record?.models as unknown[]
      : shape === "data"
        ? record?.data as unknown[]
        : [];
  return {
    shape,
    models: entries.map(officialModelEntryId).filter((model): model is string => Boolean(model)),
  };
}

function modelIdSetsExactlyEqual(expected: readonly string[], actual: readonly string[]): boolean {
  return JSON.stringify([...expected].sort()) === JSON.stringify([...actual].sort());
}

function stripUnsupportedAuthoritativeReasoning(entry: Record<string, unknown>): Record<string, unknown> {
  const next = { ...entry };
  for (const key of [
    "supportedReasoningEfforts",
    "supported_reasoning_efforts",
    "supportedReasoningLevels",
    "supported_reasoning_levels",
  ]) {
    const values = next[key];
    if (!Array.isArray(values)) continue;
    next[key] = values.filter((value) => {
      if (typeof value === "string") return !/^(?:max|ultra)$/i.test(value.trim());
      const record = asRecord(value);
      const effort = textValue(record?.reasoningEffort) ?? textValue(record?.reasoning_effort) ??
        textValue(record?.effort) ?? textValue(record?.level);
      return !effort || !/^(?:max|ultra)$/i.test(effort);
    });
  }
  return next;
}

function patchOfficialGpt56ModelListResult(result: unknown): unknown {
  if (Array.isArray(result)) {
    return patchOfficialGpt56ModelListArray(result);
  }
  const record = asRecord(result);
  const models = Array.isArray(record?.models) ? record.models : null;
  if (!record || !models) return result;
  const patchedModels = patchOfficialGpt56ModelListArray(models);
  if (patchedModels === models) return result;
  const defaultModel = asRecord(patchedModels.find((entry) => officialModelEntryId(entry) === OFFICIAL_GPT56_SOL_MODEL)) ??
    asRecord(models.find((entry) => officialModelEntryId(entry)?.toLowerCase() === OFFICIAL_GPT56_SOL_MODEL)) ??
    asRecord(patchedModels[0]);
  return {
    ...record,
    models: patchedModels,
    availableModels: prependOfficialModelIds(record.availableModels, OFFICIAL_GPT56_ALLOWED_MODELS),
    available_models: prependOfficialModelIds(record.available_models, OFFICIAL_GPT56_ALLOWED_MODELS),
    defaultModel: patchOfficialDefaultModel(record.defaultModel, defaultModel ?? {}),
    default_model: patchOfficialDefaultModel(record.default_model, defaultModel ?? {}),
  };
}

function patchOfficialGpt56ModelListArray(models: unknown[]): unknown[] {
  const ids = new Set(models.map((entry) => officialModelEntryId(entry)?.toLowerCase()).filter(Boolean));
  const missingModels = OFFICIAL_GPT56_ALLOWED_MODELS.filter((model) => !ids.has(model));
  if (missingModels.length === 0) {
    return models;
  }
  const base = asRecord(models.find((entry) =>
    officialModelEntryId(entry)?.toLowerCase() === OFFICIAL_GPT56_LEGACY_DEFAULT_MODEL
  )) ?? asRecord(models[0]);
  if (!base) return models;
  const inserted = missingModels.map((model) => officialGpt56ModelEntryFromBase(base, model));
  return [...inserted, ...models.map(normalizeOfficialGpt56ModelEntry)];
}

function officialGpt56ModelEntryFromBase(base: Record<string, unknown>, modelId = OFFICIAL_GPT56_SOL_MODEL): Record<string, unknown> {
  const next: Record<string, unknown> = { ...base };
  const label = officialGpt56ModelLabel(modelId);
  next.id = modelId;
  next.slug = modelId;
  next.model = modelId;
  next.name = label;
  next.displayName = label;
  next.display_name = label;
  if (typeof next.description === "string") next.description = next.description.replace(/gpt-5\.5|GPT-5\.5/g, "GPT-5.6");
  if (typeof next.label === "string") next.label = label;
  if ("isDefault" in next) next.isDefault = modelId === OFFICIAL_GPT56_SOL_MODEL;
  if ("is_default" in next) next.is_default = modelId === OFFICIAL_GPT56_SOL_MODEL;
  if ("hidden" in next) next.hidden = false;
  if ("visibility" in next) next.visibility = "list";
  if ("priority" in next) next.priority = 0;
  return next;
}

function normalizeOfficialGpt56ModelEntry(entry: unknown): unknown {
  const record = asRecord(entry);
  if (!record) return entry;
  const modelId = officialModelEntryId(record)?.toLowerCase();
  if (modelId !== OFFICIAL_GPT56_LEGACY_DEFAULT_MODEL && !OFFICIAL_GPT56_ALLOWED_MODELS.includes(modelId as typeof OFFICIAL_GPT56_ALLOWED_MODELS[number])) {
    return entry;
  }
  const next = { ...record };
  if (modelId && OFFICIAL_GPT56_ALLOWED_MODELS.includes(modelId as typeof OFFICIAL_GPT56_ALLOWED_MODELS[number])) {
    const label = officialGpt56ModelLabel(modelId);
    next.name = label;
    next.displayName = label;
    next.display_name = label;
    if ("hidden" in next) next.hidden = false;
  }
  if ("isDefault" in next) next.isDefault = modelId === OFFICIAL_GPT56_SOL_MODEL;
  if ("is_default" in next) next.is_default = modelId === OFFICIAL_GPT56_SOL_MODEL;
  return next;
}

function patchOfficialDefaultModel(value: unknown, gpt56: Record<string, unknown>): unknown {
  if (typeof value === "string") return OFFICIAL_GPT56_SOL_MODEL;
  const record = asRecord(value);
  if (record) return officialGpt56ModelEntryFromBase(record, OFFICIAL_GPT56_SOL_MODEL);
  return gpt56;
}

function prependOfficialModelIds(value: unknown, modelIds: readonly string[]): unknown {
  if (!Array.isArray(value)) return value;
  return [...modelIds, ...value.filter((entry) => typeof entry !== "string" || !modelIds.includes(entry))];
}

function officialGpt56ModelLabel(modelId: string): string {
  if (modelId === OFFICIAL_GPT56_SOL_MODEL) return "GPT-5.6 Sol";
  if (modelId === OFFICIAL_GPT56_TERRA_MODEL) return "GPT-5.6 Terra";
  if (modelId === OFFICIAL_GPT56_LUNA_MODEL) return "GPT-5.6 Luna";
  return "GPT-5.6";
}

function officialModelEntryId(value: unknown): string | undefined {
  const record = asRecord(value);
  if (!record) return undefined;
  return textValue(record.model) ?? textValue(record.slug) ?? textValue(record.id);
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" ? value as Record<string, unknown> : null;
}

function getOfficialAppServerResponsePayload(record: Record<string, unknown>): Record<string, unknown> | null {
  const field = getOfficialAppServerResponseField(record);
  return field ? asRecord(record[field]) : null;
}

function getOfficialAppServerResponseField(record: Record<string, unknown>): "message" | "response" | null {
  if (asRecord(record.message)) return "message";
  if (asRecord(record.response)) return "response";
  return null;
}

function textValue(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  const trimmed = value.trim();
  return trimmed ? trimmed : undefined;
}

async function boot() {
  fileLog("boot start", { readyState: document.readyState });
  if (isConversationFileManagerDocument()) {
    startConversationFileManager();
    fileLog("standalone conversation file manager ready");
    return;
  }
  if (!preloadDocumentSupportsApplicationBoot()) {
    fileLog("boot skipped for non-application document", {
      protocol: safePreloadDocumentProtocol(),
    });
    return;
  }
  try {
    // A missing or slow fingerprint binding must not prevent the independent
    // settings/sidebar injectors from starting. The channel bridge has its
    // own safe fallback and bounded IPC lookup.
    await startChannelPanelBridge().catch((error) => {
      fileLog("channel floating panel bridge degraded", String(error));
    });
    fileLog("channel floating panel bridge installed");
    startCodexSessionSidebarVisibilityFilter();
    fileLog("session source sidebar filter started");
    if (PRELOAD_DIAGNOSTIC_SLICE !== "boot-feature-only") {
      if (PRELOAD_DIAGNOSTIC_SLICE !== "boot-sidebar-bubble-only") {
        startNonOfficialNavigationFilter();
        fileLog("non-official navigation filter started");
        startSettingsInjector();
        fileLog("settings injector started");
      } else {
        fileLog("settings injector skipped for diagnostic bisection");
      }
      if (PRELOAD_DIAGNOSTIC_SLICE !== "boot-settings-only") {
        startModelAccessSidebarInjector();
        fileLog("model access main sidebar injector started");
        startNonOfficialBalanceSidebarInjector();
        fileLog("non-official balance main sidebar injector started");
        startAiOpenToolRelayLatencyIndicator();
        fileLog("AiOpenTool relay latency indicator started");
        subscribeXiaobaiLaunchBubble();
        fileLog("xiaobai launch bubble bridge ready");
        startConversationFileManager();
        fileLog("conversation file manager ready");
      } else {
        fileLog("sidebar and launch bubble skipped for diagnostic bisection");
      }
    } else {
      fileLog("boot UI group skipped for diagnostic bisection");
    }
    subscribePluginEnabledChanges();
    if (
      PRELOAD_DIAGNOSTIC_SLICE === "boot-ui-only" ||
      PRELOAD_DIAGNOSTIC_SLICE === "boot-settings-only" ||
      PRELOAD_DIAGNOSTIC_SLICE === "boot-sidebar-bubble-only"
    ) {
      fileLog("feature runtime group skipped for diagnostic bisection");
    } else if (await isPluginEnabled()) {
      await startFeatureRuntime();
    } else {
      fileLog("plugin switch disabled; feature runtime skipped");
    }
    fileLog("boot complete");
  } catch (e) {
    fileLog("boot FAILED", String((e as Error)?.stack ?? e));
    console.error("[codex-plusplus] preload boot failed:", e);
  }
}

function isConversationFileManagerDocument(): boolean {
  try {
    return window.location.protocol === "data:"
      && window.location.hash === "#codexpp-conversation-file-manager-v1";
  } catch {
    return false;
  }
}

function preloadDocumentSupportsApplicationBoot(): boolean {
  return safePreloadDocumentProtocol() !== "data:";
}

function safePreloadDocumentProtocol(): string {
  try {
    return String(window.location.protocol || "").toLowerCase();
  } catch {
    return "unavailable";
  }
}

async function isPluginEnabled(): Promise<boolean> {
  try {
    const config = await ipcRenderer.invoke("codexpp:get-config") as { enabled?: boolean };
    return config.enabled !== false;
  } catch {
    return true;
  }
}

async function startFeatureRuntime(): Promise<void> {
  if (featureRuntimeStarted) return;
  subagentModelLabels ??= startSubagentModelLabels(document, ids => ipcRenderer.invoke(SUBAGENT_MODEL_LABEL_CHANNEL, ids) as Promise<SubagentModelLabel[]>);
  startXiaobaiChatGuide();
  startGeneratedImagePreviewBridge();
  startQuotaRedPacketCard();
  void startTeamSideHistory().catch(e => fileLog("team side history unavailable", String((e as Error)?.message ?? e)));
  void startTeamProjectEntry().catch(() => fileLog("team project entry unavailable"));
  fileLog("xiaobai context guide started");
  await startTweakHost();
  fileLog("tweak host started");
  await mountManager();
  fileLog("manager mounted");
  subscribeReload();
  featureRuntimeStarted = true;
}

function stopFeatureRuntime(): void {
  subagentModelLabels?.stop();
  subagentModelLabels = undefined;
  stopXiaobaiChatGuide();
  stopQuotaRedPacketCard();
  stopTeamSideHistory();
  stopTeamProjectEntry();
  teardownTweakHost();
  featureRuntimeStarted = false;
  fileLog("feature runtime stopped");
}

function subscribePluginEnabledChanges(): void {
  ipcRenderer.on("codexpp:active-agent-provider-model-changed", () => subagentModelLabels?.invalidate());
  ipcRenderer.on("codexpp:plugin-enabled-changed", (_event, payload) => {
    const enabled = payload && typeof payload === "object" && (payload as { enabled?: unknown }).enabled !== false;
    if (enabled) {
      void startFeatureRuntime().catch((e) => {
        fileLog("feature runtime restart FAILED", String((e as Error)?.stack ?? e));
      });
      return;
    }
    stopFeatureRuntime();
  });
}

// Hot reload: gated behind a small in-flight lock so a flurry of fs events
// doesn't reentrantly tear down the host mid-load.
let reloading: Promise<void> | null = null;
function subscribeReload(): void {
  if (reloadSubscribed) return;
  reloadSubscribed = true;
  ipcRenderer.on("codexpp:tweaks-changed", () => {
    if (reloading) return;
    reloading = (async () => {
      try {
        console.info("[codex-plusplus] hot-reloading tweaks");
        teardownTweakHost();
        await startTweakHost();
        await mountManager();
      } catch (e) {
        console.error("[codex-plusplus] hot reload failed:", e);
      } finally {
        reloading = null;
      }
    })();
  });
}

function installBrowserUiHostBridge(): void {
  const workerListeners = new Map<string, (...args: unknown[]) => void>();

  ipcRenderer.on(BROWSER_UI_CONNECT_PORT, (event) => {
    const [port] = event.ports;
    if (!port) return;
    window.postMessage({ type: "connect-app-host", port }, "*", [port]);
  });

  ipcRenderer.on(BROWSER_UI_BRIDGE_REQUEST, async (_event, payload) => {
    const request = payload && typeof payload === "object"
      ? payload as { id?: unknown; method?: unknown; args?: unknown }
      : {};
    const id = typeof request.id === "string" ? request.id : "";
    const method = typeof request.method === "string" ? request.method : "";
    const args = Array.isArray(request.args) ? request.args : [];
    try {
      const value = await runBrowserUiBridgeMethod(method, args, workerListeners);
      ipcRenderer.send(BROWSER_UI_BRIDGE_RESPONSE, { id, ok: true, value });
    } catch (e) {
      ipcRenderer.send(BROWSER_UI_BRIDGE_RESPONSE, {
        id,
        ok: false,
        error: e instanceof Error ? e.message : String(e),
      });
    }
  });

  ipcRenderer.on(DESKTOP_MESSAGE_FOR_VIEW, (_event, message) => {
    ipcRenderer.send(BROWSER_UI_MESSAGE_FOR_VIEW, message);
  });

  ipcRenderer.on(DESKTOP_SYSTEM_THEME_UPDATED, (_event, value) => {
    ipcRenderer.send(BROWSER_UI_SYSTEM_THEME, value);
  });
}

async function runBrowserUiBridgeMethod(
  method: string,
  args: unknown[],
  workerListeners: Map<string, (...args: unknown[]) => void>,
): Promise<unknown> {
  switch (method) {
    case "snapshot":
      return ipcRenderer.sendSync(DESKTOP_GET_SHARED_OBJECT_SNAPSHOT) ?? {};
    case "systemTheme":
      return ipcRenderer.sendSync(DESKTOP_GET_SYSTEM_THEME_VARIANT);
    case "sentryOptions":
      return ipcRenderer.sendSync(DESKTOP_GET_SENTRY_INIT_OPTIONS);
    case "buildFlavor":
      return ipcRenderer.sendSync(DESKTOP_GET_BUILD_FLAVOR);
    case "usesOwlAppShell":
      return ipcRenderer.sendSync(DESKTOP_GET_USES_OWL_APP_SHELL) === true;
    case "sendMessageFromView":
      return ipcRenderer.invoke(DESKTOP_MESSAGE_FROM_VIEW, args[0]);
    case "sendWorkerMessageFromView":
      return ipcRenderer.invoke(desktopWorkerFromViewChannel(String(args[0])), args[1]);
    case "subscribeWorkerMessages":
      return subscribeBrowserUiWorkerMessages(String(args[0]), workerListeners);
    case "unsubscribeWorkerMessages":
      return unsubscribeBrowserUiWorkerMessages(String(args[0]), workerListeners);
    case "showContextMenu":
      return ipcRenderer.invoke(DESKTOP_SHOW_CONTEXT_MENU, args[0]);
    case "showApplicationMenu":
      return ipcRenderer.invoke(DESKTOP_SHOW_APPLICATION_MENU, {
        menuId: args[0],
        x: args[1],
        y: args[2],
      });
    case "getFastModeRolloutMetrics":
      return ipcRenderer.invoke(DESKTOP_GET_FAST_MODE_ROLLOUT_METRICS, args[0]);
    case "triggerSentryTestError":
      return ipcRenderer.invoke(DESKTOP_TRIGGER_SENTRY_TEST);
    default:
      throw new Error(`Unknown codex汉化增强版 browser UI bridge method: ${method}`);
  }
}

function subscribeBrowserUiWorkerMessages(
  workerId: string,
  workerListeners: Map<string, (...args: unknown[]) => void>,
): boolean {
  if (!/^[a-zA-Z0-9._:-]+$/.test(workerId)) throw new Error("invalid worker id");
  if (workerListeners.has(workerId)) return true;
  const listener = (_event: unknown, message: unknown) => {
    ipcRenderer.send(BROWSER_UI_WORKER_MESSAGE, workerId, message);
  };
  workerListeners.set(workerId, listener);
  ipcRenderer.on(desktopWorkerForViewChannel(workerId), listener);
  return true;
}

function unsubscribeBrowserUiWorkerMessages(
  workerId: string,
  workerListeners: Map<string, (...args: unknown[]) => void>,
): boolean {
  const listener = workerListeners.get(workerId);
  if (!listener) return true;
  workerListeners.delete(workerId);
  ipcRenderer.removeListener(desktopWorkerForViewChannel(workerId), listener);
  return true;
}
