import {ipcRenderer} from "electron";
import {ModelRouteBanner} from "./model-route-banner";
import type {ComposerInteractionDomBinding} from "../official-client-runtime-fingerprints";
import type {OfficialChannelPanelInteractionFingerprint} from "../official-client-runtime-fingerprints";
import {CHANNEL_PANEL_ACTION,CHANNEL_PANEL_STATE,CHANNEL_PANEL_READY,CHANNEL_PANEL_CONTEXT,CACHE_HIT_READY,CACHE_HIT_STATE,type CacheHitView,type ChannelPanelView} from "../channel-panel-contract";
import {ChannelFloatingPanel,CacheHitFloatingPanel} from "./channel-floating-panel";
import {COMPOSER_INTERACTION_SELECTOR,installComposerInteractionHook,readComposerPresentationKey} from "./composer-interaction-hook";

let started = false;
async function invokeWithTimeout<T>(channel: string, timeoutMs = 1_500): Promise<T | undefined> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      ipcRenderer.invoke(channel) as Promise<T>,
      new Promise<undefined>((resolve) => {
        timer = setTimeout(() => resolve(undefined), timeoutMs);
      }),
    ]);
  } catch {
    return undefined;
  } finally {
    if (timer !== undefined) clearTimeout(timer);
  }
}
export async function startChannelPanelBridge(): Promise<void> {
  if (started) return; started = true;
  // Version selection lives in main. Legacy/unknown versions keep a local,
  // best-effort fallback; absence of certification never blocks the app.
  const binding:ComposerInteractionDomBinding|undefined=await invokeWithTimeout<ComposerInteractionDomBinding>("codexpp:composer-interaction-binding") ?? undefined;
  const panelBinding:OfficialChannelPanelInteractionFingerprint|undefined=await invokeWithTimeout<OfficialChannelPanelInteractionFingerprint>("codexpp:channel-panel-interaction-binding") ?? undefined;
  const stateChannel=panelBinding?.stateChannel??CHANNEL_PANEL_STATE;
  const actionChannel=panelBinding?.actionChannel??CHANNEL_PANEL_ACTION;
  const readyChannel=panelBinding?.readyChannel??CHANNEL_PANEL_READY;
  const contextChannel=panelBinding?.contextChannel??CHANNEL_PANEL_CONTEXT;
  const editorSelector=binding?.editorSelector??COMPOSER_INTERACTION_SELECTOR;
  const threadAttribute=binding?.threadIdAttribute??"data-app-action-sidebar-thread-id";
  const selectedAttribute=binding?.selectedAttribute??"data-app-action-sidebar-thread-selected";
  const identityAttributes=[selectedAttribute,threadAttribute,...(binding?.resolvedThreadIdAttribute?[binding.resolvedThreadIdAttribute]:[])];
  const relevantSelector=`[${threadAttribute}],${editorSelector}`;
  const panel = new ChannelFloatingPanel(document, action => ipcRenderer.send(actionChannel, action), panelBinding?.selectionHitTarget === "card");
  const cachePanel = new CacheHitFloatingPanel(document,panel.root);
  const routeBanner = new ModelRouteBanner(document);
  const emptyCacheView=():CacheHitView=>({source:"",model:"",inputTokens:null,cachedTokens:null,cacheWriteTokens:null,outputTokens:null,rate:null,updatedAt:null});
  let cacheView=emptyCacheView();
  const presentCache=()=>{if(document.querySelector(editorSelector))cachePanel.update(cacheView);else cachePanel.suspend();};
  const cacheState=(_event:unknown,view:CacheHitView)=>{cacheView=view;presentCache();};
  ipcRenderer.on(CACHE_HIT_STATE,cacheState);
  let latest:ChannelPanelView|undefined;
  let visibilityTrace="";
  const trace=(reason:string)=>{
    const detail={reason,hidden:panel.root.hidden,connected:panel.root.isConnected,editorPresent:Boolean(document.querySelector(editorSelector)),sessionId:latest?.Session??null};
    const signature=JSON.stringify(detail);if(signature===visibilityTrace)return;visibilityTrace=signature;
    ipcRenderer.send("codexpp:preload-log","info",`[channel-panel] visibility ${signature}`);
  };
  // The team project handle occupies the first right-side slot. Keep routing
  // state and actions alive, but do not render the session-channel handle.
  const present=(view:ChannelPanelView)=>{panel.update(view);panel.root.hidden=true;trace(view.Visible?"state-visible":"state-disabled");};
  const suspend=(reason:string)=>{panel.suspend();trace(reason);};
  const state = (_event: unknown, view: ChannelPanelView) => {latest=view;if(document.querySelector(editorSelector))present(view);else suspend("composer-not-ready");};
  ipcRenderer.on(stateChannel, state);
  let context = "";
  const sync = (inputClick=false) => {
    const routeKey = readComposerPresentationKey(document,binding);
    routeBanner.present(document.querySelector(editorSelector) && routeKey.startsWith("local:") ? routeKey.slice(6) : "");
    presentCache();
    if(!document.querySelector(editorSelector)){suspend("composer-not-ready");return;}
    const key = readComposerPresentationKey(document,binding);
    if (!key) return;
    if(key===context&&latest)present(latest);
    if (key === context&&!inputClick) return;
    if(key!==context){
      // Main can finish thread/read before the selected row/composer mounts.
      // Keep its matching result; discarding it here strands the handle until
      // another response, even though the account and session are already known.
      const matches=latest&&(key.startsWith("local:")?latest.Session===key.slice(6):latest.Session===null);
      if(matches)present(latest!);else{latest=undefined;suspend("awaiting-session-state");}
    }
    context = key;
    ipcRenderer.send(contextChannel, {threadId:key.startsWith("local:")?key.slice(6):null,inputClick});
  };
  // A narrow observer detects actual selected-thread changes, not message text
  // or streamed tokens. It publishes only when the exact presentation key changes.
  let queued = false;
  const schedule = () => { if (queued) return; queued = true; queueMicrotask(() => { queued = false; sync(); }); };
  const maxDiscoveryElements = 48;
  const hasRelevantDescendant = (node: Element): boolean => {
    if (node.matches(relevantSelector)) return true;
    // The observer also sees the large virtualized message subtree. Never run
    // an unbounded querySelector over that subtree just to discover a newly
    // mounted editor/sidebar row; the real controls are shallow and small.
    const walker = document.createTreeWalker(node, NodeFilter.SHOW_ELEMENT);
    let inspected = 0;
    while (walker.nextNode() && inspected < maxDiscoveryElements) {
      inspected += 1;
      if ((walker.currentNode as Element).matches(relevantSelector)) return true;
    }
    return false;
  };
  const observer = new MutationObserver(records => {
    if (!panel.root.isConnected || !cachePanel.root.isConnected || records.some(r => r.type === "attributes"
      ? identityAttributes.includes(r.attributeName??"")||r.target instanceof Element&&(r.target.matches(editorSelector)||r.target.matches(".ProseMirror,[data-codex-composer] textarea,[data-codex-composer] [contenteditable]"))
      : [...Array.from(r.addedNodes),...Array.from(r.removedNodes)].some(n => n instanceof Element && (n===panel.root || n===cachePanel.root || hasRelevantDescendant(n))))) schedule();
  });
  // Observe the stable document element: the official router may replace its
  // body/composer. A detached panel/observer must not strand the right handle.
  observer.observe(document.documentElement,{childList:true,subtree:true,attributes:true,attributeFilter:[...identityAttributes,"contenteditable"]});
  const stopInteraction = installComposerInteractionHook(document,()=>sync(),()=>readComposerPresentationKey(document,binding),editorSelector,()=>sync(true));
  const sourceChanged=()=>{routeBanner.reset();latest=undefined;panel.hide();cacheView=emptyCacheView();presentCache();ipcRenderer.send(CACHE_HIT_READY);trace("source-changed");context="";schedule();};
  const resume=()=>{if(document.visibilityState!=="hidden"){schedule();ipcRenderer.send(readyChannel);ipcRenderer.send(CACHE_HIT_READY);}};
  window.addEventListener("focus",resume);document.addEventListener("visibilitychange",resume);
  ipcRenderer.on("codexpp:session-sidebar-visibility-changed",sourceChanged);
  ipcRenderer.send(readyChannel);ipcRenderer.send(CACHE_HIT_READY); sync();
  window.addEventListener("unload", () => routeBanner.dispose(), {once:true});
  // beforeunload is only a request to leave: the official app can cancel it.
  // Disposing there strands the still-live document with no panel or listeners.
  // Release resources only when this document actually unloads.
  window.addEventListener("unload", () => { observer.disconnect(); stopInteraction();window.removeEventListener("focus",resume);document.removeEventListener("visibilitychange",resume); ipcRenderer.removeListener(stateChannel,state);ipcRenderer.removeListener(CACHE_HIT_STATE,cacheState);ipcRenderer.removeListener("codexpp:session-sidebar-visibility-changed",sourceChanged); cachePanel.dispose();panel.dispose(); }, {once:true});
}
