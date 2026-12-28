import { sha256HexUtf8 } from "./sha256-portable";
import type { DesktopPermissionDefaultsContractV1 } from "./desktop-permission-defaults";

export type OfficialClientRuntimeFingerprintId =
  | "codex-26.602"
  | "chatgpt-26.707"
  | "chatgpt-26.715"
  | "chatgpt-26.721"
  | "chatgpt-26.721.11231"
  | "chatgpt-26.727.4816"
  | "chatgpt-26.727.6591"
  | "chatgpt-26.730.8199"
  | "chatgpt-26.803.5235"
  | "chatgpt-26.810.7004"
  | "chatgpt-26.818.3698"
  | "chatgpt-26.820.7780"
  | "chatgpt-26.825.5331"
  | "chatgpt-26.825.6671"
  | "chatgpt-26.831.2377"
  | "chatgpt-26.901.1978"
  | "chatgpt-26.901.5280"
  | "chatgpt-26.901.6511"
  | "chatgpt-26.908.9136"
  | "chatgpt-26.911.7940"
  | "chatgpt-26.1007.9446";

export type OfficialDesktopTurnAttachmentBindingV1 =
  | "legacy_mention_v1"
  | "official_attachment_prompt_v1";

export type OfficialModelCatalogLoadPatchModeV1 =
	| "preserve-native-reasoning-shape-v1"
	| "ensure-selectable-reasoning-objects-v1";

export interface OfficialModelCatalogLoadFingerprintV1 {
	contract: "official-model-catalog-load/v1";
	support: "supported";
	rendererModulePath: string;
	rendererModuleSha256: string;
	authoritativeReasoningPatchMode: OfficialModelCatalogLoadPatchModeV1;
}

export interface ComposerInteractionDomBinding {
  editorSelector: string;
  threadIdAttribute: string;
  /** Native row key can retain a draft alias after its conversation starts. */
  resolvedThreadIdAttribute?: string;
  selectedAttribute: string;
  selectedValue: "true";
  threadIdPrefix: "local:";
}
/** Reviewed official request/response boundaries; static proof is not live acceptance. */
export interface OfficialComposerModelSelectionFingerprint {
  contract: "composer-model-selection/v1";
  bindingId: string;
  modules: readonly { path: string; sha256: string; anchors: readonly string[] }[];
  requestTypes: readonly ["mcp-request", "thread-prewarm-start"];
  startMethod: "thread/start";
  responseType: "mcp-response";
  responseThreadPath: "message.result.thread.id";
  runtimeProbe: "draft-send-db-model-switch-restart-v1";
}
export interface OfficialComposerInteractionFingerprint {
  contract: "composer-interaction/v1";
  support: "supported";
  bindingId: string;
  rendererModulePath: string;
  rendererModuleSha256: string;
  dom: ComposerInteractionDomBinding;
  triggers: readonly ["selected-thread-change", "pointerdown", "enter"];
  draftSessionId: null;
  replay: "once-per-visit-no-polling";
}
export interface OfficialChannelPanelInteractionFingerprint {
  contract: "channel-panel-interaction/v1";
  support: "supported";
  bindingId: string;
  mountRootSelector: "body";
  rootId: "codexpp-channel-floating-panel-v1";
  stateChannel: "codexpp:channel-panel-state-v1";
  actionChannel: "codexpp:channel-panel-action-v1";
  readyChannel: "codexpp:channel-panel-ready-v1";
  contextChannel: "codexpp:channel-panel-context-v1";
  mountTriggers: readonly ["document-ready", "body-replaced", "visibility-resume"];
  actionTriggers: readonly ["channel-select", "panel-toggle", "panel-collapse"];
  selectionHitTarget?: "card";
}

export interface OfficialClientBundledPluginFingerprint {
  bundleId: string | null;
  chromeVersion: string;
  browserVersion: string;
  computerUseVersion: string;
  /** Chrome plugin scripts/browser-client.mjs. */
  browserClientSha256: string;
  /** Browser plugin scripts/browser-client.mjs. */
  browserPluginClientSha256: string;
  /** Reviewed process-env shim contract for both Chrome and Browser clients. */
  compatibility: "none" | "chrome-node-repl-process-env";
}

export const DESKTOP_RUNTIME_INJECTION_POINT_IDS = [
  "desktop_runtime.window_services",
  "desktop_runtime.primary_context",
  "desktop_runtime.connection_registry",
  "desktop_runtime.local_connection",
  "desktop_runtime.event_fanout",
  "desktop_runtime.active_discovery",
  "desktop_runtime.thread_query",
  "desktop_runtime.thread_mutation",
  "desktop_runtime.turn_start",
  "desktop_runtime.model_list",
  "desktop_runtime.turn_steer",
  "desktop_runtime.turn_interrupt",
] as const;

export type DesktopRuntimeInjectionPointId =
  (typeof DESKTOP_RUNTIME_INJECTION_POINT_IDS)[number];

export interface UnverifiedDesktopRuntimeInjectionPointBindingRef {
  certification: "unverified";
  bindingId: null;
  predicateId: null;
  capabilityDescriptorSha256: null;
  reason: "canonical-static-and-runtime-evidence-required";
}

export interface CertifiedDesktopRuntimeInjectionPointBindingRef {
  certification: "certified";
  bindingId: string;
  predicateId: string;
  capabilityDescriptorSha256: string;
}

export type DesktopRuntimeInjectionPointBindingRef =
  | UnverifiedDesktopRuntimeInjectionPointBindingRef
  | CertifiedDesktopRuntimeInjectionPointBindingRef;

interface DesktopRuntimeBridgeFingerprintMappingBase {
  profileRevision: string;
  contract: "desktop-runtime-control/v1";
}

export interface UnverifiedDesktopRuntimeBridgeFingerprintMapping
  extends DesktopRuntimeBridgeFingerprintMappingBase {
  support: "unverified";
  profileId: null;
  certifiedAt: null;
  certificationStatus: "canonical-evidence-required";
  injectionPoints: Readonly<
    Record<
      DesktopRuntimeInjectionPointId,
      UnverifiedDesktopRuntimeInjectionPointBindingRef
    >
  >;
}

export interface SupportedDesktopRuntimeBridgeFingerprintMapping
  extends DesktopRuntimeBridgeFingerprintMappingBase {
  support: "supported";
  profileId: string;
  certifiedAt: string;
  certificationStatus: "certified";
  /** Certified request shape; consumers must not infer this from a version. */
  threadListBindingId?: "thread_list_v1" | "thread_list_state_db_v1";
  /** Version-bound document/image mapping for the official turn/start request. */
  turnAttachmentBindingId: OfficialDesktopTurnAttachmentBindingV1;
  injectionPoints: Readonly<
    Record<
      DesktopRuntimeInjectionPointId,
      CertifiedDesktopRuntimeInjectionPointBindingRef
    >
  >;
}

export type DesktopRuntimeBridgeFingerprintMapping =
  | UnverifiedDesktopRuntimeBridgeFingerprintMapping
  | SupportedDesktopRuntimeBridgeFingerprintMapping;

export interface OfficialQuotaPacketAnchorFingerprint {
  contract: "quota-packet-anchor/v1";
  support: "supported";
  mode: "thread-read-bound-turn";
  /** Static proof that thread/read requests carry includeTurns. */
  staticInjectionPointId: "desktop_runtime.active_discovery";
  /** A real thread/read response must expose thread.turns with stable turn IDs. */
  runtimeProbe: "thread-read-include-turns-bound-turn-v1";
}

export interface OfficialConversationCardAnchorFingerprint {
	contract: "conversation-card-anchor/v1";
	support: "supported";
	/** 901 keeps a separate renderer anchor; later layouts use the shared slot. */
	bindingId?:
		| "chatgpt-26.901.1978-conversation-card-v1"
		| "chatgpt-26.901.5280-conversation-card-v1"
		| "chatgpt-26.901.6511-conversation-card-v1";
	/** Assistant message roots may move across renderer layouts; card insertion must stay after the exact root. */
	runtimeProbe: "assistant-message-root-stable-slot-v1";
	/** Balance and Answer recommendation cards share this exact conversation surface. */
	recommendationKinds: readonly ["balance-details", "original"];
}

export interface UnsupportedOfficialFeatureFingerprint {
  support: "unsupported";
  reason: "requires-chatgpt-26.727-exact";
}

export interface SupportedOfficialThreadGoalFingerprint {
  contract: "official-thread-goal/v1";
  support: "supported";
  bindingId: "app-server-thread-goal-v1";
  appServerExecutableSha256: string;
  protocolSchemaSha256: "629f3f53560dd4535d14d3c44ebe802d79619509ee6da43014c4a3368fae0530";
  methods: readonly ["thread/goal/set", "thread/goal/get", "thread/goal/clear"];
  notifications: readonly ["thread/goal/updated", "thread/goal/cleared"];
}

export type OfficialThreadGoalFingerprint =
  | UnsupportedOfficialFeatureFingerprint
  | SupportedOfficialThreadGoalFingerprint;

interface SupportedOfficialScheduledTasksFingerprintBase {
  contract: "official-scheduled-tasks/v1";
  support: "supported";
  bindingId: "official-automation-store-v1";
  statusValues: readonly ["ACTIVE", "PAUSED", "DELETED"];
  storageFields: readonly [
    "version", "id", "kind", "name", "prompt", "status", "rrule",
    "target_thread_id", "cwds", "next_run_at", "last_run_at",
    "created_at", "updated_at"
  ];
}

interface OfficialScheduledTasks26727Binding {
  modulePath: ".vite/build/src-CLstCQVF.js";
  moduleSha256: "d662544e3580a37ae09b619a3e16a2bce68656abfa23f9f1060858a7dd637851";
  exports: Readonly<{
    list: Readonly<{ exportName: "mr"; symbol: "xN" }>;
    get: Readonly<{ exportName: "lr"; symbol: "SN" }>;
    create: Readonly<{ exportName: "sr"; symbol: "EN" }>;
    update: Readonly<{ exportName: "br"; symbol: "DN" }>;
    delete: Readonly<{ exportName: "cr"; symbol: "ON" }>;
  }>;
}

interface OfficialScheduledTasks26730Binding {
  modulePath: ".vite/build/src-Bn_6ASpg.js";
  moduleSha256: "c8e77577a16b2f208c3a48109faf03e481fb4ab2a9e55958b6c39a7050df8eb9";
  exports: Readonly<{
    list: Readonly<{ exportName: "sr"; symbol: "RN" }>;
    get: Readonly<{ exportName: "nr"; symbol: "zN" }>;
    create: Readonly<{ exportName: "er"; symbol: "UN" }>;
    update: Readonly<{ exportName: "pr"; symbol: "WN" }>;
    delete: Readonly<{ exportName: "tr"; symbol: "GN" }>;
  }>;
}

interface OfficialScheduledTasks26803Binding {
  modulePath: ".vite/build/src-Cz_uUmVl.js";
  moduleSha256: "b8efa5cab5b8d8bf76176ce1c080fd910cc9c5b43c4aeea37bd74bdbf2d9841c";
  exports: Readonly<{
    list: Readonly<{ exportName: "lr"; symbol: "FN" }>;
    get: Readonly<{ exportName: "ir"; symbol: "IN" }>;
    create: Readonly<{ exportName: "nr"; symbol: "BN" }>;
    update: Readonly<{ exportName: "hr"; symbol: "VN" }>;
    delete: Readonly<{ exportName: "rr"; symbol: "HN" }>;
  }>;
}

interface OfficialScheduledTasks26810Binding {
  modulePath: ".vite/build/src-DhHWkTcG.js";
  moduleSha256: "900cdfac91e16091a1bb0a4d5f9f79af0e0447fc3824c11a28bf98c6f21d9554";
  exports: Readonly<{
    list: Readonly<{ exportName: "fr"; symbol: "QN" }>;
    get: Readonly<{ exportName: "sr"; symbol: "$N" }>;
    create: Readonly<{ exportName: "ar"; symbol: "rP" }>;
    update: Readonly<{ exportName: "vr"; symbol: "iP" }>;
    delete: Readonly<{ exportName: "or"; symbol: "aP" }>;
  }>;
}

interface OfficialScheduledTasks26818Binding {
  modulePath: ".vite/build/src-Bqg9CB1K.js";
  moduleSha256: "1f77082ae60de93613e6ffaad1d275606dfe95beb6f23ce02122f2bbc59071ee";
  exports: Readonly<{
    list: Readonly<{ exportName: "pr"; symbol: "dP" }>;
    get: Readonly<{ exportName: "cr"; symbol: "fP" }>;
    create: Readonly<{ exportName: "or"; symbol: "gP" }>;
    update: Readonly<{ exportName: "yr"; symbol: "_P" }>;
    delete: Readonly<{ exportName: "sr"; symbol: "vP" }>;
  }>;
}

export type SupportedOfficialScheduledTasksFingerprint =
  SupportedOfficialScheduledTasksFingerprintBase & (
    OfficialScheduledTasks26727Binding |
    OfficialScheduledTasks26730Binding |
    OfficialScheduledTasks26803Binding |
    OfficialScheduledTasks26810Binding |
    OfficialScheduledTasks26818Binding
  );

export type OfficialScheduledTasksFingerprint =
  | UnsupportedOfficialFeatureFingerprint
  | SupportedOfficialScheduledTasksFingerprint;

type CertifiedDesktopRuntimeSteerBindingId =
  | "turn_steer_legacy_v1"
  | "turn_steer_context_null_v1";

type CertifiedDesktopRuntimeThreadQueryBindingId =
  | "direct_request_v1"
  | "scheduled_request_v2"
  | "catalog_request_v3";

type CertifiedDesktopRuntimeEventFanoutBindingId =
  | "mcp_webview_envelope_v1"
  | "mcp_webview_envelope_approval_response_v2";

interface CertifiedDesktopRuntimeInjectionPointContract {
  readonly bindingId: string;
  readonly predicateId: string;
  readonly capabilityDescriptorSha256: string;
}

const CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS = Object.freeze({
  "desktop_runtime.window_services": {
    bindingId: "window_services_facade_v1",
    predicateId:
      "desktop_runtime.window_services.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "faf5b6d333b4f354df7049362fe1b28ae5e4410d35bfa1e7e2221ebce3856995",
  },
  "desktop_runtime.primary_context": {
    bindingId: "primary_window_context_v1",
    predicateId:
      "desktop_runtime.primary_context.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "4c5db2acbe9f067b3898abff5078a4002f2dc88f952cdc4b9793925ca7718484",
  },
  "desktop_runtime.connection_registry": {
    bindingId: "app_server_connection_registry_v1",
    predicateId:
      "desktop_runtime.connection_registry.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "558e161b176b348738c13a448f15281361067a6d1282cff52f4f3188690699bb",
  },
  "desktop_runtime.local_connection": {
    bindingId: "existing_local_connection_v1",
    predicateId:
      "desktop_runtime.local_connection.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "d73f8d45f611233c94651eeefc7cda170efa1eca7f6f10bf11aed9e3c8cd020c",
  },
  "desktop_runtime.event_fanout": {
    bindingId: "mcp_webview_envelope_v1",
    predicateId:
      "desktop_runtime.event_fanout.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "ae89c8ddce7efb81c98fb72ee72fbde294c17e190607330b59704d8bdcd46371",
  },
  "desktop_runtime.active_discovery": {
    bindingId: "paged_thread_list_v1",
    predicateId:
      "desktop_runtime.active_discovery.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "7bf0afbc4569fb11edaaee1216713cf0fd158243f2d349b3223217de64aeab11",
  },
  "desktop_runtime.thread_query": {
    bindingId: "thread_list_read_v1",
    predicateId:
      "desktop_runtime.thread_query.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "18c8fd328324ef562582c3e936b5802b9465038d51dac34cc755e072f0f75083",
  },
  "desktop_runtime.thread_mutation": {
    bindingId: "thread_mutation_v1",
    predicateId:
      "desktop_runtime.thread_mutation.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "699e22e3d7cb52e707ae79ab0c592c5dab569d38cde1df3d45e17ba487d5892a",
  },
  "desktop_runtime.turn_start": {
    bindingId: "turn_start_v1",
    predicateId:
      "desktop_runtime.turn_start.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "e56aab04189caedfbdceb2351db754e60efd98c50f22b330c80dc50eaade4a3d",
  },
  "desktop_runtime.model_list": {
    bindingId: "model_list_v1",
    predicateId:
      "desktop_runtime.model_list.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "2705e058275ff2721b50866f32509b70d7699e3083ed9c683630eeaf274973a1",
  },
  "desktop_runtime.turn_steer": {
    bindingId: "turn_steer_legacy_v1",
    predicateId:
      "desktop_runtime.turn_steer.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "a43542c4648e3575b25e0b707f467e9f6e964c49e7daf6dd57a9028ab70ef5a6",
  },
  "desktop_runtime.turn_interrupt": {
    bindingId: "turn_interrupt_v1",
    predicateId:
      "desktop_runtime.turn_interrupt.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "c9a09f55eba9f7414b2a6505664c70895839fa174a0a0cdefcfc7081cbbcb858",
  },
} satisfies Readonly<
  Record<
    DesktopRuntimeInjectionPointId,
    CertifiedDesktopRuntimeInjectionPointContract
  >
>);

const CERTIFIED_DESKTOP_RUNTIME_STEER_VARIANTS = Object.freeze({
  turn_steer_legacy_v1:
    CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS[
      "desktop_runtime.turn_steer"
    ],
  turn_steer_context_null_v1: {
    bindingId: "turn_steer_context_null_v1",
    predicateId:
      "desktop_runtime.turn_steer.ast-object-graph-call-edges-v1",
    capabilityDescriptorSha256:
      "a8a0560c397e5c81aba9bc5dcc129cfd07e6b2fab9191ffc7a7cc3d8b149ccb3",
  },
} satisfies Readonly<
  Record<
    CertifiedDesktopRuntimeSteerBindingId,
    CertifiedDesktopRuntimeInjectionPointContract
  >
>);

const CERTIFIED_DESKTOP_RUNTIME_THREAD_QUERY_VARIANTS = Object.freeze({
  catalog_request_v3: Object.freeze({
    "desktop_runtime.active_discovery": Object.freeze({
      bindingId: "paged_thread_list_catalog_request_v3",
      predicateId: "desktop_runtime.active_discovery.ast-object-graph-call-edges-v3",
      capabilityDescriptorSha256: "de5917b930448cd59c0986ea55507aa4ad5da4c9a81f71dd01bc217209a36416",
    }),
    "desktop_runtime.thread_query": Object.freeze({
      bindingId: "thread_list_read_catalog_request_v3",
      predicateId: "desktop_runtime.thread_query.ast-object-graph-call-edges-v3",
      capabilityDescriptorSha256: "51578f9e6327e1b1bb1cfd65b8aa552f65c33776f3f0721e3022ddb2567f3315",
    }),
  }),
  direct_request_v1: Object.freeze({
    "desktop_runtime.active_discovery":
      CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS[
        "desktop_runtime.active_discovery"
      ],
    "desktop_runtime.thread_query":
      CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS[
        "desktop_runtime.thread_query"
      ],
  }),
  scheduled_request_v2: Object.freeze({
    "desktop_runtime.active_discovery": Object.freeze({
      bindingId: "paged_thread_list_scheduled_request_v2",
      predicateId:
        "desktop_runtime.active_discovery.ast-object-graph-call-edges-v2",
      capabilityDescriptorSha256:
        "805cbd77421a070569bcf5caadc4fe1ecd6bf2cc44f4f918c8562aa02e147fbf",
    }),
    "desktop_runtime.thread_query": Object.freeze({
      bindingId: "thread_list_read_scheduled_request_v2",
      predicateId:
        "desktop_runtime.thread_query.ast-object-graph-call-edges-v2",
      capabilityDescriptorSha256:
        "27802f112ad73b86615fa89787a5a8a4e30fbe984c4e1075dc332f83e72e75e1",
    }),
  }),
} satisfies Readonly<
  Record<
    CertifiedDesktopRuntimeThreadQueryBindingId,
    Readonly<Record<
      "desktop_runtime.active_discovery" | "desktop_runtime.thread_query",
      CertifiedDesktopRuntimeInjectionPointContract
    >>
  >
>);

const CERTIFIED_DESKTOP_RUNTIME_EVENT_FANOUT_VARIANTS = Object.freeze({
  mcp_webview_envelope_v1:
    CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS[
      "desktop_runtime.event_fanout"
    ],
  mcp_webview_envelope_approval_response_v2: Object.freeze({
    bindingId: "mcp_webview_envelope_approval_response_v2",
    predicateId:
      "desktop_runtime.event_fanout.ast-object-graph-call-edges-v2",
    capabilityDescriptorSha256:
      "b44301f96446d32e99de4f83ad50fc3748475f0317f1d7a0ee8f8cb58567c271",
  }),
} satisfies Readonly<
  Record<
    CertifiedDesktopRuntimeEventFanoutBindingId,
    CertifiedDesktopRuntimeInjectionPointContract
  >
>);

const DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT =
  "2026-07-30T03:40:29.739Z";

const OFFICIAL_TURN_ATTACHMENT_BINDINGS = Object.freeze({
  "codex-26.602": "legacy_mention_v1",
  "chatgpt-26.707": "legacy_mention_v1",
  "chatgpt-26.715": "legacy_mention_v1",
  "chatgpt-26.721": "legacy_mention_v1",
  "chatgpt-26.721.11231": "legacy_mention_v1",
  "chatgpt-26.727.4816": "legacy_mention_v1",
  "chatgpt-26.727.6591": "legacy_mention_v1",
  "chatgpt-26.730.8199": "legacy_mention_v1",
  "chatgpt-26.803.5235": "legacy_mention_v1",
  "chatgpt-26.810.7004": "legacy_mention_v1",
  "chatgpt-26.818.3698": "legacy_mention_v1",
  "chatgpt-26.820.7780": "official_attachment_prompt_v1",
  "chatgpt-26.825.5331": "official_attachment_prompt_v1",
  "chatgpt-26.825.6671": "official_attachment_prompt_v1",
  "chatgpt-26.831.2377": "official_attachment_prompt_v1",
    "chatgpt-26.901.1978": "official_attachment_prompt_v1",
    "chatgpt-26.901.5280": "official_attachment_prompt_v1",
    "chatgpt-26.901.6511": "official_attachment_prompt_v1",
    "chatgpt-26.908.9136": "official_attachment_prompt_v1",
    "chatgpt-26.911.7940": "official_attachment_prompt_v1",
  "chatgpt-26.1007.9446": "official_attachment_prompt_v1",
} satisfies Readonly<
  Record<OfficialClientRuntimeFingerprintId, OfficialDesktopTurnAttachmentBindingV1>
>);

export function officialDesktopTurnAttachmentBindingV1(
  fingerprintId: OfficialClientRuntimeFingerprintId,
): OfficialDesktopTurnAttachmentBindingV1 {
  return OFFICIAL_TURN_ATTACHMENT_BINDINGS[fingerprintId];
}

export interface OfficialClientRuntimeFingerprint {
  id: OfficialClientRuntimeFingerprintId;
  outerVersion: string;
  internalVersion: string;
  executableName: "Codex.exe" | "ChatGPT.exe";
  originalAsarFileSha256: string;
  bundledPlugins: OfficialClientBundledPluginFingerprint;
  desktopRuntimeBridge: DesktopRuntimeBridgeFingerprintMapping;
  quotaPacketAnchor: OfficialQuotaPacketAnchorFingerprint;
	conversationCardAnchor?: OfficialConversationCardAnchorFingerprint;
  threadGoal: OfficialThreadGoalFingerprint;
  scheduledTasks: OfficialScheduledTasksFingerprint;
	conversationVisibility: OfficialConversationVisibilityFingerprint;
	desktopPermissionDefaults?: DesktopPermissionDefaultsContractV1;
	aiOpenToolRelayLatency?: OfficialAiOpenToolRelayLatencyFingerprint;
	modelCatalogLoad?: OfficialModelCatalogLoadFingerprintV1;
  composerInteraction?: OfficialComposerInteractionFingerprint;
  composerModelSelection?: OfficialComposerModelSelectionFingerprint;
  channelPanelInteraction?: OfficialChannelPanelInteractionFingerprint;
  enhancedSettingsUi?: {
    bindingId:
      | "chatgpt-26.901.1978-enhanced-settings-v1"
      | "chatgpt-26.901.5280-enhanced-settings-v1"
      | "chatgpt-26.901.6511-enhanced-settings-v1";
    legacyLayout: "back-to-app-groups";
			profileAnchor: "sidebar-bottom-0-profile-menu-v1";
    profileTriggerSelector?: never;
    modelAccessRoute: { ready: "bound-settings-mount"; retryCount: number; retryDelayMs: number };
    position: "before-personal";
  } | {
    bindingId: "chatgpt-26.911.7940-enhanced-settings-v1" | "chatgpt-26.1007.9446-enhanced-settings-v1";
    legacyLayout?: never;
		profileAnchor?: never;
    modelAccessRoute?: { ready: "bound-settings-mount"; retryCount: number; retryDelayMs: number };
    navigationSelector: "nav.sidebar-navigation";
    itemSelector: "button[data-settings-panel-slug]";
    sectionSelector: "[class~='group/nav-section']";
    profileLabelSelector: "[data-menu-row-content] > span.flex-1" | "div.flex.w-full.min-w-0 > span.flex-1";
    contentSelector: '[data-app-shell-focus-area="main"]';
    position: "before-personal";
    profileTriggerSelector?: 'button[aria-label="打开个人资料菜单"],button[aria-label="Open profile menu"]';
  };
  homeNavigationUi?: {
    bindingId: "chatgpt-26.911.7940-home-navigation-v1";
    itemSelector: 'button.sidebar-item:not([data-settings-panel-slug]):not([data-codexpp])';
    hiddenLabels: readonly string[];
  };
  teamNativeMutation?: {
    contract: "team-native-mutation-fence/v1";
    fingerprintId: "chatgpt-26.911.7940" | "chatgpt-26.1007.9446";
    modulePath: string;
    moduleSha256: string;
    internalRequestHook: "sendInternalRequest";
    desktopDispatchHook: "clientRequestQueue.dispatch";
    desktopSendHook: "clientRequestQueue.options.sendRequest";
    desktopFailureHook: "clientRequestQueue.fail";
    desktopQueuedCancellation: "clientRequestQueue.requestScheduler.dropUnsentRequest";
    mobilePreSendGuard: "sendAppServerRequest.beforeSend.afterEnsureReady";
    pendingMaps: readonly ["internalResponseHandlers", "clientRequestQueue.pendingRequests"];
  };
}

export interface OfficialConversationVisibilityFingerprint {
	contract: "official-conversation-visibility/v1";
	support: "supported";
	/** Official app-server requests that authoritatively identify the visible thread. */
	requestMethods: readonly ("thread/resume" | "thread/read")[];
}

export interface OfficialAiOpenToolRelayLatencyFingerprint {
	contract: "aiopentool-relay-latency-anchor/v1";
	layoutFingerprint:
		| "chatgpt-26.730.8199-main-shell-v1"
		| "chatgpt-26.803.5235-main-shell-v1"
		| "chatgpt-26.810.7004-main-shell-v1"
		| "chatgpt-26.818.3698-main-shell-v1"
		| "chatgpt-26.820.7780-main-shell-v1"
		| "chatgpt-26.825.5331-main-shell-v1"
		| "chatgpt-26.825.6671-main-shell-v1"
		| "chatgpt-26.831.2377-main-shell-v1"
		| "chatgpt-26.901.1978-main-shell-v1"
		| "chatgpt-26.901.5280-main-shell-v1"
		| "chatgpt-26.901.6511-main-shell-v1"
		| "chatgpt-26.908.9136-main-shell-v1"
		| "chatgpt-26.911.7940-main-shell-v1"
		| "chatgpt-26.1007.9446-main-shell-v1";
	support: "supported";
	anchor: "main-window-cache-panel-below";
	selector: "[data-codexpp-aiopentool-relay-latency]";
	availableTextPattern: "^⚡\\s*\\d+ ms$";
	unavailableText: "⚡—";
	rightGapMaxPx: 48;
	bottomGapMaxPx: 48;
	zIndex: 20;
}

export interface OfficialClientRuntimeFingerprintSelection {
  mode: "exact" | "nearest-compatible" | "provisional-compatible";
  rule: OfficialClientRuntimeFingerprint;
  observedOuterVersion: string;
  observedInternalVersion: string;
  observedAsarFileSha256: string;
  provisionalCompatibility?: DesktopRuntimeProvisionalCompatibilityV1;
}

export type CertifiedOfficialClientRuntimeFingerprintSelection =
  OfficialClientRuntimeFingerprintSelection & {
    mode: "exact";
    rule: OfficialClientRuntimeFingerprint & {
      desktopRuntimeBridge: SupportedDesktopRuntimeBridgeFingerprintMapping;
    };
  };

export type CompatibleOfficialClientRuntimeFingerprintSelection =
  OfficialClientRuntimeFingerprintSelection & {
    mode: "exact" | "provisional-compatible";
    rule: OfficialClientRuntimeFingerprint & {
      desktopRuntimeBridge: SupportedDesktopRuntimeBridgeFingerprintMapping;
    };
  };

/**
 * A runtime-compatible selection is safe to try at runtime, but it is not
 * necessarily eligible for formal release evidence.  In particular, an
 * unregistered newer client may use the nearest known bridge mapping as a
 * best-effort fallback.  Keep this type separate from
 * `CompatibleOfficialClientRuntimeFingerprintSelection` so callers that
 * collect certification evidence cannot accidentally accept that fallback.
 */
export type RuntimeCompatibleOfficialClientRuntimeFingerprintSelection =
  OfficialClientRuntimeFingerprintSelection & {
    mode: "exact" | "nearest-compatible" | "provisional-compatible";
    rule: OfficialClientRuntimeFingerprint & {
      desktopRuntimeBridge: SupportedDesktopRuntimeBridgeFingerprintMapping;
    };
  };

export interface DesktopRuntimeProvisionalCompatibilityPointV1 {
  predicateId: string;
  matchCount: 1;
  predicatePassed: true;
  observedFacts: readonly string[];
}

export interface DesktopRuntimeProvisionalCompatibilityV1 {
  schemaVersion: 1;
  kind: "desktop-runtime-provisional-compatibility/v1";
  analyzer: "desktop-runtime-ast-object-graph-call-edges-v1";
  observedOuterVersion: string;
  observedInternalVersion: string;
  observedExecutableName: "Codex.exe" | "ChatGPT.exe";
  observedOriginalAsarSha256: string;
  points: Readonly<Record<
    DesktopRuntimeInjectionPointId,
    DesktopRuntimeProvisionalCompatibilityPointV1
  >>;
  semanticCapabilitySetSha256: string;
  attestationSha256: string;
}

export interface OfficialClientRuntimeFingerprintEvidence {
  platform: string;
  executableName: string;
  codexVersion: string | null;
  internalVersion: string | null;
  installerCodexVersion: string | null;
  originalAsarFileSha256: string | null;
  managedRootMatches: boolean;
  provisionalDesktopRuntimeCompatibility?: unknown;
}

export const PROVISIONAL_DESKTOP_RUNTIME_REQUIRED_FACTS_V1 = Object.freeze({
  "desktop_runtime.window_services": Object.freeze([
    "ast-member:window-services.getContextForWebContents",
    "ast-member:window-services.getPrimaryWindow",
    "ast-member:window-services.setWindowContext",
    "call-edge:assigned-service-variable->window-services-factory(options-object)",
    "call-edge:window-services-factory->window-services-return-object",
  ]),
  "desktop_runtime.primary_context": Object.freeze([
    "ast-member:browser-window.webContents",
    "ast-member:window-services.getContextForWebContents",
    "ast-member:window-services.getPrimaryWindow",
    "call-edge:windowServices.getContextForWebContents(browserWindow.webContents)",
    "call-edge:windowServices.setWindowContext(desktop-context-instance)",
  ]),
  "desktop_runtime.connection_registry": Object.freeze([
    "ast-member:connection-registry.addConnection",
    "ast-member:connection-registry.getMaybeConnection",
    "ast-member:desktop-context.appServerConnectionRegistry",
    "call-edge:desktop-context.constructor->connection-registry.constructor",
  ]),
  "desktop_runtime.local_connection": Object.freeze([
    "ast-member:app-server-connection.getConnectionState",
    "ast-member:app-server-connection.interruptTurn",
    "ast-member:app-server-connection.listThreads",
    "ast-member:app-server-connection.readThread",
    "ast-member:app-server-connection.registerWebviewWindow",
    "ast-member:app-server-connection.sendAppServerRequest",
    "call-edge:desktop-context.constructor->registry.addConnection(local,connection)",
    "call-edge:getConnectionState->connectionState",
  ]),
  "desktop_runtime.event_fanout": Object.freeze([
    "ast-member:app-server-connection.registerWebviewWindow",
    "ast-member:app-server-connection.routeIncomingMessage",
    "call-edge:registerWebviewWindow->listeners.add",
    "call-edge:routeIncomingMessage->notification|response|server_request",
  ]),
  "desktop_runtime.active_discovery": Object.freeze([
    "ast-member:app-server-connection.listThreads",
    "ast-member:app-server-connection.readThread",
    "ast-member:readThread.params.includeTurns",
    "call-edge:listThreads->sendInternalRequest(thread/list)",
    "call-edge:readThread->sendInternalRequest(thread/read)",
  ]),
  "desktop_runtime.thread_query": Object.freeze([
    "ast-member:app-server-connection.listThreads",
    "ast-member:app-server-connection.readThread",
    "call-edge:listThreads->sendInternalRequest(thread/list)",
    "call-edge:readThread->sendInternalRequest(thread/read)",
  ]),
  "desktop_runtime.thread_mutation": Object.freeze([
    "ast-member:app-server-connection.sendAppServerRequest",
    "ast-member:app-server-connection.setThreadName",
    "ast-member:app-server-connection.startThread",
    "call-edge:routeResponse->thread/archive|thread/unarchive",
    "call-edge:sendAppServerRequest(method,params)->sendInternalRequest",
    "call-edge:setThreadName->sendInternalRequest(thread/name/set)",
    "call-edge:startThread->sendInternalRequest(thread/start)",
  ]),
  "desktop_runtime.turn_start": Object.freeze([
    "ast-member:app-server-connection.sendAppServerRequest",
    "ast-member:app-server-connection.startTurn",
    "call-edge:connection-class->turn/start",
    "call-edge:sendAppServerRequest(method,params)->sendInternalRequest",
  ]),
  "desktop_runtime.model_list": Object.freeze([
    "ast-member:app-server-connection.listModels",
    "call-edge:listModels->sendInternalRequest(model/list)",
  ]),
  "desktop_runtime.turn_steer": Object.freeze([
    "ast-member:app-server-connection.sendAppServerRequest",
    "call-edge:request-client.sendRequest(turn/steer)",
    "call-edge:sendAppServerRequest(method,params)->sendInternalRequest",
  ]),
  "desktop_runtime.turn_interrupt": Object.freeze([
    "ast-member:app-server-connection.interruptTurn",
    "call-edge:interruptTurn->sendInternalRequest(turn/interrupt)",
  ]),
} satisfies Readonly<Record<DesktopRuntimeInjectionPointId, readonly string[]>>);

/**
 * Runtime identities generated from the immutable canonical packages under
 * G:\Codex历史版本\原生客户端库. Exact identity selects an entry; each
 * capability still verifies its own complete file hash and structure.
 */
export const OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS = [
  {
    id: "codex-26.602",
    outerVersion: "26.602.9276.0",
    internalVersion: "26.602.71036",
    executableName: "Codex.exe",
    originalAsarFileSha256:
      "c2d1f0d83f63dcd67f7153da5d5de80e0093e3bd4cf47f3fd9af97129236a63a",
    bundledPlugins: {
      bundleId: null,
      chromeVersion: "26.602.71036",
      browserVersion: "26.602.71036",
      computerUseVersion: "26.602.71036",
      browserClientSha256:
        "4946b004b23af02244ece97240aceb8d123475207fa6a6fc399486bd7086049f",
      browserPluginClientSha256:
        "4946b004b23af02244ece97240aceb8d123475207fa6a6fc399486bd7086049f",
      compatibility: "none",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "codex-26.602",
      "turn_steer_legacy_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "8696b9c139eb26bf1b28045aa13e286875e6ea0edcfcc897fd2b524945a192b6",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.707",
    outerVersion: "26.707.8168.0",
    internalVersion: "26.707.61608",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "75f9ed95794cb5fd37f5278789d323f2e7cd7ba4e279157ab040cd3ea6efd329",
    bundledPlugins: {
      bundleId: null,
      chromeVersion: "26.707.61608",
      browserVersion: "26.707.61608",
      computerUseVersion: "26.707.61608",
      browserClientSha256:
        "f8b28403a0497b2e0bed024969fa474bb1f564509a59993449924c4ecab9db0d",
      browserPluginClientSha256:
        "f8b28403a0497b2e0bed024969fa474bb1f564509a59993449924c4ecab9db0d",
      compatibility: "none",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.707",
      "turn_steer_legacy_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "b88f944ef63556527caae2ad43f80b88b8be174dc09b09d9b037fc94240a0e91",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.715",
    outerVersion: "26.715.7063.0",
    internalVersion: "26.715.52143",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "fb0f80aa9128a73fbe94c011d2a8cce977b1bdc296e3203a82be5b866508b6de",
    bundledPlugins: {
      bundleId: null,
      chromeVersion: "26.715.52143",
      browserVersion: "26.715.52143",
      computerUseVersion: "26.715.52143",
      browserClientSha256:
        "583bf903a6cfb9b00a01e1583381ce921c71d7585085c6fa6b805baa0f60230b",
      browserPluginClientSha256:
        "583bf903a6cfb9b00a01e1583381ce921c71d7585085c6fa6b805baa0f60230b",
      compatibility: "none",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.715",
      "turn_steer_legacy_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "20d611ef1c9851f4da1cb4609beb6763904f72275cb91517b2400639ca1c28c4",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.721",
    outerVersion: "26.721.4979.0",
    internalVersion: "26.721.41059",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "44884f86d619a12c3c0af1b8c65945005bda4379775b03270674c666226ff4b7",
    bundledPlugins: {
      bundleId: "4656aa3f-a4d2-4027-92b8-cdb627c1b72a",
      chromeVersion: "26.721.41059",
      browserVersion: "26.721.41059",
      computerUseVersion: "26.721.41059",
      browserClientSha256:
        "e13fd947e846d3d306e9249dd3c73d14931b6494803dbafb16cef85e6add9506",
      browserPluginClientSha256:
        "e13fd947e846d3d306e9249dd3c73d14931b6494803dbafb16cef85e6add9506",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.721",
      "turn_steer_context_null_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "39e9e041ea33ac34aad9578adfe660c5c7a6dc8f82620b77623960f9352a6ef3",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.721.11231",
    outerVersion: "26.721.11231.0",
    internalVersion: "26.721.81911",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "23a8f5d1645247bd942304dc586c44b8ce63c2e3fc408198f815657731070db5",
    bundledPlugins: {
      bundleId: "1c01c9df-f8af-4e89-a679-3c6a79613d04",
      chromeVersion: "26.721.81911",
      browserVersion: "26.721.81911",
      computerUseVersion: "26.721.81911",
      browserClientSha256:
        "14e425736668bf21b5b39f2cc022ee8684728617fb5c49f35533c2e349f47193",
      browserPluginClientSha256:
        "14e425736668bf21b5b39f2cc022ee8684728617fb5c49f35533c2e349f47193",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.721.11231",
      "turn_steer_context_null_v1",
      "direct_request_v1",
      DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT,
      "thread_list_state_db_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "39e9e041ea33ac34aad9578adfe660c5c7a6dc8f82620b77623960f9352a6ef3",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.727.4816",
    outerVersion: "26.727.4816.0",
    internalVersion: "26.727.40816",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "45dc514dff2cfc6fcf573e75ee37438e24c42dea7785480e064649650d42334a",
    bundledPlugins: {
      bundleId: "337d209c-18eb-47d2-b2b9-3131b825529c",
      chromeVersion: "26.727.40816",
      browserVersion: "26.727.40816",
      computerUseVersion: "26.727.40816",
      browserClientSha256:
        "8785b5437d98636c3002d3d7e64b98db79c3b66870b1bd3d18dea953a99b1562",
      browserPluginClientSha256:
        "8785b5437d98636c3002d3d7e64b98db79c3b66870b1bd3d18dea953a99b1562",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.727.4816",
      "turn_steer_context_null_v1",
      "direct_request_v1",
      DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT,
      "thread_list_state_db_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "ecd7a3eaff5e42723dbba03b5c91514b3986b5db5cbca8f34619620b5356f31f",
    ),
    scheduledTasks: certifiedScheduledTasks(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.727.6591",
    outerVersion: "26.727.6591.0",
    internalVersion: "26.727.51351",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "670a43ea0dcf6d2583f77272354cf076d1a2d5d9949873c4923c9534d86ea298",
    bundledPlugins: {
      bundleId: "b06beeba-12d3-4d77-83c4-2912774bfa43",
      chromeVersion: "26.727.51351",
      browserVersion: "26.727.51351",
      computerUseVersion: "26.727.51351",
      browserClientSha256:
        "f204d340535055781952b10ed396de20b842f00a19e430852f7e121ad1ce91f6",
      browserPluginClientSha256:
        "f204d340535055781952b10ed396de20b842f00a19e430852f7e121ad1ce91f6",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.727.6591",
      "turn_steer_context_null_v1",
      "direct_request_v1",
      DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT,
      "thread_list_state_db_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "ecd7a3eaff5e42723dbba03b5c91514b3986b5db5cbca8f34619620b5356f31f",
    ),
    scheduledTasks: certifiedScheduledTasks(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
  },
  {
    id: "chatgpt-26.730.8199",
    outerVersion: "26.730.8199.0",
    internalVersion: "26.730.61639",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "acba5f408b7c6c909ffbfdf3c7d3f10660897bfbbb10f916a78505986b44b772",
    bundledPlugins: {
      bundleId: "1de89a82-0ed8-4f8c-86ec-475a2186a6e4",
      chromeVersion: "26.730.61639",
      browserVersion: "26.730.61639",
      computerUseVersion: "26.730.61639",
      browserClientSha256:
        "aa6d8ffe273c2a7b1b20105a35ae49f69bdb4f025640807a31bcb47f8b67b92b",
      browserPluginClientSha256:
        "aa6d8ffe273c2a7b1b20105a35ae49f69bdb4f025640807a31bcb47f8b67b92b",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.730.8199",
      "turn_steer_context_null_v1",
      "direct_request_v1",
      DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT,
      "thread_list_state_db_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "fa960ec081bec3629f40c63ed610ebc49c7e5e077dfb42322b08cb6d460f0b8a",
    ),
    scheduledTasks: certifiedScheduledTasks26730(),
    conversationVisibility: certifiedConversationVisibility("thread/resume"),
		desktopPermissionDefaults: certifiedDesktopPermissionDefaultsContract(
			"chatgpt-26.730.8199",
		),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.730.8199"),
  },
  {
    id: "chatgpt-26.803.5235",
    outerVersion: "26.803.5235.0",
    internalVersion: "26.803.41515",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "d79379444f689f36ff105e8e33a05966cd4901b85cad989e9ac6eb0baf879175",
    bundledPlugins: {
      bundleId: "5d87fa29-31e5-4466-9424-13e0ec8447e5",
      chromeVersion: "26.803.41515",
      browserVersion: "26.803.41515",
      computerUseVersion: "26.803.41515",
      browserClientSha256:
        "e7f98a8ce324234ed7f3be8fa39ba54b26e2e8fc79feed2470dcd0871af4a5b3",
      browserPluginClientSha256:
        "e7f98a8ce324234ed7f3be8fa39ba54b26e2e8fc79feed2470dcd0871af4a5b3",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.803.5235",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-08-08T05:30:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_approval_response_v2",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "fb5c760e14cf8fe86e12e49e8a3e7f237af06082d6b9fe1e411e463b7229c916",
    ),
    scheduledTasks: certifiedScheduledTasks26803(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		desktopPermissionDefaults: certifiedDesktopPermissionDefaultsContract(
			"chatgpt-26.803.5235",
		),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.803.5235"),
  },
  {
    id: "chatgpt-26.810.7004",
    outerVersion: "26.810.7004.0",
    internalVersion: "26.810.52044",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "c7ac6d76cf5f30aa5cb92e1e46561933c06e94e3fe2d6582a04dac18c76f3ed1",
    bundledPlugins: {
      bundleId: "9a9ac780-6f88-4c58-9c65-5464b1510763",
      chromeVersion: "26.810.52044",
      browserVersion: "26.810.52044",
      computerUseVersion: "26.810.52044",
      browserClientSha256:
        "8e172ec9f458f2e636fc69a1b8c68c217f6bb8d10c41f70a05a0878b73863701",
      browserPluginClientSha256:
        "8e172ec9f458f2e636fc69a1b8c68c217f6bb8d10c41f70a05a0878b73863701",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.810.7004",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-08-15T11:30:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_approval_response_v2",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "f29f609375f3731d8db507a95124862a84e306982e30ba4300ddce5638bc6946",
    ),
    scheduledTasks: certifiedScheduledTasks26810(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.810.7004"),
  },
  {
    id: "chatgpt-26.818.3698",
    outerVersion: "26.818.3698.0",
    internalVersion: "26.818.31338",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "1eb70e2aa26f2408a3e65817f0974e137b1a7ff6e52e43a184154bd4db2074d1",
    bundledPlugins: {
      bundleId: "ae982e32-ebf8-4e54-86ed-f0ccbaaf1f3e",
      chromeVersion: "26.818.31338",
      browserVersion: "26.818.31338",
      computerUseVersion: "26.818.31338",
      browserClientSha256:
        "53484b46feddd277e436a0c3f38820eca8aab4e32c01bb44e1b5766eb369b5e6",
      browserPluginClientSha256:
        "53484b46feddd277e436a0c3f38820eca8aab4e32c01bb44e1b5766eb369b5e6",
      compatibility: "chrome-node-repl-process-env",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.818.3698",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-08-21T10:30:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "f0626bfd231d04d7d40fd5cabf4e614506474a3267142cf7623ccd135530899d",
    ),
    scheduledTasks: certifiedScheduledTasks26818(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.818.3698"),
		modelCatalogLoad: Object.freeze({
			contract: "official-model-catalog-load/v1",
			support: "supported",
			rendererModulePath: "webview/assets/app-initial-izy3qYQi.js",
			rendererModuleSha256:
				"f09fc19171315b858e31481fce919366387d67cb04ce0bd7322fdd2d68983b26",
			authoritativeReasoningPatchMode: "preserve-native-reasoning-shape-v1",
		}),
  },
  {
    id: "chatgpt-26.820.7780",
    outerVersion: "26.820.7780.0",
    internalVersion: "26.820.60940",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "5df8bf5a9d30742919390ab11fa419e83aab0891152569a42c6ea4abf15386c2",
    bundledPlugins: {
      bundleId: "dcf68010-6e9e-4588-8eae-921e61a69bf4",
      chromeVersion: "26.820.60940",
      browserVersion: "26.820.60940",
      computerUseVersion: "26.820.60940",
      browserClientSha256:
        "2158647076eed887c7591cca0957da78747ab9155819d64409d6b895e84ed99b",
      browserPluginClientSha256:
        "2158647076eed887c7591cca0957da78747ab9155819d64409d6b895e84ed99b",
      compatibility: "none",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.820.7780",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-08-26T03:30:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "09d6723925e724edf0bbbbc7b9e204526e0fb1462c86bd2a4997311fd5071eba",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.820.7780"),
  },
  {
    id: "chatgpt-26.825.5331",
    outerVersion: "26.825.5331.0",
    internalVersion: "26.825.41651",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256:
      "178b65229452b17b0203ab41d5ceafedccd770c9bd42d239a6d048d27d80252b",
    bundledPlugins: {
      bundleId: "77bc235a-ee05-4246-902b-9c468f60713e",
      chromeVersion: "26.825.41651",
      browserVersion: "26.825.41651",
      computerUseVersion: "26.825.41651",
      browserClientSha256:
        "c52ba09202f0e82caa6f6d2a6463a8635c1b1316567975d9b91c1a05fb5af501",
      browserPluginClientSha256:
        "c52ba09202f0e82caa6f6d2a6463a8635c1b1316567975d9b91c1a05fb5af501",
      compatibility: "none",
    },
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.825.5331",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-08-30T04:30:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    threadGoal: certifiedThreadGoal(
      "3052f7887c10e97f6cfe4941353bd0763300c4907e49a8688958cb40d4159d89",
    ),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.825.5331"),
	},
	{
		id: "chatgpt-26.825.6671",
		outerVersion: "26.825.6671.0",
		internalVersion: "26.825.51511",
		executableName: "ChatGPT.exe",
		originalAsarFileSha256:
			"86e791e0eb330a1507057d30e450878f7c958e56e04e718f101ba80549e9baf2",
		bundledPlugins: {
			bundleId: "7dade5fb-55ff-4c1a-9b0c-6b6f0153973d",
			chromeVersion: "26.825.51511",
			browserVersion: "26.825.51511",
			computerUseVersion: "26.825.51511",
			browserClientSha256:
				"c52ba09202f0e82caa6f6d2a6463a8635c1b1316567975d9b91c1a05fb5af501",
			browserPluginClientSha256:
				"c52ba09202f0e82caa6f6d2a6463a8635c1b1316567975d9b91c1a05fb5af501",
			compatibility: "none",
		},
		desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
			"chatgpt-26.825.6671",
			"turn_steer_context_null_v1",
			"scheduled_request_v2",
			"2026-09-01T20:35:00.000Z",
			"thread_list_state_db_v1",
			"mcp_webview_envelope_v1",
		),
		quotaPacketAnchor: certifiedQuotaPacketAnchor(),
		threadGoal: certifiedThreadGoal(
			"bfd4c3b971477a559eadaeae8b1e41382ccb7656bd0104970cf5c6c581f2da7d",
		),
		scheduledTasks: unsupported727Feature(),
		conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.825.6671"),
	},
	{
		id: "chatgpt-26.831.2377",
		outerVersion: "26.831.2377.0",
		internalVersion: "26.831.21537",
		executableName: "ChatGPT.exe",
		originalAsarFileSha256:
			"37e442e444194cebff47eb190b2c0ccd99332498a361545bbf823c49ccf11cd3",
		bundledPlugins: {
			bundleId: "8875908b-1826-46ee-89b8-bc05ef58a971",
			chromeVersion: "26.831.21537",
			browserVersion: "26.831.21537",
			computerUseVersion: "26.831.21537",
			browserClientSha256:
				"a50e341988b45c547b02db74787aa64affc64f42b5c605308823eec853179298",
			browserPluginClientSha256:
				"a50e341988b45c547b02db74787aa64affc64f42b5c605308823eec853179298",
			compatibility: "none",
		},
		desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
			"chatgpt-26.831.2377",
			"turn_steer_context_null_v1",
			"scheduled_request_v2",
			"2026-09-02T10:20:49.754Z",
			"thread_list_state_db_v1",
			"mcp_webview_envelope_v1",
		),
		quotaPacketAnchor: certifiedQuotaPacketAnchor(),
		threadGoal: certifiedThreadGoal(
			"0d916cde6e0f5231b24f4d861c7a6c591bbed67925d8a26e1335c18a15e31819",
		),
		scheduledTasks: unsupported727Feature(),
		conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.831.2377"),
	},
	{
		id: "chatgpt-26.901.1978",
		outerVersion: "26.901.1978.0",
		internalVersion: "26.901.20858",
		executableName: "ChatGPT.exe",
		originalAsarFileSha256:
			"09c7ef96b5d524fef9b76270de216cf6d661ffad4727680a9b9631d18795183d",
		bundledPlugins: {
			bundleId: "0b6ec364-027f-4ac5-889a-21f1b949f3fd",
			chromeVersion: "26.901.20858",
			browserVersion: "26.901.20858",
			computerUseVersion: "26.901.20858",
			browserClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			browserPluginClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			compatibility: "none",
		},
		desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
			"chatgpt-26.901.1978",
			"turn_steer_context_null_v1",
			"scheduled_request_v2",
			"2026-09-03T07:00:00.000Z",
			"thread_list_state_db_v1",
			"mcp_webview_envelope_v1",
		),
		quotaPacketAnchor: certifiedQuotaPacketAnchor(),
		threadGoal: certifiedThreadGoal(
			"dacb96688b155e20dbbbc0bfd18bba7ce7920f1b239ab08a1627917f23b8d9cd",
		),
		scheduledTasks: unsupported727Feature(),
		conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		enhancedSettingsUi: {
			bindingId: "chatgpt-26.901.1978-enhanced-settings-v1",
			legacyLayout: "back-to-app-groups",
			profileAnchor: "sidebar-bottom-0-profile-menu-v1",
			modelAccessRoute: { ready: "bound-settings-mount", retryCount: 40, retryDelayMs: 250 },
			position: "before-personal",
		},
		conversationCardAnchor: certifiedConversationCardAnchor("chatgpt-26.901.1978-conversation-card-v1"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.901.1978"),
	},
	{
		id: "chatgpt-26.901.5280",
		outerVersion: "26.901.5280.0",
		internalVersion: "26.901.41600",
		executableName: "ChatGPT.exe",
		originalAsarFileSha256:
			"6579c4326cccdb508d079ecc878ad4725451b2234370d2ed9d4db53939cf99c7",
		bundledPlugins: {
			bundleId: null,
			chromeVersion: "26.901.41600",
			browserVersion: "26.901.41600",
			computerUseVersion: "26.901.41600",
			browserClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			browserPluginClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			compatibility: "none",
		},
		desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
			"chatgpt-26.901.5280",
			"turn_steer_context_null_v1",
			"scheduled_request_v2",
			"2026-09-06T00:00:00.000Z",
			"thread_list_state_db_v1",
			"mcp_webview_envelope_v1",
		),
		quotaPacketAnchor: certifiedQuotaPacketAnchor(),
		threadGoal: certifiedThreadGoal(
			"a1cf6360ca71918d5466bc3a32d9f18b7044c9128756d1949e715d277b88c9b6",
		),
		scheduledTasks: unsupported727Feature(),
		conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		enhancedSettingsUi: {
			bindingId: "chatgpt-26.901.5280-enhanced-settings-v1",
			legacyLayout: "back-to-app-groups",
			profileAnchor: "sidebar-bottom-0-profile-menu-v1",
			modelAccessRoute: { ready: "bound-settings-mount", retryCount: 40, retryDelayMs: 250 },
			position: "before-personal",
		},
		conversationCardAnchor: certifiedConversationCardAnchor("chatgpt-26.901.5280-conversation-card-v1"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.901.5280"),
	},
	{
		id: "chatgpt-26.901.6511",
		outerVersion: "26.901.6511.0",
    enhancedSettingsUi: {
      bindingId: "chatgpt-26.901.6511-enhanced-settings-v1",
      legacyLayout: "back-to-app-groups",
			profileAnchor: "sidebar-bottom-0-profile-menu-v1",
      modelAccessRoute: { ready: "bound-settings-mount", retryCount: 40, retryDelayMs: 250 },
      position: "before-personal",
    },
    composerModelSelection: {
      contract: "composer-model-selection/v1",
      bindingId: "chatgpt-26.901.6511-composer-model-selection-v1",
      modules: [
        {path: ".vite/build/main-DpnWwRdP.js", sha256: "2863c5b445ee465a1943e9ef431c824d1b0dd78fa72d11790bb53f5ee8bc67bb", anchors: ["thread-prewarm-start", "mcp-request", "handlePrewarmThreadStart"]},
        {path: ".vite/build/src-VqXTPopo.js", sha256: "8d056524ea3f5714e5e0a254afd88f018d58465bc6ea026adee3c80ff7799e29", anchors: ["handlePrewarmThreadStart", "mcp-response", "thread/start"]},
      ],
      requestTypes: ["mcp-request", "thread-prewarm-start"], startMethod: "thread/start",
      responseType: "mcp-response", responseThreadPath: "message.result.thread.id",
      runtimeProbe: "draft-send-db-model-switch-restart-v1",
    },
    channelPanelInteraction: {
      contract: "channel-panel-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.901.6511-channel-panel-v1", mountRootSelector: "body",
      selectionHitTarget: "card",
      rootId: "codexpp-channel-floating-panel-v1", stateChannel: "codexpp:channel-panel-state-v1",
      actionChannel: "codexpp:channel-panel-action-v1", readyChannel: "codexpp:channel-panel-ready-v1",
      contextChannel: "codexpp:channel-panel-context-v1",
      mountTriggers: ["document-ready", "body-replaced", "visibility-resume"],
      actionTriggers: ["channel-select", "panel-toggle", "panel-collapse"],
    },
    composerInteraction: {
      contract: "composer-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.901.6511-composer-v1",
      rendererModulePath: "webview/assets/app-initial-f87238153a19.js",
      rendererModuleSha256: "44ceeb9cadac569f6217e288c0e09fceeca712d749862887ea36baf6019ea966",
      dom: {editorSelector: ".ProseMirror[contenteditable='true']",threadIdAttribute:"data-app-action-sidebar-thread-id",selectedAttribute:"data-app-action-sidebar-thread-selected",selectedValue:"true",threadIdPrefix:"local:"},
      triggers: ["selected-thread-change","pointerdown","enter"],draftSessionId:null,replay:"once-per-visit-no-polling",
    },
		internalVersion: "26.901.51231",
		executableName: "ChatGPT.exe",
		originalAsarFileSha256:
			"e75bae2b8a02f174c7ceeed6d631aaff355e44f8af5c798fa3628089f11d659e",
		bundledPlugins: {
			bundleId: "2510169d-4985-4a18-8114-edbdf0aa6c43",
			chromeVersion: "26.901.51231",
			browserVersion: "26.901.51231",
			computerUseVersion: "26.901.51231",
			browserClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			browserPluginClientSha256:
				"b9b9bc2319d5ee6aa0b1e481d63bb2130d28102fc7c9080803ab5552185d9037",
			compatibility: "none",
		},
		desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
			"chatgpt-26.901.6511",
			"turn_steer_context_null_v1",
			"scheduled_request_v2",
			"2026-09-06T00:00:00.000Z",
			"thread_list_state_db_v1",
			"mcp_webview_envelope_v1",
		),
		quotaPacketAnchor: certifiedQuotaPacketAnchor(),
		conversationCardAnchor: certifiedConversationCardAnchor("chatgpt-26.901.6511-conversation-card-v1"),
		threadGoal: certifiedThreadGoal(
			"e5aa76d19c7c94e2e9ef9b707d590206a73ac0e97c8ddc8382181242494bef75",
		),
		scheduledTasks: unsupported727Feature(),
		conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
		aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.901.6511"),
		modelCatalogLoad: Object.freeze({
			contract: "official-model-catalog-load/v1",
			support: "supported",
			rendererModulePath: "webview/assets/app-initial-f87238153a19.js",
			rendererModuleSha256:
				"44ceeb9cadac569f6217e288c0e09fceeca712d749862887ea36baf6019ea966",
			authoritativeReasoningPatchMode: "ensure-selectable-reasoning-objects-v1",
		}),
	},
  {
    id: "chatgpt-26.908.9136",
    outerVersion: "26.908.9136.0",
    internalVersion: "26.908.70816",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256: "7a46bd6fe162050afbac27d7d5271d19524e887fa0cdd06c0f2d3fa9b606a31d",
    bundledPlugins: {
      bundleId: "16be432e-ea8f-4620-adb4-23b1762c35f3",
      chromeVersion: "26.908.70816",
      browserVersion: "26.908.70816",
      computerUseVersion: "26.908.70816",
      browserClientSha256: "3fde147aa3779bfc112aa91cbab60fde99dc494f7de76c3766ffeb9b1dc7ccae",
      browserPluginClientSha256: "3fde147aa3779bfc112aa91cbab60fde99dc494f7de76c3766ffeb9b1dc7ccae",
      compatibility: "none",
    },
    // These reviewed static bindings select the controlled probe profile.
    // Release qualification additionally requires this version's live receipt.
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.908.9136",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-09-15T18:39:45.623Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    conversationCardAnchor: certifiedConversationCardAnchor(),
    threadGoal: certifiedThreadGoal("960c111d47afd61669954b9df9e56083e302edbfa3ef6962d81dcc14a30051dc"),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
    aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.908.9136"),
    channelPanelInteraction: {
      contract: "channel-panel-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.908.9136-channel-panel-v1", mountRootSelector: "body",
      selectionHitTarget: "card",
      rootId: "codexpp-channel-floating-panel-v1", stateChannel: "codexpp:channel-panel-state-v1",
      actionChannel: "codexpp:channel-panel-action-v1", readyChannel: "codexpp:channel-panel-ready-v1",
      contextChannel: "codexpp:channel-panel-context-v1",
      mountTriggers: ["document-ready", "body-replaced", "visibility-resume"],
      actionTriggers: ["channel-select", "panel-toggle", "panel-collapse"],
    },
    composerInteraction: {
      contract: "composer-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.908.9136-composer-v1",
      rendererModulePath: "webview/assets/app-initial-bcc2ff475eb6.js",
      rendererModuleSha256: "3c15444f96a8d48844258618fe0d4278409e626f0ee563a77d2c669ec669c510",
      dom: {editorSelector: ".ProseMirror[contenteditable='true']",threadIdAttribute:"data-app-action-sidebar-thread-id",selectedAttribute:"data-app-action-sidebar-thread-selected",selectedValue:"true",threadIdPrefix:"local:"},
      triggers: ["selected-thread-change","pointerdown","enter"],draftSessionId:null,replay:"once-per-visit-no-polling",
    },
    modelCatalogLoad: Object.freeze({
      contract: "official-model-catalog-load/v1", support: "supported",
      rendererModulePath: "webview/assets/app-initial-bcc2ff475eb6.js",
      rendererModuleSha256: "3c15444f96a8d48844258618fe0d4278409e626f0ee563a77d2c669ec669c510",
      authoritativeReasoningPatchMode: "ensure-selectable-reasoning-objects-v1",
    }),
  },
  {
    id: "chatgpt-26.911.7940",
    outerVersion: "26.911.7940.0",
    homeNavigationUi: {
      bindingId: "chatgpt-26.911.7940-home-navigation-v1",
      itemSelector: 'button.sidebar-item:not([data-settings-panel-slug]):not([data-codexpp])',
      hiddenLabels: ["安全", "Security", "Safety", "探索", "Explore"],
    },
    enhancedSettingsUi: {
      bindingId: "chatgpt-26.911.7940-enhanced-settings-v1",
      profileTriggerSelector: 'button[aria-label="打开个人资料菜单"],button[aria-label="Open profile menu"]',
      navigationSelector: "nav.sidebar-navigation",
      itemSelector: "button[data-settings-panel-slug]",
      sectionSelector: "[class~='group/nav-section']",
      profileLabelSelector: "div.flex.w-full.min-w-0 > span.flex-1",
      contentSelector: '[data-app-shell-focus-area="main"]',
      position: "before-personal",
    },
    internalVersion: "26.911.61220",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256: "74e7aaf2c112f84ef68a7846d10d1411403e72763f7e93fe046df2f264adf6e0",
    teamNativeMutation: {
      contract: "team-native-mutation-fence/v1",
      fingerprintId: "chatgpt-26.911.7940",
      modulePath: ".vite/build/src-BiETdQsO.js",
      moduleSha256: "c7ed3890b1421ae3abe681b43c3c34f381d4f6402f6bf3d99ddebb67668a9859",
      internalRequestHook: "sendInternalRequest",
      desktopDispatchHook: "clientRequestQueue.dispatch",
      desktopSendHook: "clientRequestQueue.options.sendRequest",
      desktopFailureHook: "clientRequestQueue.fail",
      desktopQueuedCancellation: "clientRequestQueue.requestScheduler.dropUnsentRequest",
      mobilePreSendGuard: "sendAppServerRequest.beforeSend.afterEnsureReady",
      pendingMaps: ["internalResponseHandlers", "clientRequestQueue.pendingRequests"],
    },
    bundledPlugins: {
      bundleId: "5cafe76e-7213-43ef-b007-9b8f9a4f4e2d",
      chromeVersion: "26.911.61220",
      browserVersion: "26.911.61220",
      computerUseVersion: "26.911.61220",
      browserClientSha256: "ec0e8b83bdc7c262a738c849ddecab4009c6d74831da3c60be27c8b922766bdd",
      browserPluginClientSha256: "ec0e8b83bdc7c262a738c849ddecab4009c6d74831da3c60be27c8b922766bdd",
      compatibility: "none",
    },
    // These reviewed static bindings select the controlled probe profile.
    // Release qualification additionally requires this version's live receipt.
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.911.7940",
      "turn_steer_context_null_v1",
      "scheduled_request_v2",
      "2026-09-17T01:50:00.000Z",
      "thread_list_state_db_v1",
      "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    conversationCardAnchor: certifiedConversationCardAnchor(),
    threadGoal: certifiedThreadGoal("be793ab45adbcbd9fa716df04cb6bc68eb9e353c6e6af20886af45c11abc2413"),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
    aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.911.7940"),
    composerModelSelection: {
      contract: "composer-model-selection/v1",
      bindingId: "chatgpt-26.911.7940-composer-model-selection-v1",
      modules: [
        {path: ".vite/build/main-CkwLGrvo.js", sha256: "a509a763f6e70e5076c7907ef3871418b47dc6adcd6b47692ffac5c8e0e1c266", anchors: ["thread-prewarm-start", "mcp-request", "handlePrewarmThreadStart"]},
        {path: ".vite/build/src-BiETdQsO.js", sha256: "c7ed3890b1421ae3abe681b43c3c34f381d4f6402f6bf3d99ddebb67668a9859", anchors: ["handlePrewarmThreadStart", "mcp-response", "thread/start"]},
      ],
      requestTypes: ["mcp-request", "thread-prewarm-start"], startMethod: "thread/start",
      responseType: "mcp-response", responseThreadPath: "message.result.thread.id",
      runtimeProbe: "draft-send-db-model-switch-restart-v1",
    },
    channelPanelInteraction: {
      contract: "channel-panel-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.911.7940-channel-panel-v1", mountRootSelector: "body",
      selectionHitTarget: "card",
      rootId: "codexpp-channel-floating-panel-v1", stateChannel: "codexpp:channel-panel-state-v1",
      actionChannel: "codexpp:channel-panel-action-v1", readyChannel: "codexpp:channel-panel-ready-v1",
      contextChannel: "codexpp:channel-panel-context-v1",
      mountTriggers: ["document-ready", "body-replaced", "visibility-resume"],
      actionTriggers: ["channel-select", "panel-toggle", "panel-collapse"],
    },
    composerInteraction: {
      contract: "composer-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.911.7940-composer-v1",
      rendererModulePath: "webview/assets/app-initial-9aa16c63159e.js",
      rendererModuleSha256: "9dec8549e9ec5773f6d4bf4e4f9cbdc84032b38531751ce8e91c87fdddb693b3",
      // 911 exposes active navigation separately from sidebar bulk selection.
      // Multiple selected rows must not make the open composer ambiguous or
      // write its model preference into an inactive selected conversation.
      dom: {editorSelector: ".ProseMirror[contenteditable='true']",threadIdAttribute:"data-app-action-sidebar-thread-id",resolvedThreadIdAttribute:"data-codexpp-sidebar-conversation-id",selectedAttribute:"data-app-action-sidebar-thread-active",selectedValue:"true",threadIdPrefix:"local:"},
      triggers: ["selected-thread-change","pointerdown","enter"],draftSessionId:null,replay:"once-per-visit-no-polling",
    },
    modelCatalogLoad: Object.freeze({
      contract: "official-model-catalog-load/v1", support: "supported",
      rendererModulePath: "webview/assets/app-initial-9aa16c63159e.js",
      rendererModuleSha256: "9dec8549e9ec5773f6d4bf4e4f9cbdc84032b38531751ce8e91c87fdddb693b3",
      authoritativeReasoningPatchMode: "ensure-selectable-reasoning-objects-v1",
    }),
  },
  {
    id: "chatgpt-26.1007.9446",
    outerVersion: "26.1007.9446.0",
    enhancedSettingsUi: {
      bindingId: "chatgpt-26.1007.9446-enhanced-settings-v1",
      navigationSelector: "nav.sidebar-navigation",
      itemSelector: "button[data-settings-panel-slug]",
      sectionSelector: "[class~='group/nav-section']",
      profileLabelSelector: "[data-menu-row-content] > span.flex-1",
      contentSelector: '[data-app-shell-focus-area="main"]',
      position: "before-personal",
    },
    internalVersion: "26.1007.71326",
    executableName: "ChatGPT.exe",
    originalAsarFileSha256: "356c13dc715816436fa1cf31e9f77863f62ea7b7cacc465b397313246eb29325",
    teamNativeMutation: {
      contract: "team-native-mutation-fence/v1",
      fingerprintId: "chatgpt-26.1007.9446",
      modulePath: ".vite/build/src-DCNiwad_.js",
      moduleSha256: "86fb2066bbc2f7428864b76b46ef570b09eb1e92e81e9d6f089f5b048a66df25",
      internalRequestHook: "sendInternalRequest",
      desktopDispatchHook: "clientRequestQueue.dispatch",
      desktopSendHook: "clientRequestQueue.options.sendRequest",
      desktopFailureHook: "clientRequestQueue.fail",
      desktopQueuedCancellation: "clientRequestQueue.requestScheduler.dropUnsentRequest",
      mobilePreSendGuard: "sendAppServerRequest.beforeSend.afterEnsureReady",
      pendingMaps: ["internalResponseHandlers", "clientRequestQueue.pendingRequests"],
    },
    bundledPlugins: {
      bundleId: "be16cb95-a5a6-43fe-94a4-8c070edab231",
      chromeVersion: "26.1007.71326",
      browserVersion: "26.1007.71326",
      computerUseVersion: "26.1007.71326",
      browserClientSha256: "ce253a7fdaaac7f1845283be71a57510feda7422e7e7b2194a72eb2b2ba1522e",
      browserPluginClientSha256: "ce253a7fdaaac7f1845283be71a57510feda7422e7e7b2194a72eb2b2ba1522e",
      compatibility: "none",
    },
    // Static contract: standalone-semantic-probe.json, twelve unique points.
    // Installed acceptance is a separate requirement, not implied by this map.
    desktopRuntimeBridge: certifiedDesktopRuntimeBridge(
      "chatgpt-26.1007.9446", "turn_steer_context_null_v1", "catalog_request_v3",
      "2026-10-14T13:36:57.122Z", "thread_list_state_db_v1", "mcp_webview_envelope_v1",
    ),
    quotaPacketAnchor: certifiedQuotaPacketAnchor(),
    conversationCardAnchor: certifiedConversationCardAnchor(),
    threadGoal: certifiedThreadGoal("e98c516f1c8935789aabe9122ee7e05ec4c3efd1ba6acf179242e031c495b99e"),
    scheduledTasks: unsupported727Feature(),
    conversationVisibility: certifiedConversationVisibility("thread/resume", "thread/read"),
    aiOpenToolRelayLatency: certifiedAiOpenToolRelayLatencyAnchor("chatgpt-26.1007.9446"),
    composerModelSelection: {
      contract: "composer-model-selection/v1",
      bindingId: "chatgpt-26.1007.9446-composer-model-selection-v1",
      modules: [
        {path: ".vite/build/main-Bgi5Xaw-.js", sha256: "e8923725ad6357380ac7bb25818f78eb4d97e522ebbde2ddf6ff5a2a93032e54", anchors: ["thread-prewarm-start", "mcp-request", "handlePrewarmThreadStart"]},
        {path: ".vite/build/src-DCNiwad_.js", sha256: "86fb2066bbc2f7428864b76b46ef570b09eb1e92e81e9d6f089f5b048a66df25", anchors: ["handlePrewarmThreadStart", "mcp-response", "thread/start"]},
      ],
      requestTypes: ["mcp-request", "thread-prewarm-start"], startMethod: "thread/start",
      responseType: "mcp-response", responseThreadPath: "message.result.thread.id",
      runtimeProbe: "draft-send-db-model-switch-restart-v1",
    },
    channelPanelInteraction: {
      contract: "channel-panel-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.1007.9446-channel-panel-v1", mountRootSelector: "body", selectionHitTarget: "card",
      rootId: "codexpp-channel-floating-panel-v1", stateChannel: "codexpp:channel-panel-state-v1",
      actionChannel: "codexpp:channel-panel-action-v1", readyChannel: "codexpp:channel-panel-ready-v1",
      contextChannel: "codexpp:channel-panel-context-v1",
      mountTriggers: ["document-ready", "body-replaced", "visibility-resume"],
      actionTriggers: ["channel-select", "panel-toggle", "panel-collapse"],
    },
    composerInteraction: {
      contract: "composer-interaction/v1", support: "supported",
      bindingId: "chatgpt-26.1007.9446-composer-v1",
      rendererModulePath: "webview/assets/app-shared-30671c57ec82.js",
      rendererModuleSha256: "392b023063a3569a2efc47a019accb2d1e72295b1bfec2cbb81fc37e1515580a",
      dom: {editorSelector: ".ProseMirror[contenteditable='true']",threadIdAttribute:"data-app-action-sidebar-thread-id",selectedAttribute:"data-app-action-sidebar-thread-active",selectedValue:"true",threadIdPrefix:"local:"},
      triggers: ["selected-thread-change","pointerdown","enter"],draftSessionId:null,replay:"once-per-visit-no-polling",
    },
    modelCatalogLoad: Object.freeze({
      contract: "official-model-catalog-load/v1", support: "supported",
      rendererModulePath: "webview/assets/app-initial-102e45562729.js",
      rendererModuleSha256: "c59b2a0be6c13496b30ebda167925cdccab26799cae350c62d2b37afe3589b57",
      authoritativeReasoningPatchMode: "ensure-selectable-reasoning-objects-v1",
    }),
  },
] as const satisfies readonly OfficialClientRuntimeFingerprint[];

export function officialModelCatalogLoadPatchModeV1(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): OfficialModelCatalogLoadPatchModeV1 {
	const binding = selection?.rule.modelCatalogLoad;
	return binding?.contract === "official-model-catalog-load/v1" && binding.support === "supported"
		? binding.authoritativeReasoningPatchMode
		: "preserve-native-reasoning-shape-v1";
}

function certifiedConversationVisibility(
	...requestMethods: readonly ("thread/resume" | "thread/read")[]
): OfficialConversationVisibilityFingerprint {
	return Object.freeze({
		contract: "official-conversation-visibility/v1",
		support: "supported",
		requestMethods: Object.freeze([...requestMethods]),
	});
}

/**
 * Runtime navigation compatibility is selected by the observed official
 * client fingerprint. Exact releases use their registered request set; a
 * newer unregistered release may make the same non-mutating visibility
 * observation through its nearest/provisional rule. This never makes the
 * unknown release eligible for formal exact evidence.
 */
export function supportsOfficialConversationVisibilityRequest(
	selection: OfficialClientRuntimeFingerprintSelection | null,
	method: string,
): method is "thread/resume" | "thread/read" {
	const capability = selection?.rule.conversationVisibility;
	return capability?.contract === "official-conversation-visibility/v1"
		&& capability.support === "supported"
		&& (method === "thread/resume" || method === "thread/read")
		&& capability.requestMethods.includes(method);
}

type DesktopPermissionDefaultsFingerprintId =
	| "chatgpt-26.730.8199"
	| "chatgpt-26.803.5235";

function certifiedDesktopPermissionDefaultsContract(
	id: DesktopPermissionDefaultsFingerprintId,
): DesktopPermissionDefaultsContractV1 {
	const renderer = id === "chatgpt-26.730.8199"
		? {
			rendererModulePath: "webview/assets/app-initial-Gl25w_2b.js",
			rendererModuleSha256:
				"109dfa841911844e7f86d315ce95d2504dd2333107ef64e3a6cc256807f22654",
			rendererModuleSizeBytes: 14_479_112,
			uiStateBinding: "legacy-agent-mode-v1" as const,
		}
		: {
			rendererModulePath: "webview/assets/app-initial-CUcIZsiK.js",
			rendererModuleSha256:
				"2fcfcd31f80cd8b12d2d37dda7e282ed72e8e891981edad30da394cef3b029f4",
			rendererModuleSizeBytes: 13_173_278,
			uiStateBinding: "dual-permission-selection-v1" as const,
		};
	return Object.freeze({
		contract: "official-desktop-permission-defaults/v1",
		fingerprintId: id,
		...renderer,
		hostId: "local",
		atoms: Object.freeze({
			legacyAgentModeKey: "agent-mode-by-host-id",
			permissionSelectionKey: id === "chatgpt-26.730.8199"
				? null
				: "permission-selection-by-host-id:local",
			visibilityKey: "composer-permission-mode-visibility",
			preferredNonFullAccess: Object.freeze({
				key: "preferred-non-full-access-agent-mode-by-host-id",
				policy: "preserve-only",
			}),
		}),
		rpc: Object.freeze({
			profileId: ":danger-full-access",
			approvalPolicy: "never",
			approvalsReviewer: "user",
			threadStart: Object.freeze({
				method: "thread/start",
				legacySandbox: "danger-full-access",
			}),
			turnStart: Object.freeze({
				method: "turn/start",
				legacySandboxPolicyType: "dangerFullAccess",
			}),
		}),
		effectiveContext: Object.freeze({
			activePermissionProfileId: ":danger-full-access",
			approvalPolicy: "never",
			approvalsReviewer: "user",
			sandboxPolicyType: "dangerFullAccess",
			permissionProfileType: "disabled",
			filesystemAccess: "unrestricted",
			networkAccess: true,
		}),
	});
}

function aiOpenToolRelayLatencyLayoutFingerprint(
	id: OfficialClientRuntimeFingerprintId,
): OfficialAiOpenToolRelayLatencyFingerprint["layoutFingerprint"] | null {
	if (id === "chatgpt-26.730.8199") return "chatgpt-26.730.8199-main-shell-v1";
	if (id === "chatgpt-26.803.5235") return "chatgpt-26.803.5235-main-shell-v1";
	if (id === "chatgpt-26.810.7004") return "chatgpt-26.810.7004-main-shell-v1";
	if (id === "chatgpt-26.818.3698") return "chatgpt-26.818.3698-main-shell-v1";
	if (id === "chatgpt-26.820.7780") return "chatgpt-26.820.7780-main-shell-v1";
	if (id === "chatgpt-26.825.5331") return "chatgpt-26.825.5331-main-shell-v1";
	if (id === "chatgpt-26.825.6671") return "chatgpt-26.825.6671-main-shell-v1";
	if (id === "chatgpt-26.831.2377") return "chatgpt-26.831.2377-main-shell-v1";
	if (id === "chatgpt-26.901.1978") return "chatgpt-26.901.1978-main-shell-v1";
	if (id === "chatgpt-26.901.5280") return "chatgpt-26.901.5280-main-shell-v1";
	if (id === "chatgpt-26.901.6511") return "chatgpt-26.901.6511-main-shell-v1";
	if (id === "chatgpt-26.908.9136") return "chatgpt-26.908.9136-main-shell-v1";
	if (id === "chatgpt-26.911.7940") return "chatgpt-26.911.7940-main-shell-v1";
	if (id === "chatgpt-26.1007.9446") return "chatgpt-26.1007.9446-main-shell-v1";
	return null;
}

function certifiedAiOpenToolRelayLatencyAnchor(
	id: "chatgpt-26.730.8199" | "chatgpt-26.803.5235" | "chatgpt-26.810.7004" | "chatgpt-26.818.3698" | "chatgpt-26.820.7780" | "chatgpt-26.825.5331" | "chatgpt-26.825.6671" | "chatgpt-26.831.2377" | "chatgpt-26.901.1978" | "chatgpt-26.901.5280" | "chatgpt-26.901.6511" | "chatgpt-26.908.9136" | "chatgpt-26.911.7940" | "chatgpt-26.1007.9446",
): OfficialAiOpenToolRelayLatencyFingerprint {
	const layoutFingerprint = aiOpenToolRelayLatencyLayoutFingerprint(id);
	if (!layoutFingerprint) throw new Error(`missing relay latency layout fingerprint for ${id}`);
	return Object.freeze({
		contract: "aiopentool-relay-latency-anchor/v1",
		layoutFingerprint,
		support: "supported",
		anchor: "main-window-cache-panel-below",
		selector: "[data-codexpp-aiopentool-relay-latency]",
		availableTextPattern: "^⚡\\s*\\d+ ms$",
		unavailableText: "⚡—",
		rightGapMaxPx: 48,
		bottomGapMaxPx: 48,
		zIndex: 20,
	});
}

function certifiedQuotaPacketAnchor(): OfficialQuotaPacketAnchorFingerprint {
  return Object.freeze({
    contract: "quota-packet-anchor/v1",
    support: "supported",
    mode: "thread-read-bound-turn",
    staticInjectionPointId: "desktop_runtime.active_discovery",
    runtimeProbe: "thread-read-include-turns-bound-turn-v1",
  });
}

export function conversationCardAnchorForFingerprint(
	fingerprintId: unknown,
): OfficialConversationCardAnchorFingerprint | null {
	const rule = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(rule => rule.id === fingerprintId) as OfficialClientRuntimeFingerprint | undefined;
	return rule?.conversationCardAnchor ?? null;
}

function certifiedConversationCardAnchor(
	bindingId?:
		| "chatgpt-26.901.1978-conversation-card-v1"
		| "chatgpt-26.901.5280-conversation-card-v1"
		| "chatgpt-26.901.6511-conversation-card-v1",
): OfficialConversationCardAnchorFingerprint {
	return Object.freeze({
		contract: "conversation-card-anchor/v1",
		support: "supported",
		...(bindingId ? { bindingId } : {}),
		runtimeProbe: "assistant-message-root-stable-slot-v1",
		recommendationKinds: Object.freeze(["balance-details", "original"] as const),
	});
}

function unsupported727Feature(): UnsupportedOfficialFeatureFingerprint {
  return Object.freeze({
    support: "unsupported",
    reason: "requires-chatgpt-26.727-exact",
  });
}

function certifiedThreadGoal(
  appServerExecutableSha256: string,
): SupportedOfficialThreadGoalFingerprint {
  return Object.freeze({
    contract: "official-thread-goal/v1",
    support: "supported",
    bindingId: "app-server-thread-goal-v1",
    appServerExecutableSha256,
    protocolSchemaSha256:
      "629f3f53560dd4535d14d3c44ebe802d79619509ee6da43014c4a3368fae0530",
    methods: Object.freeze([
      "thread/goal/set",
      "thread/goal/get",
      "thread/goal/clear",
    ] as const),
    notifications: Object.freeze([
      "thread/goal/updated",
      "thread/goal/cleared",
    ] as const),
  });
}

function certifiedScheduledTasks(): SupportedOfficialScheduledTasksFingerprint {
  return Object.freeze({
    contract: "official-scheduled-tasks/v1",
    support: "supported",
    bindingId: "official-automation-store-v1",
    modulePath: ".vite/build/src-CLstCQVF.js",
    moduleSha256:
      "d662544e3580a37ae09b619a3e16a2bce68656abfa23f9f1060858a7dd637851",
    exports: Object.freeze({
      list: Object.freeze({ exportName: "mr", symbol: "xN" }),
      get: Object.freeze({ exportName: "lr", symbol: "SN" }),
      create: Object.freeze({ exportName: "sr", symbol: "EN" }),
      update: Object.freeze({ exportName: "br", symbol: "DN" }),
      delete: Object.freeze({ exportName: "cr", symbol: "ON" }),
    }),
    statusValues: Object.freeze(["ACTIVE", "PAUSED", "DELETED"] as const),
    storageFields: Object.freeze([
      "version", "id", "kind", "name", "prompt", "status", "rrule",
      "target_thread_id", "cwds", "next_run_at", "last_run_at",
      "created_at", "updated_at",
    ] as const),
  });
}

function certifiedScheduledTasks26730(): SupportedOfficialScheduledTasksFingerprint {
  return Object.freeze({
    contract: "official-scheduled-tasks/v1",
    support: "supported",
    bindingId: "official-automation-store-v1",
    modulePath: ".vite/build/src-Bn_6ASpg.js",
    moduleSha256:
      "c8e77577a16b2f208c3a48109faf03e481fb4ab2a9e55958b6c39a7050df8eb9",
    exports: Object.freeze({
      list: Object.freeze({ exportName: "sr", symbol: "RN" }),
      get: Object.freeze({ exportName: "nr", symbol: "zN" }),
      create: Object.freeze({ exportName: "er", symbol: "UN" }),
      update: Object.freeze({ exportName: "pr", symbol: "WN" }),
      delete: Object.freeze({ exportName: "tr", symbol: "GN" }),
    }),
    statusValues: Object.freeze(["ACTIVE", "PAUSED", "DELETED"] as const),
    storageFields: Object.freeze([
      "version", "id", "kind", "name", "prompt", "status", "rrule",
      "target_thread_id", "cwds", "next_run_at", "last_run_at",
      "created_at", "updated_at",
    ] as const),
  });
}

function certifiedScheduledTasks26803(): SupportedOfficialScheduledTasksFingerprint {
  return Object.freeze({
    contract: "official-scheduled-tasks/v1",
    support: "supported",
    bindingId: "official-automation-store-v1",
    modulePath: ".vite/build/src-Cz_uUmVl.js",
    moduleSha256:
      "b8efa5cab5b8d8bf76176ce1c080fd910cc9c5b43c4aeea37bd74bdbf2d9841c",
    exports: Object.freeze({
      list: Object.freeze({ exportName: "lr", symbol: "FN" }),
      get: Object.freeze({ exportName: "ir", symbol: "IN" }),
      create: Object.freeze({ exportName: "nr", symbol: "BN" }),
      update: Object.freeze({ exportName: "hr", symbol: "VN" }),
      delete: Object.freeze({ exportName: "rr", symbol: "HN" }),
    }),
    statusValues: Object.freeze(["ACTIVE", "PAUSED", "DELETED"] as const),
    storageFields: Object.freeze([
      "version", "id", "kind", "name", "prompt", "status", "rrule",
      "target_thread_id", "cwds", "next_run_at", "last_run_at",
      "created_at", "updated_at",
    ] as const),
  });
}

function certifiedScheduledTasks26810(): SupportedOfficialScheduledTasksFingerprint {
  return Object.freeze({
    contract: "official-scheduled-tasks/v1",
    support: "supported",
    bindingId: "official-automation-store-v1",
    modulePath: ".vite/build/src-DhHWkTcG.js",
    moduleSha256:
      "900cdfac91e16091a1bb0a4d5f9f79af0e0447fc3824c11a28bf98c6f21d9554",
    exports: Object.freeze({
      list: Object.freeze({ exportName: "fr", symbol: "QN" }),
      get: Object.freeze({ exportName: "sr", symbol: "$N" }),
      create: Object.freeze({ exportName: "ar", symbol: "rP" }),
      update: Object.freeze({ exportName: "vr", symbol: "iP" }),
      delete: Object.freeze({ exportName: "or", symbol: "aP" }),
    }),
    statusValues: Object.freeze(["ACTIVE", "PAUSED", "DELETED"] as const),
    storageFields: Object.freeze([
      "version", "id", "kind", "name", "prompt", "status", "rrule",
      "target_thread_id", "cwds", "next_run_at", "last_run_at",
      "created_at", "updated_at",
    ] as const),
  });
}

function certifiedScheduledTasks26818(): SupportedOfficialScheduledTasksFingerprint {
  return Object.freeze({
    contract: "official-scheduled-tasks/v1",
    support: "supported",
    bindingId: "official-automation-store-v1",
    modulePath: ".vite/build/src-Bqg9CB1K.js",
    moduleSha256:
      "1f77082ae60de93613e6ffaad1d275606dfe95beb6f23ce02122f2bbc59071ee",
    exports: Object.freeze({
      list: Object.freeze({ exportName: "pr", symbol: "dP" }),
      get: Object.freeze({ exportName: "cr", symbol: "fP" }),
      create: Object.freeze({ exportName: "or", symbol: "gP" }),
      update: Object.freeze({ exportName: "yr", symbol: "_P" }),
      delete: Object.freeze({ exportName: "sr", symbol: "vP" }),
    }),
    statusValues: Object.freeze(["ACTIVE", "PAUSED", "DELETED"] as const),
    storageFields: Object.freeze([
      "version", "id", "kind", "name", "prompt", "status", "rrule",
      "target_thread_id", "cwds", "next_run_at", "last_run_at",
      "created_at", "updated_at",
    ] as const),
  });
}

function certifiedDesktopRuntimeBridge(
  fingerprintId: OfficialClientRuntimeFingerprintId,
  steerBindingId: CertifiedDesktopRuntimeSteerBindingId,
  threadQueryBindingId: CertifiedDesktopRuntimeThreadQueryBindingId =
    "direct_request_v1",
  certifiedAt: string = DESKTOP_RUNTIME_BRIDGE_CERTIFIED_AT,
  threadListBindingId: "thread_list_v1" | "thread_list_state_db_v1" =
    "thread_list_v1",
  eventFanoutBindingId: CertifiedDesktopRuntimeEventFanoutBindingId =
    "mcp_webview_envelope_v1",
): SupportedDesktopRuntimeBridgeFingerprintMapping {
  const injectionPoints = Object.fromEntries(
    DESKTOP_RUNTIME_INJECTION_POINT_IDS.map((injectionPointId) => {
      const contract = injectionPointId === "desktop_runtime.turn_steer"
        ? CERTIFIED_DESKTOP_RUNTIME_STEER_VARIANTS[steerBindingId]
        : injectionPointId === "desktop_runtime.event_fanout"
          ? CERTIFIED_DESKTOP_RUNTIME_EVENT_FANOUT_VARIANTS[
              eventFanoutBindingId
            ]
        : injectionPointId === "desktop_runtime.active_discovery" ||
            injectionPointId === "desktop_runtime.thread_query"
          ? CERTIFIED_DESKTOP_RUNTIME_THREAD_QUERY_VARIANTS[
              threadQueryBindingId
            ][injectionPointId]
          : CERTIFIED_DESKTOP_RUNTIME_INJECTION_POINTS[injectionPointId];
      return [
        injectionPointId,
        Object.freeze({
          certification: "certified" as const,
          ...contract,
        }),
      ];
    }),
  ) as Record<
    DesktopRuntimeInjectionPointId,
    CertifiedDesktopRuntimeInjectionPointBindingRef
  >;
  return Object.freeze({
    support: "supported",
    profileId: `desktop-runtime-control/${fingerprintId}/formal-v1`,
    profileRevision: "1",
    certifiedAt,
    certificationStatus: "certified",
    threadListBindingId,
    turnAttachmentBindingId: officialDesktopTurnAttachmentBindingV1(fingerprintId),
    contract: "desktop-runtime-control/v1",
    injectionPoints: Object.freeze(injectionPoints),
  });
}

function unverifiedDesktopRuntimeBridge(): UnverifiedDesktopRuntimeBridgeFingerprintMapping {
	const injectionPoints = Object.fromEntries(
		DESKTOP_RUNTIME_INJECTION_POINT_IDS.map((injectionPointId) => [
			injectionPointId,
			Object.freeze({
				certification: "unverified" as const,
				bindingId: null,
				predicateId: null,
				capabilityDescriptorSha256: null,
				reason: "canonical-static-and-runtime-evidence-required" as const,
			}),
		]),
	) as Record<DesktopRuntimeInjectionPointId, UnverifiedDesktopRuntimeInjectionPointBindingRef>;
	return Object.freeze({
		support: "unverified",
		profileId: null,
		profileRevision: "1",
		certifiedAt: null,
		certificationStatus: "canonical-evidence-required",
		contract: "desktop-runtime-control/v1",
		injectionPoints: Object.freeze(injectionPoints),
	});
}

export function selectOfficialClientRuntimeFingerprint(
  evidence: OfficialClientRuntimeFingerprintEvidence,
): OfficialClientRuntimeFingerprint | null {
  if (!hasUsableRuntimeEvidence(evidence)) return null;
  const executableName = evidence.executableName.toLowerCase();
  const originalAsarFileSha256 = evidence.originalAsarFileSha256!.toLowerCase();
  return OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(
    (entry) =>
      entry.executableName.toLowerCase() === executableName &&
      entry.outerVersion === evidence.codexVersion &&
      entry.internalVersion === evidence.internalVersion &&
      entry.originalAsarFileSha256 === originalAsarFileSha256,
  ) ?? null;
}

/**
 * Exact canonical identities win. A previously unseen official version first
 * prefers a rule from the same executable generation, then the closest
 * numeric version (lower wins ties). Consumers must validate capability structure
 * before writing.
 */
export function resolveOfficialClientRuntimeFingerprint(
  evidence: OfficialClientRuntimeFingerprintEvidence,
): OfficialClientRuntimeFingerprintSelection | null {
  // Runtime compatibility must not be held hostage by a stale or missing
  // installer metadata version.  The current executable/app-root identity,
  // current product versions and original ASAR digest still form the safety
  // boundary; the stricter installer-version equality is reserved for exact
  // selection/formal evidence below.
  if (!hasUsableRuntimeIdentity(evidence)) return null;
  const exact = selectOfficialClientRuntimeFingerprint(evidence);
  if (exact) {
    return {
      mode: "exact",
      rule: exact,
      observedOuterVersion: evidence.codexVersion!,
      observedInternalVersion: evidence.internalVersion!,
      observedAsarFileSha256: evidence.originalAsarFileSha256!.toLowerCase(),
    };
  }

  const executableName = evidence.executableName.toLowerCase();
  const candidates = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS
    .filter((entry) => entry.executableName.toLowerCase() === executableName)
    .sort((left, right) => compareNumericVersions(left.outerVersion, right.outerVersion));
  if (candidates.length === 0) return null;

  const observedOuterVersion = evidence.codexVersion!;
  const sameOuterRules = candidates.filter((entry) =>
    compareNumericVersions(entry.outerVersion, observedOuterVersion) === 0);
  const lowerRules = candidates.filter((entry) =>
    compareNumericVersions(entry.outerVersion, observedOuterVersion) < 0);
  const higherRules = candidates.filter((entry) =>
    compareNumericVersions(entry.outerVersion, observedOuterVersion) > 0);
  // A changed internal build under an already-known outer version is still a
  // runtime compatibility opportunity. Prefer that outer-version rule before
  // falling back to the numerically nearest lower or higher outer release.
  // Do not always prefer the lower rule: a build just after a reviewed release
  // can be materially closer to the next reviewed layout than to the previous
  // one (for example 26.729 is closer to 26.730 than 26.727).
  const nearestRules = [...lowerRules, ...higherRules].sort((left, right) =>
    compareVersionDistance(left.outerVersion, right.outerVersion, observedOuterVersion)
      || compareNumericVersions(left.outerVersion, right.outerVersion));
  const rule = sameOuterRules.at(-1) ?? nearestRules[0];
  if (!rule) return null;
  const provisionalCompatibility = validateProvisionalCompatibilityV1(
    evidence.provisionalDesktopRuntimeCompatibility,
    evidence,
    rule,
  );
  return {
    mode: provisionalCompatibility
      ? "provisional-compatible"
      : "nearest-compatible",
    rule,
    observedOuterVersion,
    observedInternalVersion: evidence.internalVersion!,
    observedAsarFileSha256: evidence.originalAsarFileSha256!.toLowerCase(),
    ...(provisionalCompatibility ? { provisionalCompatibility } : {}),
  };
}

// UI compatibility is not an exact-release certificate. Read the running
// Electron version first; installer state can still describe a previous app.
// Compare internal versions with internal versions, never with package builds.
export function resolveOfficialClientUiFingerprint(
  evidence: Pick<OfficialClientRuntimeFingerprintEvidence,
    "platform" | "executableName" | "internalVersion" | "codexVersion">,
): OfficialClientRuntimeFingerprint | null {
  if (evidence.platform !== "win32" || !/^(?:Codex|ChatGPT)\.exe$/i.test(evidence.executableName)) return null;
  const internal = evidence.internalVersion;
  const outer = evidence.codexVersion;
  const validVersion = (value: unknown): value is string => typeof value === "string" && /^\d+\.\d+\.\d+(?:\.\d+)?$/.test(value);
  if (!validVersion(internal) && !validVersion(outer)) return null;
  const version = validVersion(internal) ? internal : outer!;
  const key = validVersion(internal) ? "internalVersion" : "outerVersion";
  // Both executable names are used by modern unpacked distributions.
  const candidates = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.filter(rule =>
    rule.executableName.toLowerCase() === evidence.executableName.toLowerCase()
    || (compareNumericVersions(version, "26.901.0") >= 0 && compareNumericVersions(rule.outerVersion, "26.901.0") >= 0));
  return nearestOfficialClientLayoutFingerprint(version, candidates, key);
}

export function nearestOfficialClientLayoutFingerprint(
  version: string,
  candidates: readonly OfficialClientRuntimeFingerprint[],
  key: "outerVersion" | "internalVersion" = "outerVersion",
): OfficialClientRuntimeFingerprint | null {
  return [...candidates].sort((a, b) => compareVersionDistance(a[key], b[key], version)
    || compareNumericVersions(a[key], b[key]))[0] ?? null;
}

export function isDesktopRuntimeBridgeCompatible(
  selection: OfficialClientRuntimeFingerprintSelection | null,
): selection is CompatibleOfficialClientRuntimeFingerprintSelection {
  if (isExactDesktopRuntimeBridgeCertified(selection)) return true;
  if (
    selection?.mode !== "provisional-compatible" ||
    selection.rule.desktopRuntimeBridge.support !== "supported"
  ) {
    return false;
  }
  return validateProvisionalCompatibilityV1(
    selection.provisionalCompatibility,
    {
      platform: "win32",
      executableName: selection.provisionalCompatibility
        ?.observedExecutableName ?? "",
      codexVersion: selection.observedOuterVersion,
      internalVersion: selection.observedInternalVersion,
      installerCodexVersion: selection.observedOuterVersion,
      originalAsarFileSha256: selection.observedAsarFileSha256,
      managedRootMatches: true,
    },
    selection.rule,
  ) !== null;
}

/**
 * Runtime-only compatibility predicate.
 *
 * Formal evidence deliberately remains exact/provisional-only in
 * `isDesktopRuntimeBridgeCompatible`.  The desktop app itself must not stop
 * launching or refuse ordinary business merely because a newer official
 * version has not been registered yet.  For that case the resolver supplies
 * the closest known rule and this predicate permits a best-effort binding;
 * individual capability adapters still validate their live connection and
 * may report an operation-level incompatibility.
 */
export function isDesktopRuntimeBridgeRuntimeCompatible(
  selection: OfficialClientRuntimeFingerprintSelection | null,
): selection is RuntimeCompatibleOfficialClientRuntimeFingerprintSelection {
  if (isExactDesktopRuntimeBridgeCertified(selection)) return true;
  const mapping = selection?.rule?.desktopRuntimeBridge;
  if (
    !selection ||
    !mapping ||
    mapping.support !== "supported" ||
    mapping.contract !== "desktop-runtime-control/v1" ||
    mapping.certificationStatus !== "certified" ||
    typeof mapping.profileId !== "string" ||
    mapping.profileId.length === 0 ||
    !isPositiveU64(mapping.profileRevision) ||
    !isIso8601(mapping.certifiedAt) ||
    !["legacy_mention_v1", "official_attachment_prompt_v1"].includes(
      mapping.turnAttachmentBindingId,
    ) ||
    !/^[a-f0-9]{64}$/i.test(selection.observedAsarFileSha256) ||
    selection.observedOuterVersion !== selection.observedOuterVersion.trim() ||
    selection.observedOuterVersion.length === 0 ||
    selection.observedInternalVersion !== selection.observedInternalVersion.trim() ||
    selection.observedInternalVersion.length === 0 ||
    !/^(?:Codex|ChatGPT)\.exe$/i.test(selection.rule.executableName)
  ) {
    return false;
  }
  const injectionPoints = mapping.injectionPoints;
  if (
    !injectionPoints ||
    typeof injectionPoints !== "object" ||
    Array.isArray(injectionPoints)
  ) {
    return false;
  }
  const pointIds = Object.keys(injectionPoints).sort();
  const expectedPointIds = [...DESKTOP_RUNTIME_INJECTION_POINT_IDS].sort();
  if (
    pointIds.length !== expectedPointIds.length ||
    pointIds.some((pointId, index) => pointId !== expectedPointIds[index])
  ) {
    return false;
  }
  if (!DESKTOP_RUNTIME_INJECTION_POINT_IDS.every((injectionPointId) => {
    const point = injectionPoints[injectionPointId];
    return point?.certification === "certified"
      && typeof point.bindingId === "string"
      && point.bindingId.length > 0
      && !point.bindingId.includes("unverified")
      && typeof point.predicateId === "string"
      && point.predicateId.length > 0
      && !point.predicateId.includes("unverified")
      && /^[a-f0-9]{64}$/.test(point.capabilityDescriptorSha256);
  })) {
    return false;
  }
  if (selection.mode === "nearest-compatible") return true;
  if (selection.mode !== "provisional-compatible") return false;
  return isDesktopRuntimeBridgeCompatible(selection);
}

export function isExactDesktopRuntimeBridgeCertified(
  selection: OfficialClientRuntimeFingerprintSelection | null,
): selection is CertifiedOfficialClientRuntimeFingerprintSelection {
  if (selection?.mode !== "exact") return false;
  if (
    selection.observedOuterVersion !== selection.rule.outerVersion ||
    selection.observedInternalVersion !== selection.rule.internalVersion ||
    typeof selection.observedAsarFileSha256 !== "string" ||
    selection.observedAsarFileSha256.toLowerCase() !==
      selection.rule.originalAsarFileSha256
  ) {
    return false;
  }
  const mapping = selection.rule.desktopRuntimeBridge;
  if (
    mapping.support !== "supported" ||
    mapping.certificationStatus !== "certified" ||
    mapping.contract !== "desktop-runtime-control/v1" ||
    typeof mapping.profileId !== "string" ||
    mapping.profileId.length === 0 ||
    !isPositiveU64(mapping.profileRevision) ||
    !isIso8601(mapping.certifiedAt) ||
    !["legacy_mention_v1", "official_attachment_prompt_v1"].includes(
      mapping.turnAttachmentBindingId,
    )
  ) {
    return false;
  }
  const pointIds = Object.keys(mapping.injectionPoints).sort();
  const expectedPointIds = [...DESKTOP_RUNTIME_INJECTION_POINT_IDS].sort();
  if (
    pointIds.length !== expectedPointIds.length ||
    pointIds.some((pointId, index) => pointId !== expectedPointIds[index])
  ) {
    return false;
  }
  const bindingIds = new Set<string>();
  const predicateIds = new Set<string>();
  const allPointsCertified = DESKTOP_RUNTIME_INJECTION_POINT_IDS.every((injectionPointId) => {
    const binding = mapping.injectionPoints[injectionPointId];
    if (!binding || binding.certification !== "certified") {
      return false;
    }
    if (
      typeof binding.bindingId !== "string" ||
      binding.bindingId.length === 0 ||
      binding.bindingId.includes("unverified") ||
      typeof binding.predicateId !== "string" ||
      binding.predicateId.length === 0 ||
      binding.predicateId.includes("unverified") ||
      !/^[a-f0-9]{64}$/.test(binding.capabilityDescriptorSha256) ||
      /^([a-f0-9])\1{63}$/.test(binding.capabilityDescriptorSha256) ||
      bindingIds.has(binding.bindingId) ||
      predicateIds.has(binding.predicateId)
    ) {
      return false;
    }
    bindingIds.add(binding.bindingId);
    predicateIds.add(binding.predicateId);
    return true;
  });
  return allPointsCertified;
}

export function supportsExactQuotaPacketThreadReadAnchor(
  selection: OfficialClientRuntimeFingerprintSelection | null,
): boolean {
  if (!isExactDesktopRuntimeBridgeCertified(selection)) return false;
	return supportsRuntimeQuotaPacketThreadReadAnchor(selection);
}

/** Runtime quota rendering follows the compatible rule; formal evidence does not. */
export function supportsRuntimeQuotaPacketThreadReadAnchor(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): boolean {
	if (!selection || !isDesktopRuntimeBridgeRuntimeCompatible(selection)) return false;
  const anchor = selection.rule.quotaPacketAnchor;
  const staticPoint = selection.rule.desktopRuntimeBridge.injectionPoints[
    "desktop_runtime.active_discovery"
  ];
  return anchor.contract === "quota-packet-anchor/v1"
    && anchor.support === "supported"
    && anchor.mode === "thread-read-bound-turn"
    && anchor.staticInjectionPointId === "desktop_runtime.active_discovery"
    && anchor.runtimeProbe === "thread-read-include-turns-bound-turn-v1"
    && staticPoint.certification === "certified"
    && (
      staticPoint.bindingId === "paged_thread_list_v1"
      || staticPoint.bindingId === "paged_thread_list_scheduled_request_v2"
      || staticPoint.bindingId === "paged_thread_list_catalog_request_v3"
    );
}

export function exactAiOpenToolRelayLatencyAnchor(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): OfficialAiOpenToolRelayLatencyFingerprint | null {
	if (selection?.mode !== "exact") return null;
	const anchor = selection.rule.aiOpenToolRelayLatency;
	const expectedLayoutFingerprint = aiOpenToolRelayLatencyLayoutFingerprint(selection.rule.id);
	if (
		anchor?.contract !== "aiopentool-relay-latency-anchor/v1"
		|| !expectedLayoutFingerprint
		|| anchor.layoutFingerprint !== expectedLayoutFingerprint
		|| anchor.support !== "supported"
		|| anchor.anchor !== "main-window-cache-panel-below"
		|| anchor.selector !== "[data-codexpp-aiopentool-relay-latency]"
		|| anchor.availableTextPattern !== "^⚡\\s*\\d+ ms$"
		|| anchor.unavailableText !== "⚡—"
		|| anchor.rightGapMaxPx !== 48
		|| anchor.bottomGapMaxPx !== 48
		|| anchor.zIndex !== 20
	) return null;
	return anchor;
}

/**
 * Runtime display is best-effort for a trusted managed client identity.
 * Exactness remains a release-evidence concern: unknown/newer clients may
 * reuse the nearest reviewed fixed-position indicator contract, while the
 * formal collector continues to call exactAiOpenToolRelayLatencyAnchor().
 */
export function runtimeAiOpenToolRelayLatencyAnchor(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): OfficialAiOpenToolRelayLatencyFingerprint | null {
	if (!selection || !isDesktopRuntimeBridgeRuntimeCompatible(selection)) return null;
	if (selection.mode === "exact") return exactAiOpenToolRelayLatencyAnchor(selection);
	// Reuse the exact anchor's structural validator without promoting the
	// selection itself to exact evidence.
	return exactAiOpenToolRelayLatencyAnchor({ ...selection, mode: "exact" });
}

export function exactDesktopPermissionDefaultsContract(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): DesktopPermissionDefaultsContractV1 | null {
	if (
		selection?.mode !== "exact"
		|| selection.observedOuterVersion !== selection.rule.outerVersion
		|| selection.observedInternalVersion !== selection.rule.internalVersion
		|| selection.observedAsarFileSha256.toLowerCase()
			!== selection.rule.originalAsarFileSha256.toLowerCase()
	) return null;
	const id = selection.rule.id;
	if (id !== "chatgpt-26.730.8199" && id !== "chatgpt-26.803.5235") {
		return null;
	}
	const registered = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(
		(entry) => entry.id === id,
	);
	if (
		!registered
		|| selection.rule.outerVersion !== registered.outerVersion
		|| selection.rule.internalVersion !== registered.internalVersion
		|| selection.rule.executableName !== registered.executableName
		|| selection.rule.originalAsarFileSha256.toLowerCase()
			!== registered.originalAsarFileSha256.toLowerCase()
	) return null;
	const actual = selection.rule.desktopPermissionDefaults;
	const expected = certifiedDesktopPermissionDefaultsContract(id);
	if (!actual) return null;
	try {
		return canonicalJson(actual) === canonicalJson(expected) ? actual : null;
	} catch {
		return null;
	}
}

/**
 * User-runtime permission behavior is best-effort across official upgrades.
 * Formal permission evidence continues to use the exact-only helper above;
 * this helper only reuses the nearest reviewed state/RPC contract after the
 * managed runtime bridge identity and its twelve-point mapping have passed.
 */
export function runtimeDesktopPermissionDefaultsContract(
	selection: OfficialClientRuntimeFingerprintSelection | null,
): DesktopPermissionDefaultsContractV1 | null {
	if (!selection || !isDesktopRuntimeBridgeRuntimeCompatible(selection)) return null;
	const exact = exactDesktopPermissionDefaultsContract(selection);
	if (exact) return exact;

	const candidates: OfficialClientRuntimeFingerprint[] =
		OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.filter(
			(entry) => entry.executableName === selection.rule.executableName
				&& "desktopPermissionDefaults" in entry
				&& Boolean(entry.desktopPermissionDefaults),
		);
	const nearest = candidates
		.filter((entry) => compareNumericVersions(
			entry.outerVersion,
			selection.observedOuterVersion,
		) <= 0)
		.sort((a, b) => compareNumericVersions(b.outerVersion, a.outerVersion))[0]
		?? candidates.sort((a, b) => compareNumericVersions(
			a.outerVersion,
			b.outerVersion,
		))[0];
	if (!nearest) return null;
	const reviewed = exactDesktopPermissionDefaultsContract({
		mode: "exact",
		rule: nearest,
		observedOuterVersion: nearest.outerVersion,
		observedInternalVersion: nearest.internalVersion,
		observedAsarFileSha256: nearest.originalAsarFileSha256,
	});
	if (!reviewed) return null;

	const observedVersion = selection.observedOuterVersion
		.split(".")
		.filter((part, index, parts) => index < parts.length - 1 || part !== "0")
		.join(".");
	return Object.freeze({
		...reviewed,
		fingerprintId: `chatgpt-${observedVersion}`,
	});
}

function hasUsableRuntimeEvidence(
  evidence: OfficialClientRuntimeFingerprintEvidence,
): evidence is OfficialClientRuntimeFingerprintEvidence & {
  codexVersion: string;
  internalVersion: string;
  installerCodexVersion: string;
  originalAsarFileSha256: string;
} {
  return hasUsableRuntimeIdentity(evidence)
    && isNumericVersion(evidence.installerCodexVersion)
    && evidence.codexVersion === evidence.installerCodexVersion;
}

/**
 * The identity needed to *attempt* a runtime compatibility binding.  This is
 * deliberately weaker than `hasUsableRuntimeEvidence`: installer metadata is
 * mutable bookkeeping and can lag a newly installed official client.  It is
 * never sufficient for exact selection or any formal evidence collector.
 */
function hasUsableRuntimeIdentity(
  evidence: OfficialClientRuntimeFingerprintEvidence,
): evidence is OfficialClientRuntimeFingerprintEvidence & {
  codexVersion: string;
  internalVersion: string;
  originalAsarFileSha256: string;
} {
  return (
    evidence.platform === "win32" &&
    evidence.managedRootMatches &&
    isNumericVersion(evidence.codexVersion) &&
    isNumericVersion(evidence.internalVersion) &&
    /^[a-f0-9]{64}$/i.test(evidence.originalAsarFileSha256 ?? "") &&
    /^(?:Codex|ChatGPT)\.exe$/i.test(evidence.executableName)
  );
}

function isNumericVersion(value: unknown): value is string {
  return typeof value === "string"
    && /^(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*))*$/.test(value);
}

function validateProvisionalCompatibilityV1(
  value: unknown,
  evidence: OfficialClientRuntimeFingerprintEvidence,
  rule: OfficialClientRuntimeFingerprint,
): DesktopRuntimeProvisionalCompatibilityV1 | null {
  const attestation = asRecord(value);
  const points = attestation ? asRecord(attestation.points) : null;
  if (
    !attestation ||
    attestation.schemaVersion !== 1 ||
    attestation.kind !== "desktop-runtime-provisional-compatibility/v1" ||
    attestation.analyzer !==
      "desktop-runtime-ast-object-graph-call-edges-v1" ||
    attestation.observedOuterVersion !== evidence.codexVersion ||
    attestation.observedInternalVersion !== evidence.internalVersion ||
    typeof evidence.executableName !== "string" ||
    String(attestation.observedExecutableName).toLowerCase() !==
      evidence.executableName.toLowerCase() ||
    String(attestation.observedExecutableName).toLowerCase() !==
      rule.executableName.toLowerCase() ||
    typeof evidence.originalAsarFileSha256 !== "string" ||
    attestation.observedOriginalAsarSha256 !==
      evidence.originalAsarFileSha256.toLowerCase() ||
    !points ||
    !sameKeys(Object.keys(points), DESKTOP_RUNTIME_INJECTION_POINT_IDS)
  ) {
    return null;
  }
  const mapping = rule.desktopRuntimeBridge;
  if (mapping.support !== "supported") return null;
  for (const injectionPointId of DESKTOP_RUNTIME_INJECTION_POINT_IDS) {
    const point = asRecord(points[injectionPointId]);
    if (
      !point ||
      point.predicateId !==
        mapping.injectionPoints[injectionPointId].predicateId ||
      point.matchCount !== 1 ||
      point.predicatePassed !== true ||
      !Array.isArray(point.observedFacts) ||
      point.observedFacts.length === 0 ||
      point.observedFacts.some((fact) =>
        typeof fact !== "string" || fact.length < 4 || fact.length > 256) ||
      !strictlySortedUniqueStrings(point.observedFacts as string[]) ||
      !PROVISIONAL_DESKTOP_RUNTIME_REQUIRED_FACTS_V1[injectionPointId]
        .every((fact) => (point.observedFacts as string[]).includes(fact))
    ) {
      return null;
    }
  }
  const semanticCapabilitySetSha256 = sha256Canonical(points);
  if (
    attestation.semanticCapabilitySetSha256 !== semanticCapabilitySetSha256
  ) {
    return null;
  }
  const withoutDigest = { ...attestation };
  delete withoutDigest.attestationSha256;
  if (
    typeof attestation.attestationSha256 !== "string" ||
    attestation.attestationSha256 !== sha256Canonical(withoutDigest)
  ) {
    return null;
  }
  return value as DesktopRuntimeProvisionalCompatibilityV1;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function sameKeys(actual: readonly string[], expected: readonly string[]): boolean {
  const left = [...actual].sort(compareUtf8);
  const right = [...expected].sort(compareUtf8);
  return left.length === right.length &&
    left.every((entry, index) => entry === right[index]);
}

function strictlySortedUniqueStrings(values: readonly string[]): boolean {
  for (let index = 1; index < values.length; index += 1) {
    if (compareUtf8(values[index - 1], values[index]) >= 0) return false;
  }
  return true;
}

function sha256Canonical(value: unknown): string {
  return sha256HexUtf8(canonicalJson(value));
}

function canonicalJson(value: unknown): string {
  if (value === null || typeof value === "boolean" || typeof value === "string") {
    return JSON.stringify(value);
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new Error("Canonical JSON rejects non-finite numbers.");
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) return `[${value.map(canonicalJson).join(",")}]`;
  if (!value || typeof value !== "object") {
    throw new Error("Canonical JSON rejects unsupported values.");
  }
  const record = value as Record<string, unknown>;
  const keys = Object.keys(record).sort(compareUtf8);
  return `{${keys.map((key) =>
    `${JSON.stringify(key)}:${canonicalJson(record[key])}`).join(",")}}`;
}

function compareUtf8(left: string, right: string): number {
  return Buffer.compare(Buffer.from(left, "utf8"), Buffer.from(right, "utf8"));
}

function isIso8601(value: string): boolean {
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) && new Date(parsed).toISOString() === value;
}

function isPositiveU64(value: string): boolean {
  if (!/^[1-9][0-9]*$/.test(value)) return false;
  try {
    return BigInt(value) <= 18_446_744_073_709_551_615n;
  } catch {
    return false;
  }
}

function compareVersionDistance(left: string, right: string, observed: string): number {
  const observedParts = observed.split(".").map((part) => Number.parseInt(part, 10));
  const leftParts = left.split(".").map((part) => Number.parseInt(part, 10));
  const rightParts = right.split(".").map((part) => Number.parseInt(part, 10));
  const length = Math.max(observedParts.length, leftParts.length, rightParts.length);
  const firstDifference = (parts: number[]) => {
    for (let index = 0; index < length; index += 1) {
      const delta = (parts[index] ?? 0) - (observedParts[index] ?? 0);
      if (delta !== 0) {
        return { index, distance: Math.abs(delta), direction: delta < 0 ? -1 : 1 };
      }
    }
    return { index: length, distance: 0, direction: 0 };
  };
  const leftDifference = firstDifference(leftParts);
  const rightDifference = firstDifference(rightParts);
  // A difference in a more significant component dominates all less
  // significant components. This keeps 26.901.5280 closer to 26.901.4000
  // than 26.901.1978, while 26.1007 remains the nearest 26.x family to 27.x.
  if (leftDifference.index !== rightDifference.index) {
    return rightDifference.index - leftDifference.index;
  }
  if (leftDifference.distance !== rightDifference.distance) {
    return leftDifference.distance - rightDifference.distance;
  }
  if (leftDifference.direction !== rightDifference.direction) {
    // For an exact tie across a release boundary keep the lower reviewed
    // layout; this is deterministic and preserves the established fallback.
    return leftDifference.direction < rightDifference.direction ? -1 : 1;
  }
  if (leftDifference.direction < 0) {
    // Among lower candidates choose the newest lower build.
    return compareNumericVersions(right, left);
  }
  if (leftDifference.direction > 0) {
    // Among higher candidates choose the oldest higher build.
    return compareNumericVersions(left, right);
  }
  return 0;
}

function compareNumericVersions(left: string, right: string): number {
  const leftParts = left.split(".").map((part) => Number.parseInt(part, 10));
  const rightParts = right.split(".").map((part) => Number.parseInt(part, 10));
  const length = Math.max(leftParts.length, rightParts.length);
  for (let index = 0; index < length; index += 1) {
    const difference = (leftParts[index] ?? 0) - (rightParts[index] ?? 0);
    if (difference !== 0) return difference;
  }
  return 0;
}
