import type { ChannelPanelAction, ChannelPanelView, CacheHitView } from "../channel-panel-contract";

export function formatCacheHitRate(rate: number | null): string {
  return rate === null || !Number.isFinite(rate) || rate < 0 || rate > 1 ? "无"
    : `${Number((rate * 100).toFixed(1))}%`;
}

/** Presentation state belongs to a visit, never to a server refresh/revision. */
export class FloatingPanelPresentation {
  private key: string | null = null;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private defaultCollapsed=false;
  private manuallyOpened=false;
  expanded = false;
  constructor(private readonly changed: (expanded: boolean) => void) {}
  enter(key: string, defaultCollapsed=false): void {
    if (this.key === key) {
      if(defaultCollapsed&&!this.defaultCollapsed&&!this.manuallyOpened)this.set(false);
      this.defaultCollapsed=defaultCollapsed;
      return;
    }
    this.key = key;
    this.defaultCollapsed=defaultCollapsed;this.manuallyOpened=false;
    if(defaultCollapsed){this.set(false);return;}
    this.set(true);
    this.timer = setTimeout(() => { this.timer = undefined; this.set(false); }, 3000);
  }
  toggle(): void { this.manuallyOpened=!this.expanded;this.set(!this.expanded); }
  expand(): void { this.manuallyOpened=true;this.set(true); }
  collapse(): void { this.set(false); }
  private set(expanded: boolean): void {
    clearTimeout(this.timer); this.timer = undefined;
    this.expanded = expanded; this.changed(expanded);
  }
  reset(): void { this.key = null; this.set(false); }
  dispose(): void { clearTimeout(this.timer); }
}

function safeRichText(doc: Document, parent: HTMLElement, html: string | null): void {
  if (!html) return;
  const template = doc.createElement("template"); template.innerHTML = html;
  const allowed = new Set(["P", "BR", "STRONG", "B", "EM", "I", "UL", "OL", "LI", "SPAN", "MARK"]);
  const copy = (node: Node, into: Node): void => {
    if (node.nodeType === 3) { into.appendChild(doc.createTextNode(node.textContent ?? "")); return; }
    if (node.nodeType !== 1) return;
    const el = node as Element;
    if (["SCRIPT", "STYLE", "IFRAME", "OBJECT", "SVG", "IMG"].includes(el.tagName)) return;
    const next = allowed.has(el.tagName) ? doc.createElement(el.tagName.toLowerCase()) : doc.createDocumentFragment();
    for (const child of Array.from(node.childNodes)) copy(child, next);
    into.appendChild(next);
  };
  for (const child of Array.from(template.content.childNodes)) copy(child, parent);
}

export class ChannelFloatingPanel {
  readonly root: HTMLElement;
  private readonly card: HTMLElement;
  private readonly handle: HTMLButtonElement;
  private readonly content: HTMLElement;
  private readonly level: HTMLElement;
  private readonly usageButton: HTMLButtonElement;
  private readonly presentation: FloatingPanelPresentation;
  private view: ChannelPanelView | null = null;
  private selected: string | null = null;
  private signature = "";
  private helpKey: string | null = null;
  constructor(private readonly doc: Document, private readonly action: (action: ChannelPanelAction) => void, private readonly selectWholeCard = false) {
    doc.getElementById("codexpp-channel-floating-panel-v1")?.remove();
    this.root = doc.createElement("aside");
    this.root.id = "codexpp-channel-floating-panel-v1";
    this.root.dataset.codexppChannelPanel = "true";
    this.root.hidden = true;
    const style = doc.createElement("style");
    style.textContent = `
      #codexpp-channel-floating-panel-v1{position:fixed;right:0;top:90px;width:min(170px,calc(100vw - 36px));z-index:2147483000;color:#172033;font:13px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif;transform:translateX(100%);transition:transform 260ms cubic-bezier(.22,.7,.2,1);isolation:isolate}
      #codexpp-channel-floating-panel-v1[hidden]{display:none!important}
      #codexpp-channel-floating-panel-v1[data-expanded=true]{transform:translateX(0)}
      #codexpp-channel-floating-panel-v1 *{box-sizing:border-box}
      #codexpp-channel-floating-panel-v1 .cf-card{background:#fff;border:1px solid #d6dce5;border-radius:14px;box-shadow:0 12px 40px #0002;max-height:calc(100vh - 110px);overflow:auto;overscroll-behavior:contain}
      #codexpp-channel-floating-panel-v1 header{position:sticky;top:0;background:inherit;padding:12px 10px 8px;display:grid;grid-template-columns:1fr 24px;align-items:center;border-bottom:1px solid #edf0f4;z-index:1}
      #codexpp-channel-floating-panel-v1 header .cf-muted{grid-column:1;grid-row:2;margin:2px 0 0}
      #codexpp-channel-floating-panel-v1 strong{font-size:14px;font-weight:650}
      #codexpp-channel-floating-panel-v1 button{font:inherit;cursor:pointer}
      #codexpp-channel-floating-panel-v1 .cf-collapse{background:transparent;border:0;color:#667085;border-radius:6px;padding:3px 7px;font-size:18px}
      #codexpp-channel-floating-panel-v1 .cf-handle{position:absolute;left:-54px;top:35%;width:54px;padding:14px 5px;writing-mode:vertical-rl;letter-spacing:3px;background:#172033;color:#fff;border:1px solid #172033;border-right:0;border-radius:9px 0 0 9px;box-shadow:-4px 3px 12px #0002;font-size:12px}
      #codexpp-channel-floating-panel-v1 .cf-handle:hover{background:#334b70}
      #codexpp-channel-floating-panel-v1 .cf-body{padding:8px 10px}
      #codexpp-channel-floating-panel-v1 footer{display:flex;justify-content:flex-end;padding:0 7px 5px}
      #codexpp-channel-floating-panel-v1 .cf-details{grid-column:2;grid-row:1;border:0;border-radius:5px;background:transparent;color:inherit;width:24px;height:24px;padding:3px}
      #codexpp-channel-floating-panel-v1 .cf-details svg{display:block;width:18px;height:18px}
      #codexpp-channel-floating-panel-v1 .cf-status{font-weight:600;margin-bottom:7px}
      #codexpp-channel-floating-panel-v1 .cf-muted{color:#667085;font-size:12px;margin:5px 0;white-space:pre-line}
      #codexpp-channel-floating-panel-v1 .cf-error{color:#a44819;font-size:12px;margin:10px 0}
      #codexpp-channel-floating-panel-v1 .cf-option{display:block;border:1px solid #c4cfde;background:#edf1f7;border-radius:9px;padding:10px;margin-top:9px;cursor:pointer}
      #codexpp-channel-floating-panel-v1 .cf-option[data-selected=true]{border-color:#16a34a;background:#dcfce7;box-shadow:0 0 0 1px #16a34a}
      #codexpp-channel-floating-panel-v1 .cf-option[data-disabled=true]{opacity:.5;cursor:not-allowed}
      #codexpp-channel-floating-panel-v1 .cf-quota-dialog{border:1px solid #cbd5e1;border-radius:12px;padding:20px;max-width:320px;background:#fff;color:#172033;font:14px/1.6 system-ui}
      #codexpp-channel-floating-panel-v1 .cf-quota-dialog::backdrop{background:#0004}
      #codexpp-channel-floating-panel-v1 .cf-option[data-entering=true]{position:relative;overflow:hidden;padding-bottom:17px}
      #codexpp-channel-floating-panel-v1 .cf-progress{position:absolute;left:0;right:0;bottom:0;height:3px;background:#e0e8f4}
      #codexpp-channel-floating-panel-v1 .cf-progress::after{content:"";display:block;width:40%;height:100%;background:#6385b8;animation:cf-entering 1.2s ease-in-out infinite}
      @keyframes cf-entering{from{transform:translateX(-100%)}to{transform:translateX(350%)}}
      #codexpp-channel-floating-panel-v1 .cf-option input{margin-right:7px;accent-color:#475569}
      #codexpp-channel-floating-panel-v1 .cf-submit{width:100%;margin-top:14px;padding:9px;border:0;border-radius:8px;background:#172033;color:#fff}
      #codexpp-channel-floating-panel-v1 button:disabled{opacity:.45;cursor:default}
      #codexpp-channel-floating-panel-v1 .cf-notice{font-size:12px;margin-top:12px;overflow-wrap:anywhere}
      #codexpp-channel-floating-panel-v1 .cf-row{display:flex;align-items:center;justify-content:space-between;gap:6px;margin:9px 0}
      #codexpp-channel-floating-panel-v1 .cf-help{flex-shrink:0;border:1px solid #c5cdd9;border-radius:50%;background:transparent;color:inherit;width:20px;height:20px;padding:0;font-size:12px;line-height:18px}
      #codexpp-channel-floating-panel-v1 .cf-option{display:grid;grid-template-columns:1fr 20px;align-items:center;gap:5px;padding:8px}
      #codexpp-channel-floating-panel-v1 .cf-option label{white-space:nowrap}
      #codexpp-channel-floating-panel-v1 .cf-congestion{grid-column:1 / -1;grid-row:2;display:flex;align-items:center;justify-content:flex-end;gap:6px;color:#667085;font-size:12px;white-space:nowrap}
      #codexpp-channel-floating-panel-v1 .cf-signal{display:inline-flex;align-items:flex-end;gap:2px;height:15px;color:#339568}
      #codexpp-channel-floating-panel-v1 .cf-signal[data-load=busy]{color:#166534}
      #codexpp-channel-floating-panel-v1 .cf-signal[data-load=full]{color:#991b1b}
      #codexpp-channel-floating-panel-v1 .cf-signal i{display:block;width:3px;height:calc(3px + var(--bar)*3px);border-radius:1px;background:#b9c1cd55}
      #codexpp-channel-floating-panel-v1 .cf-signal i[data-active=true]{background:currentColor;animation:cf-signal-pulse 1.8s ease-in-out infinite;animation-delay:calc(var(--bar)*120ms)}
      @keyframes cf-signal-pulse{0%,100%{opacity:1}50%{opacity:.45}}
      #codexpp-channel-floating-panel-v1 img{max-width:100%;border-radius:7px}
      @media(prefers-color-scheme:dark){#codexpp-channel-floating-panel-v1{color:#e5e7eb}#codexpp-channel-floating-panel-v1 .cf-card{background:#24262b;border-color:#424650;color:#e5e7eb}#codexpp-channel-floating-panel-v1 .cf-handle{background:#e5e7eb;border-color:#e5e7eb;color:#172033}#codexpp-channel-floating-panel-v1 .cf-handle:hover{background:#fff}#codexpp-channel-floating-panel-v1 .cf-option{background:#343d4b;border-color:#657080}#codexpp-channel-floating-panel-v1 .cf-option[data-selected=true]{background:#304867;border-color:#93bbef}#codexpp-channel-floating-panel-v1 .cf-muted,#codexpp-channel-floating-panel-v1 .cf-congestion{color:#aeb6c4}}
      @media(prefers-reduced-motion:reduce){#codexpp-channel-floating-panel-v1{transition:none}#codexpp-channel-floating-panel-v1 .cf-progress::after{animation:none;width:100%}#codexpp-channel-floating-panel-v1 .cf-signal i{animation:none}}
      @media(max-height:500px){#codexpp-channel-floating-panel-v1{top:45px}#codexpp-channel-floating-panel-v1 .cf-card{max-height:calc(100vh - 60px)}}
    `;
    this.handle = doc.createElement("button"); this.handle.type = "button"; this.handle.className = "cf-handle"; this.handle.textContent = "会话通道";
    this.handle.setAttribute("aria-label", "展开会话通道"); this.handle.setAttribute("aria-controls", "codexpp-channel-floating-card");
    this.card = doc.createElement("section"); this.card.id = "codexpp-channel-floating-card"; this.card.className = "cf-card"; this.card.setAttribute("role", "dialog"); this.card.setAttribute("aria-label", "会话通道");
    const header = doc.createElement("header"); const title = doc.createElement("strong"); title.textContent = "会话通道";
    this.level=doc.createElement("span");this.level.className="cf-muted";
    const collapse = doc.createElement("button"); collapse.type = "button"; collapse.className = "cf-collapse"; collapse.textContent = "›"; collapse.setAttribute("aria-label", "收起会话通道");
    this.content = doc.createElement("div"); this.content.className = "cf-body";
    this.usageButton=doc.createElement("button");this.usageButton.type="button";this.usageButton.className="cf-details";this.usageButton.title="通道使用详情";this.usageButton.setAttribute("aria-label","查看当前账号 VIP 通道使用详情");
    const footer=doc.createElement("footer");footer.append(collapse);
    header.append(title, this.level, this.usageButton); this.card.append(header, this.content,footer); this.root.append(style, this.handle, this.card); doc.body.append(this.root);
    this.presentation = new FloatingPanelPresentation(expanded => {
      this.root.dataset.expanded = String(expanded);
      this.handle.setAttribute("aria-expanded", String(expanded));
      this.handle.setAttribute("aria-label", expanded ? "收起会话通道" : "展开会话通道");
      this.card.inert = !expanded; this.card.setAttribute("aria-hidden", String(!expanded));
      if (!expanded && this.card.contains(doc.activeElement)) this.handle.focus({preventScroll:true});
    });
    this.handle.onclick = () => this.presentation.toggle(); collapse.onclick = () => this.presentation.collapse();
    this.root.onkeydown = event => { if (event.key === "Escape") { event.stopPropagation(); this.presentation.collapse(); } };
  }
  update(view: ChannelPanelView): void {
    if (!view.Visible) { this.hide(); this.view = view; return; }
    if(!this.root.isConnected)this.doc.body.append(this.root);
    const changedSession = this.view?.Session !== view.Session;
    const newError=this.view?.Error!==view.Error;
    if(changedSession){this.helpKey=null;this.closeQuotaMessage();}
    this.view = view;
    this.level.textContent=view.Level;
    this.root.hidden = false;
    this.root.dataset.sessionId = view.Session ?? "";
    this.root.dataset.intent = String(view.Intent);
    // Sending a draft assigns a session ID; that is not a request to open the
    // panel. Keep the right-hand handle until the user explicitly expands it.
    this.presentation.enter(view.Session ?? "draft",true);
    const signature = JSON.stringify(view);
    if (signature === this.signature) return;
    this.signature = signature;
    this.selected = view.Selected;
    this.content.replaceChildren();
    const details = new Map<string,{title:string;text?:string;html?:string|null;image?:string|null}>();
    const current=this.doc.createElement("div");current.className="cf-status";current.textContent="当前会话";this.content.append(current);
    this.usageButton.onclick=()=>{this.helpKey=this.helpKey?null:"vip-usage";this.presentation.expand();renderHelp();};
    if(view.FallbackMessage){const message=this.doc.createElement("div");message.className="cf-error";message.textContent=view.FallbackMessage;this.content.append(message);}
    if(view.Error){const error=this.doc.createElement("div");error.className="cf-error";error.textContent=view.Error;this.content.append(error);}
    if(newError&&/^VIP[12]通道额度已满/.test(view.Error))this.showQuotaMessage(view.Error);
    const availableChannels=view.Channels.filter(channel=>channel.Visible);
    const group=this.doc.createElement("div");group.setAttribute("role","radiogroup");group.setAttribute("aria-label","选择会话通道");this.content.append(group);
    for (const channel of availableChannels) {
      const option = this.doc.createElement("div"); option.className = "cf-option";
      option.dataset.disabled=String(!channel.Selectable);
      const entering=view.PendingChannel===channel.Id;
      option.dataset.selected=String(channel.Selected);option.dataset.entering=String(entering);
      const label = this.doc.createElement("label");
      const radio = this.doc.createElement("input"); radio.type = "radio"; radio.name = "codexpp-routing-channel"; radio.value = channel.Id;
      radio.checked = this.selected === channel.Id; radio.disabled = !channel.QuotaFull&&(!channel.Selectable || view.Busy || !view.CanChoose);
      radio.setAttribute("aria-disabled",String(!channel.Selectable||view.Busy||!view.CanChoose));
      option.addEventListener("click",event=>{
        if(!channel.QuotaFull)return;
        event.preventDefault();event.stopPropagation();
        this.showQuotaMessage(`${channel.Name}通道额度已满，请选择普通通道。`);
      },true);
      radio.onchange = () => {
        if(!this.view||this.view.Intent!==view.Intent||this.view.Session!==view.Session||!channel.Selectable||view.Busy||!view.CanChoose)return;
        this.selected = channel.Id;
        this.action({intent:view.Intent,sessionId:view.Session,action:view.DraftSelection?"prefer":"choose",channel:channel.Id});
      };
      if (this.selectWholeCard) option.addEventListener("click", event => {
        // Keep native label/keyboard activation and all existing selection guards.
        // A forwarded radio click bubbles here again; never forward it twice.
        if (!label.contains(event.target as Node)) radio.click();
      });
      label.append(radio);
      label.append(this.doc.createTextNode(channel.Name));
      const congestion=this.doc.createElement("span");congestion.className="cf-congestion";
      const signal=this.doc.createElement("span");signal.className="cf-signal";signal.setAttribute("aria-hidden","true");
      const utilization=channel.Utilization;signal.dataset.load=utilization<.2?"full":utilization<.5?"busy":"free";
      const bars=utilization<0?0:Math.max(1,Math.ceil(Math.min(1,utilization)*4));
      for(let index=1;index<=4;index++){const bar=this.doc.createElement("i");bar.style.setProperty("--bar",String(index));bar.dataset.active=String(index<=bars);signal.append(bar);}
      congestion.setAttribute("aria-label",`${channel.Name}拥挤度 ${channel.Congestion}`);
      congestion.append(signal,this.doc.createTextNode(entering?"进入中…":channel.Congestion));
      option.title=[channel.Count,channel.Capacity,channel.Reason].filter(Boolean).join("\n");
      option.append(label,congestion);group.append(option);
      if(entering){const progress=this.doc.createElement("div");progress.className="cf-progress";progress.setAttribute("role","progressbar");progress.setAttribute("aria-label",`正在进入${channel.Name}`);option.append(progress);}
    }
    const overview=this.doc.createElement("div");overview.append(...Array.from(this.content.childNodes));
    const detailBody=this.doc.createElement("div");this.content.append(overview,detailBody);
    const renderHelp=()=>{
      const detail=this.helpKey?details.get(this.helpKey):null;
      const usageOpen=this.helpKey==="vip-usage";
      const showingDetail=Boolean(detail)||usageOpen;
      this.usageButton.title=showingDetail?"返回":"通道使用详情";
      this.usageButton.setAttribute("aria-label",showingDetail?"返回会话通道":"查看当前账号 VIP 通道使用详情");
      this.usageButton.innerHTML=showingDetail
        ?'<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m10 5-7 7 7 7M3 12h18"/></svg>'
        :'<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="2"/><circle cx="12" cy="12" r="2"/><circle cx="19" cy="12" r="2"/></svg>';
      overview.hidden=Boolean(detail)||usageOpen;detailBody.hidden=!detail&&!usageOpen;detailBody.replaceChildren();
      if(!detail&&!usageOpen)return;
      if(usageOpen){
        const title=this.doc.createElement("div");title.className="cf-status";title.textContent="会话额度";detailBody.append(title);
        if(view.Budget&&!view.ExistingSelection&&!view.DraftSelection){const budget=this.doc.createElement("p");budget.className="cf-muted";budget.textContent=[view.Budget,view.NextSlot].filter(Boolean).join("\n");detailBody.append(budget);}
        if(!view.UsageKnown||view.VIPUsage.length===0){const empty=this.doc.createElement("p");empty.className="cf-muted";empty.textContent=view.UsageKnown?"当前没有 VIP 会话额度":"会话额度暂不可用";detailBody.append(empty);}
        for(const channel of view.VIPUsage){
          const section=this.doc.createElement("section"),heading=this.doc.createElement("div");heading.className="cf-row";heading.textContent=`${channel.Name}  ${channel.Quota}${channel.Full?" · 已占满":""}`;section.append(heading);
          for(const session of channel.Sessions){
            const row=this.doc.createElement("div");row.className="cf-muted";
            const seconds=Math.max(0,Math.floor((Date.now()-Date.parse(session.BoundAt))/1000));
            const duration=seconds<60?`${seconds} 秒`:seconds<3600?`${Math.floor(seconds/60)} 分钟`:`${Math.floor(seconds/3600)} 小时 ${Math.floor(seconds%3600/60)} 分钟`;
            row.textContent=`${session.Name}\n已使用 ${duration}`;section.append(row);
          }
          if(channel.Sessions.length===0){const empty=this.doc.createElement("div");empty.className="cf-muted";empty.textContent="暂无占用会话";section.append(empty);}
          detailBody.append(section);
        }
        if(view.NoticeHtml)safeRichText(this.doc,detailBody,view.NoticeHtml);
        return;
      }
      if(!detail)return;
      const title=this.doc.createElement("div");title.className="cf-status";title.textContent=detail.title;
      const body=this.doc.createElement("div");body.className="cf-muted";body.textContent=detail.text??"";safeRichText(this.doc,body,detail.html??null);detailBody.append(title,body);
      if(detail.image&&detail.image.length<400_000&&/^[A-Za-z0-9+/]+=*$/.test(detail.image)){const img=this.doc.createElement("img");img.alt=detail.title;img.src=`data:image/png;base64,${detail.image}`;detailBody.append(img);}
    };renderHelp();
  }
  private showQuotaMessage(text:string):void {
    if(this.root.querySelector('.cf-quota-dialog'))return;
    const popup=this.doc.createElement("dialog");popup.className="cf-quota-dialog";
    popup.setAttribute("aria-label","会话额度已满");
    const message=this.doc.createElement("p");message.textContent=text;
    const close=this.doc.createElement("button");close.type="button";close.textContent="知道了";close.onclick=()=>popup.close();
    popup.addEventListener("close",()=>popup.remove(),{once:true});popup.append(message,close);this.root.append(popup);popup.showModal();
  }
  private closeQuotaMessage(): void { const popup=this.root.querySelector<HTMLDialogElement>('.cf-quota-dialog');popup?.close();popup?.remove(); }
  dispose(): void { this.closeQuotaMessage();this.presentation.dispose(); this.root.remove(); }
  hide(): void { this.closeQuotaMessage();this.root.hidden=true;this.presentation.reset(); }
  suspend(): void { this.closeQuotaMessage();this.root.hidden=true; }
}

/** Independent of VIP/channel eligibility. No scroll hooks, timers or message DOM reads. */
export class CacheHitFloatingPanel {
  readonly root: HTMLElement;
  private readonly presentation: FloatingPanelPresentation;
  private readonly fields: Record<string, HTMLElement> = {};
  private readonly handle: HTMLButtonElement;
  private readonly resize: ResizeObserver;
  private readonly channelStateObserver: MutationObserver;
  private frame = 0;
  private signature = "";
  private readonly layout: () => void;
  constructor(private readonly doc: Document, channelRoot: HTMLElement) {
    const id="codexpp-cache-hit-floating-panel-v1";
    doc.getElementById(id)?.remove();
    this.root=doc.createElement("aside");this.root.id=id;this.root.hidden=true;
    const style=doc.createElement("style");
    style.textContent=`
      #${id}{position:fixed;right:0;top:240px;width:min(220px,calc(100vw - 66px));z-index:2147483001;transform:translateX(100%);transition:transform 180ms ease;color:#172033;font:12px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;isolation:isolate}
      #${id}[hidden]{display:none!important}#${id}[data-expanded=true]{transform:translateX(0)}#${id} *{box-sizing:border-box}
      #${id} button{font:inherit;cursor:pointer}#${id} .ch-handle{position:absolute;left:-54px;top:0;width:54px;min-height:66px;padding:9px 3px;border:1px solid #172033;border-right:0;border-radius:9px 0 0 9px;background:#172033;color:white;box-shadow:-4px 3px 12px #0002;display:grid;gap:2px;text-align:center}
      #${id} .ch-handle:hover{background:#334b70}#${id} .ch-rate{font-variant-numeric:tabular-nums;font-weight:650}
      #${id} .ch-card{background:#fff;border:1px solid #d6dce5;border-radius:12px;box-shadow:0 12px 40px #0002;padding:12px;max-height:calc(100vh - var(--cache-top,240px) - 12px);overflow:auto;overscroll-behavior:contain}
      #${id} header{display:flex;justify-content:space-between;align-items:center;gap:8px}#${id} header strong{font-size:14px}#${id} .ch-close{border:0;border-radius:5px;background:transparent;color:inherit;font-size:18px}
      #${id} dl{margin:10px 0;display:grid;grid-template-columns:auto 1fr;gap:5px 8px}#${id} dt{color:#667085}#${id} dd{margin:0;text-align:right;overflow-wrap:anywhere}#${id} p{margin:8px 0 0;color:#667085;font-size:11px}
      @media(prefers-color-scheme:dark){#${id}{color:#e5e7eb}#${id} .ch-card{background:#24262b;border-color:#424650}#${id} .ch-handle{background:#e5e7eb;border-color:#e5e7eb;color:#172033}#${id} dt,#${id} p{color:#aeb6c4}}
      @media(prefers-reduced-motion:reduce){#${id}{transition:none}}
    `;
    this.handle=doc.createElement("button");this.handle.type="button";this.handle.className="ch-handle";
    const label=doc.createElement("span");label.textContent="缓存";
    this.fields.rate=doc.createElement("span");this.fields.rate.className="ch-rate";this.fields.rate.textContent="无";
    this.handle.append(label,this.fields.rate);
    const card=doc.createElement("section");card.id=`${id}-card`;card.className="ch-card";card.setAttribute("role","dialog");card.setAttribute("aria-label","最近请求 Token 用量");
    this.handle.setAttribute("aria-controls",card.id);
    const header=doc.createElement("header"),title=doc.createElement("strong"),close=doc.createElement("button");
    title.textContent="Token 用量";close.type="button";close.className="ch-close";close.textContent="×";close.setAttribute("aria-label","收起缓存命中率");header.append(title,close);
    const list=doc.createElement("dl");
    for(const [key,label] of [["total","总用量"],["detailRate","缓存命中"],["fresh","未缓存输入"],["cached","缓存读取"],["written","缓存写入"],["output","输出"],["source","渠道"],["model","模型"],["time","更新时间"]]){
      const term=doc.createElement("dt"),value=doc.createElement("dd");term.textContent=label;value.textContent="无";value.dataset.cacheField=key;this.fields[key]=value;list.append(term,value);
    }
    const note=doc.createElement("p");note.textContent="当前渠道最近一次请求，非累计。命中率＝缓存读取÷全部输入；未缓存输入不含缓存读取及已报告的缓存写入。缺失数据为“无”。";
    card.append(header,list,note);this.root.append(style,this.handle,card);doc.body.append(this.root);
    this.presentation=new FloatingPanelPresentation(expanded=>{
      const value=String(expanded);
      if(this.root.dataset.expanded!==value)this.root.dataset.expanded=value;
      this.handle.setAttribute("aria-expanded",value);card.inert=!expanded;card.setAttribute("aria-hidden",String(!expanded));
      if(!expanded&&card.contains(doc.activeElement))this.handle.focus({preventScroll:true});
    });
    this.handle.onclick=()=>this.presentation.toggle();close.onclick=()=>this.presentation.collapse();
    this.root.onkeydown=event=>{if(event.key==="Escape"){event.stopPropagation();this.presentation.collapse();}};
    const channelHandle=channelRoot.querySelector<HTMLElement>(".cf-handle");
    this.layout=()=>{
      if(this.frame)return;
      this.frame=doc.defaultView!.requestAnimationFrame(()=>{
        this.frame=0;
        const bottom=!channelRoot.hidden&&channelHandle?.isConnected?channelHandle.getBoundingClientRect().bottom:0;
        const top=Math.max(12,Math.min(Math.max(240,bottom+12),doc.defaultView!.innerHeight-90));
        if(this.root.style.top!==`${top}px`){this.root.style.top=`${top}px`;this.root.style.setProperty("--cache-top",`${top}px`);}
      });
    };
    this.resize=new ResizeObserver(this.layout);this.resize.observe(channelRoot);
    // CSS transforms do not trigger ResizeObserver. Recompute the cache card's
    // top edge when the channel panel changes between its fixed-rail states so
    // the two handles never overlap after an expand/collapse action.
    this.channelStateObserver=new MutationObserver(this.layout);
    this.channelStateObserver.observe(channelRoot,{attributes:true,attributeFilter:["data-expanded","hidden"]});
    doc.defaultView!.addEventListener("resize",this.layout);this.layout();
  }
  update(view: CacheHitView): void {
    if(!this.root.isConnected){this.doc.getElementById(this.root.id)?.remove();this.doc.body.append(this.root);}
    if(this.root.hidden){this.root.hidden=false;this.layout();}
    const signature=JSON.stringify(view);if(signature===this.signature)return;this.signature=signature;
    this.presentation.enter(view.source,true);
    const labels:Record<string,string>={official_codex:"GPT 官方",aiopentool:"AiOpenTool 推荐模型",deepseek:"DeepSeek",zhipu:"智普 GLM",qwen:"阿里千问",relay:"普通中转站"};
    const rate=formatCacheHitRate(view.rate);
    const tokens=(value:number|null)=>value===null?"无":`${value.toLocaleString("en-US")} tok`;
    const values={rate,detailRate:rate,source:labels[view.source]??"模型渠道",model:view.model||"无",
      cached:tokens(view.cachedTokens),written:tokens(view.cacheWriteTokens),output:tokens(view.outputTokens),
      fresh:tokens(view.rate!==null&&view.inputTokens!==null&&view.cachedTokens!==null?view.inputTokens-view.cachedTokens-(view.cacheWriteTokens??0):null),
      total:tokens(view.inputTokens!==null&&view.outputTokens!==null?view.inputTokens+view.outputTokens:null),
      time:view.updatedAt===null?"无":new Date(view.updatedAt).toLocaleTimeString("zh-CN",{hour12:false})};
    for(const [key,value] of Object.entries(values))if(this.fields[key].textContent!==value)this.fields[key].textContent=value;
    const label=`缓存命中率 ${rate}，${values.source}`;
    if(this.handle.getAttribute("aria-label")!==label){this.handle.setAttribute("aria-label",label);this.handle.title=label;}
  }
  suspend(): void {if(!this.root.hidden)this.root.hidden=true;}
  dispose(): void {this.resize.disconnect();this.channelStateObserver.disconnect();this.doc.defaultView!.removeEventListener("resize",this.layout);this.doc.defaultView!.cancelAnimationFrame(this.frame);this.presentation.dispose();this.root.remove();}
}
