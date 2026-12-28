export type ModelAccessSidebarLayout =
  | "legacy-codex"
  | "modern-chatgpt"
  | "modern-chatgpt-work"
  | "modern-chatgpt-26.721"
  | "modern-chatgpt-26.721-work"
  | "modern-chatgpt-26.1007";

export interface ModelAccessSidebarPlacementInput {
  executableName: string;
  clientIdentity?:
    | "chatgpt-26.721"
    | "chatgpt-26.901.1978"
    | "chatgpt-26.901.5280"
    | "chatgpt-26.901.6511"
    | "chatgpt-26.1007.9446"
    | null;
  actionableLabels: readonly string[];
  sectionLabels: readonly string[];
  visibleLabels?: readonly string[];
}

export interface ModelAccessSidebarPlacement {
  layout: ModelAccessSidebarLayout;
  anchorLabel: string;
  sectionLabel: string | null;
}

const AUTOMATION_LABELS = ["自动化", "automations", "automation"] as const;
const PROJECT_SECTION_LABELS = ["项目", "projects"] as const;
const WORK_LABELS = ["工作", "work", "工作区", "workspaces"] as const;
const CHATGPT_26721_QUICK_CHAT_LABELS = ["快速对话", "quick chat"] as const;
const CHATGPT_26721_PULL_REQUEST_LABELS = ["拉取请求", "pull requests"] as const;
const CHATGPT_26721_SCHEDULED_LABELS = ["已安排", "scheduled"] as const;
const CHATGPT_26721_NEW_TASK_LABELS = ["新建任务", "new task"] as const;
const PLUGIN_LABELS = ["插件", "plugins"] as const;
const MAIN_SHELL_LABELS = [
  "自动化",
  "automations",
  "automation",
  "任务",
  "tasks",
  "应用",
  "apps",
  "搜索",
  "search",
  "新对话",
  "新聊天",
  "new chat",
] as const;
const FALLBACK_ANCHOR_PRIORITY = [
  ...AUTOMATION_LABELS,
  "任务",
  "tasks",
  "应用",
  "apps",
  "插件",
  "plugins",
  "搜索",
  "search",
  "新对话",
  "新聊天",
  "new chat",
  "工作",
  "work",
] as const;

function normalizedLabel(value: string): string {
  return value.replace(/\s+/g, " ").trim().toLowerCase();
}

function firstOriginalLabel(
  values: readonly string[],
  candidates: readonly string[],
): string | null {
  const wanted = new Set(candidates.map(normalizedLabel));
  return values.find((value) => wanted.has(normalizedLabel(value))) ?? null;
}

function lastOriginalLabel(
  values: readonly string[],
  candidates: readonly string[],
): string | null {
  const wanted = new Set(candidates.map(normalizedLabel));
  return [...values].reverse().find((value) => wanted.has(normalizedLabel(value))) ?? null;
}

export function selectModelAccessSidebarPlacement(
  input: ModelAccessSidebarPlacementInput,
): ModelAccessSidebarPlacement | null {
  const executableName = normalizedLabel(input.executableName).split(/[\\/]/).pop() ?? "";
  const isLegacyCodex = executableName === "codex.exe";
  const isModernChatGpt = executableName === "chatgpt.exe";
  const isSandboxedPreloadWithoutExecutable = executableName === "";
  if (!isLegacyCodex && !isModernChatGpt && !isSandboxedPreloadWithoutExecutable) return null;

  const automation = firstOriginalLabel(input.actionableLabels, AUTOMATION_LABELS);
  const projectSection = firstOriginalLabel(input.sectionLabels, PROJECT_SECTION_LABELS);
  const workSection = firstOriginalLabel(input.sectionLabels, WORK_LABELS);
  const workMarker = firstOriginalLabel(
    [...input.actionableLabels, ...input.sectionLabels, ...(input.visibleLabels ?? [])],
    WORK_LABELS,
  );
  const newTaskMarker = firstOriginalLabel(
    [...input.actionableLabels, ...(input.visibleLabels ?? [])],
    CHATGPT_26721_NEW_TASK_LABELS,
  );
  const isWorkMode = Boolean(workMarker || newTaskMarker);
  const visibleShellLabels = [
    ...input.actionableLabels,
    ...input.sectionLabels,
    ...(input.visibleLabels ?? []),
  ];
  const chatGpt26721Fingerprint = Boolean(
    firstOriginalLabel(visibleShellLabels, CHATGPT_26721_QUICK_CHAT_LABELS) &&
    firstOriginalLabel(visibleShellLabels, CHATGPT_26721_PULL_REQUEST_LABELS) &&
    firstOriginalLabel(visibleShellLabels, CHATGPT_26721_SCHEDULED_LABELS) &&
    firstOriginalLabel(input.actionableLabels, PLUGIN_LABELS) &&
    projectSection
  );
  const chatGpt26721WorkFingerprint = Boolean(
    isWorkMode &&
    newTaskMarker &&
    firstOriginalLabel(visibleShellLabels, CHATGPT_26721_SCHEDULED_LABELS) &&
    firstOriginalLabel(input.actionableLabels, PLUGIN_LABELS) &&
    projectSection
  );
  const pluginAnchor = firstOriginalLabel(input.actionableLabels, PLUGIN_LABELS);
  const anchor =
    automation ??
    lastOriginalLabel(input.actionableLabels, FALLBACK_ANCHOR_PRIORITY);
  const mainShellAnchor = firstOriginalLabel(input.actionableLabels, MAIN_SHELL_LABELS);

  if (isLegacyCodex) {
    if (!anchor || (!automation && !projectSection)) return null;
    return {
      layout: "legacy-codex",
      anchorLabel: anchor,
      sectionLabel: projectSection,
    };
  }

  if (chatGpt26721WorkFingerprint) {
    return {
      layout: "modern-chatgpt-26.721-work",
      anchorLabel: firstOriginalLabel(input.actionableLabels, PLUGIN_LABELS)!,
      sectionLabel: projectSection,
    };
  }

  if (chatGpt26721Fingerprint) {
    return {
      layout: "modern-chatgpt-26.721",
      anchorLabel: firstOriginalLabel(input.actionableLabels, PLUGIN_LABELS)!,
      sectionLabel: projectSection,
    };
  }

  const registeredChatGpt26721 = input.clientIdentity === "chatgpt-26.721";
  const registeredChatGpt26901 =
    input.clientIdentity === "chatgpt-26.901.1978" ||
    input.clientIdentity === "chatgpt-26.901.5280" ||
    input.clientIdentity === "chatgpt-26.901.6511";
  const registeredChatGpt261007 = input.clientIdentity === "chatgpt-26.1007.9446";
  // 26.1007 uses the compact sidebar: the enhanced entry belongs directly
  // below New chat. Keep this identity-gated so historical builds retain
  // their reviewed placement rules.
  const newChatAnchor = firstOriginalLabel(input.actionableLabels, ["\u65b0\u5bf9\u8bdd", "\u65b0\u804a\u5929", "new chat"]);
  if (registeredChatGpt261007 && newChatAnchor) {
    return {
      layout: "modern-chatgpt-26.1007",
      anchorLabel: newChatAnchor,
      sectionLabel: projectSection,
    };
  }
  // Keep the historical 26.721 gate unchanged and add the current reviewed
  // fingerprint as a separate identity. A visible Plugins anchor alone never
  // grants compatibility to an unregistered build.
  if ((registeredChatGpt26721 || registeredChatGpt26901) && pluginAnchor) {
    return {
      layout: workMarker
        || newTaskMarker
        ? "modern-chatgpt-26.721-work"
        : "modern-chatgpt-26.721",
      anchorLabel: pluginAnchor,
      sectionLabel: projectSection,
    };
  }

  const section = workSection ?? projectSection;
  if (!anchor || !mainShellAnchor || (!section && !workMarker)) return null;
  return {
    layout: isWorkMode ? "modern-chatgpt-work" : "modern-chatgpt",
    anchorLabel: anchor,
    sectionLabel: section,
  };
}
