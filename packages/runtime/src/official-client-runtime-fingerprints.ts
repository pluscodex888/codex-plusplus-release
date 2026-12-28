// Display-only bindings for the Electron renderer.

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

export type OfficialModelCatalogLoadPatchModeV1 =
	| "preserve-native-reasoning-shape-v1"
	| "ensure-selectable-reasoning-objects-v1";

export interface ComposerInteractionDomBinding {
  editorSelector: string;
  threadIdAttribute: string;
  /** Native row key can retain a draft alias after its conversation starts. */
  resolvedThreadIdAttribute?: string;
  selectedAttribute: string;
  selectedValue: "true";
  threadIdPrefix: "local:";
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

export interface OfficialClientRuntimeFingerprint {
  id: OfficialClientRuntimeFingerprintId;
  conversationCardAnchor?: OfficialConversationCardAnchorFingerprint;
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
}

export const OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS: readonly OfficialClientRuntimeFingerprint[] = [
  {
    "id": "codex-26.602"
  },
  {
    "id": "chatgpt-26.707"
  },
  {
    "id": "chatgpt-26.715"
  },
  {
    "id": "chatgpt-26.721"
  },
  {
    "id": "chatgpt-26.721.11231"
  },
  {
    "id": "chatgpt-26.727.4816"
  },
  {
    "id": "chatgpt-26.727.6591"
  },
  {
    "id": "chatgpt-26.730.8199"
  },
  {
    "id": "chatgpt-26.803.5235"
  },
  {
    "id": "chatgpt-26.810.7004"
  },
  {
    "id": "chatgpt-26.818.3698"
  },
  {
    "id": "chatgpt-26.820.7780"
  },
  {
    "id": "chatgpt-26.825.5331"
  },
  {
    "id": "chatgpt-26.825.6671"
  },
  {
    "id": "chatgpt-26.831.2377"
  },
  {
    "id": "chatgpt-26.901.1978",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "bindingId": "chatgpt-26.901.1978-conversation-card-v1",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    },
    "enhancedSettingsUi": {
      "bindingId": "chatgpt-26.901.1978-enhanced-settings-v1",
      "legacyLayout": "back-to-app-groups",
      "profileAnchor": "sidebar-bottom-0-profile-menu-v1",
      "modelAccessRoute": {
        "ready": "bound-settings-mount",
        "retryCount": 40,
        "retryDelayMs": 250
      },
      "position": "before-personal"
    }
  },
  {
    "id": "chatgpt-26.901.5280",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "bindingId": "chatgpt-26.901.5280-conversation-card-v1",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    },
    "enhancedSettingsUi": {
      "bindingId": "chatgpt-26.901.5280-enhanced-settings-v1",
      "legacyLayout": "back-to-app-groups",
      "profileAnchor": "sidebar-bottom-0-profile-menu-v1",
      "modelAccessRoute": {
        "ready": "bound-settings-mount",
        "retryCount": 40,
        "retryDelayMs": 250
      },
      "position": "before-personal"
    }
  },
  {
    "id": "chatgpt-26.901.6511",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "bindingId": "chatgpt-26.901.6511-conversation-card-v1",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    },
    "enhancedSettingsUi": {
      "bindingId": "chatgpt-26.901.6511-enhanced-settings-v1",
      "legacyLayout": "back-to-app-groups",
      "profileAnchor": "sidebar-bottom-0-profile-menu-v1",
      "modelAccessRoute": {
        "ready": "bound-settings-mount",
        "retryCount": 40,
        "retryDelayMs": 250
      },
      "position": "before-personal"
    }
  },
  {
    "id": "chatgpt-26.908.9136",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    }
  },
  {
    "id": "chatgpt-26.911.7940",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    },
    "enhancedSettingsUi": {
      "bindingId": "chatgpt-26.911.7940-enhanced-settings-v1",
      "profileTriggerSelector": "button[aria-label=\"打开个人资料菜单\"],button[aria-label=\"Open profile menu\"]",
      "navigationSelector": "nav.sidebar-navigation",
      "itemSelector": "button[data-settings-panel-slug]",
      "sectionSelector": "[class~='group/nav-section']",
      "profileLabelSelector": "div.flex.w-full.min-w-0 > span.flex-1",
      "contentSelector": "[data-app-shell-focus-area=\"main\"]",
      "position": "before-personal"
    },
    "homeNavigationUi": {
      "bindingId": "chatgpt-26.911.7940-home-navigation-v1",
      "itemSelector": "button.sidebar-item:not([data-settings-panel-slug]):not([data-codexpp])",
      "hiddenLabels": [
        "安全",
        "Security",
        "Safety",
        "探索",
        "Explore"
      ]
    }
  },
  {
    "id": "chatgpt-26.1007.9446",
    "conversationCardAnchor": {
      "contract": "conversation-card-anchor/v1",
      "support": "supported",
      "runtimeProbe": "assistant-message-root-stable-slot-v1",
      "recommendationKinds": [
        "balance-details",
        "original"
      ]
    },
    "enhancedSettingsUi": {
      "bindingId": "chatgpt-26.1007.9446-enhanced-settings-v1",
      "navigationSelector": "nav.sidebar-navigation",
      "itemSelector": "button[data-settings-panel-slug]",
      "sectionSelector": "[class~='group/nav-section']",
      "profileLabelSelector": "[data-menu-row-content] > span.flex-1",
      "contentSelector": "[data-app-shell-focus-area=\"main\"]",
      "position": "before-personal"
    }
  }
];

export function conversationCardAnchorForFingerprint(
	fingerprintId: unknown,
): OfficialConversationCardAnchorFingerprint | null {
	const rule = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(rule => rule.id === fingerprintId) as OfficialClientRuntimeFingerprint | undefined;
	return rule?.conversationCardAnchor ?? null;
}
