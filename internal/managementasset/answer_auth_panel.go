package managementasset

import (
	"fmt"
	"strings"
)

const answerSessionBootstrapVersion = `data-answer-session-bootstrap="2"`

const answerSessionBootstrap = `<script data-answer-session-bootstrap="2">
(()=>{try{const u=new URL(window.location.href),handoff=u.searchParams.get("answer_session")==="1",reauthKey="cpa:answer-relay-reauth",reauthURL="/?relay_sso=service&relay_reauth=1";if(handoff){u.searchParams.delete("answer_session");history.replaceState(null,"",u.pathname+u.search+u.hash);sessionStorage.setItem("cpa:answer-session","1");sessionStorage.setItem(reauthKey,"1");localStorage.setItem("isLoggedIn","true");localStorage.setItem("managementKey","__answer_session_cookie__")}const active=()=>sessionStorage.getItem("cpa:answer-session")==="1"||localStorage.getItem("managementKey")==="__answer_session_cookie__",redirect=(status,rawURL)=>{let path="";try{path=new URL(String(rawURL||""),window.location.href).pathname}catch(_){return}if(!path.startsWith("/v0/management/"))return;if(status>=200&&status<400){if(active())sessionStorage.removeItem(reauthKey);return}if(status!==401||sessionStorage.getItem(reauthKey)==="1")return;sessionStorage.setItem(reauthKey,"1");window.location.replace(reauthURL)};const originalFetch=window.fetch;if(typeof originalFetch==="function")window.fetch=async(...args)=>{const response=await originalFetch(...args);redirect(response.status,args[0]&&args[0].url?args[0].url:args[0]);return response};const originalOpen=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(method,url,...rest){this.addEventListener("loadend",()=>redirect(this.status,url),{once:true});return originalOpen.call(this,method,url,...rest)}}catch(_){}})();
</script>`

/*
#scheduler-health-control{position:fixed;right:20px;bottom:20px;z-index:2147483000;width:310px;padding:14px;border:1px solid #d8e2ee;border-radius:14px;background:#fff;box-shadow:0 12px 36px rgba(15,23,42,.18);font:13px/1.45 system-ui,sans-serif;color:#172033}#scheduler-health-control header{display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;font-weight:700}#scheduler-health-control label{display:flex;align-items:center;gap:7px;font-weight:500}#scheduler-health-list{display:grid;gap:8px;max-height:280px;overflow:auto}.scheduler-health-item{padding:9px;border-radius:10px;background:#f5f8fc}.scheduler-health-row{display:flex;align-items:center;justify-content:space-between;gap:8px}.scheduler-health-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:600}.scheduler-health-score{font-weight:800}.scheduler-health-status{font-size:12px;color:#64748b}.scheduler-health-reset{border:1px solid #cad5e2;border-radius:7px;background:#fff;padding:3px 8px;cursor:pointer}.scheduler-health-card-badge{display:inline-flex;margin-left:8px;padding:2px 7px;border-radius:999px;background:#e8f2ff;color:#175ea8;font:600 12px/1.5 system-ui,sans-serif}
</style><script data-obsolete-scheduler-health-panel>
(()=>{if(window.__schedulerHealthPanel)return;window.__schedulerHealthPanel=true;const api="/v0/management",statusText={schedulable:"可调度",score_cooling:"评分冷却",model_cooling:"模型冷却",disabled:"已停用",unavailable:"不可用"};let files=[];const request=(path,options={})=>fetch(api+path,{credentials:"include",headers:{"Content-Type":"application/json",...(options.headers||{})},...options});function mount(){let root=document.getElementById("scheduler-health-control");if(root)return root;root=document.createElement("section");root.id="scheduler-health-control";root.innerHTML='<header><span>调度评分</span><label><input id="scheduler-health-switch" type="checkbox">评分控制调度</label></header><div id="scheduler-health-list">正在加载…</div>';document.body.appendChild(root);root.querySelector("#scheduler-health-switch").addEventListener("change",async e=>{e.target.disabled=true;try{await request("/scheduler-health-control-enabled",{method:"PATCH",body:JSON.stringify({value:e.target.checked})});await refresh()}finally{e.target.disabled=false}});return root}function decorate(){for(const f of files){const name=f.name||f.id;if(!name)continue;for(const node of document.querySelectorAll("body *")){if(node.children.length||!node.textContent.includes(name))continue;const parent=node.parentElement;if(!parent||parent.querySelector(`.scheduler-health-card-badge[data-auth="${CSS.escape(name)}"]`))continue;const badge=document.createElement("span");badge.className="scheduler-health-card-badge";badge.dataset.auth=name;badge.textContent=`调度评分 ${f.scheduler_health_score} · ${statusText[f.scheduler_work_status]||f.scheduler_work_status}`;node.appendChild(badge);break}}}async function reset(name,button){button.disabled=true;try{const r=await request("/auth-files/scheduler-health/reset",{method:"POST",body:JSON.stringify({name})});if(!r.ok)throw new Error(await r.text());await refresh()}catch(e){alert("重置评分失败："+e.message)}finally{button.disabled=false}}async function refresh(){const root=mount();try{const [cfgResp,filesResp]=await Promise.all([request("/scheduler-health-control-enabled"),request("/auth-files")]);if(!cfgResp.ok||!filesResp.ok)throw new Error("接口不可用");const cfg=await cfgResp.json(),payload=await filesResp.json();files=payload.files||[];root.querySelector("#scheduler-health-switch").checked=!!cfg["scheduler-health-control-enabled"];const list=root.querySelector("#scheduler-health-list");list.innerHTML="";for(const f of files){const item=document.createElement("div");item.className="scheduler-health-item";const name=f.name||f.id;item.innerHTML=`<div class="scheduler-health-row"><span class="scheduler-health-name" title="${name}">${name}</span><span class="scheduler-health-score">${f.scheduler_health_score}</span></div><div class="scheduler-health-row"><span class="scheduler-health-status">最终状态：${statusText[f.scheduler_work_status]||f.scheduler_work_status}</span><button class="scheduler-health-reset">重置为100</button></div>`;item.querySelector("button").addEventListener("click",e=>reset(name,e.currentTarget));list.appendChild(item)}decorate()}catch(e){root.querySelector("#scheduler-health-list").textContent="评分状态加载失败"}}window.addEventListener("load",()=>{refresh();setInterval(refresh,5000)});new MutationObserver(()=>{if(files.length)decorate()}).observe(document.documentElement,{childList:true,subtree:true})})();
</script>`
*/

/*
const schedulerHealthPanel = `<style data-scheduler-health-panel>
#scheduler-health-control{position:fixed;right:20px;bottom:20px;z-index:2147483000;width:320px;padding:14px;border:1px solid #d8e2ee;border-radius:14px;background:#fff;box-shadow:0 12px 36px rgba(15,23,42,.18);font:13px/1.45 system-ui,sans-serif;color:#172033}#scheduler-health-control header{display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;font-weight:700}#scheduler-health-control label{display:flex;align-items:center;gap:7px;font-weight:500}#scheduler-health-list{display:grid;gap:8px;max-height:300px;overflow:auto}.scheduler-health-item{padding:9px;border-radius:10px;background:#f5f8fc}.scheduler-health-row{display:flex;align-items:center;justify-content:space-between;gap:8px}.scheduler-health-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:600}.scheduler-health-score{font-weight:800}.scheduler-health-status{font-size:12px;color:#64748b}.scheduler-health-reset{border:1px solid #cad5e2;border-radius:7px;background:#fff;padding:3px 8px;cursor:pointer}.scheduler-health-card-badge{display:inline-flex;margin-left:8px;padding:2px 7px;border-radius:999px;background:#e8f2ff;color:#175ea8;font:600 12px/1.5 system-ui,sans-serif}
</style><script data-scheduler-health-panel>
(()=>{if(window.__schedulerHealthPanel)return;window.__schedulerHealthPanel=true;const api="/v0/management",statusText={schedulable:"\u53ef\u8c03\u5ea6",score_cooling:"\u8bc4\u5206\u51b7\u5374",model_cooling:"\u6a21\u578b\u51b7\u5374",disabled:"\u5df2\u505c\u7528",unavailable:"\u4e0d\u53ef\u7528"};let files=[];const request=(path,options)=>fetch(api+path,Object.assign({credentials:"include",headers:{"Content-Type":"application/json"}},options||{}));function mount(){let root=document.getElementById("scheduler-health-control");if(root)return root;root=document.createElement("section");root.id="scheduler-health-control";const header=document.createElement("header"),title=document.createElement("span"),label=document.createElement("label"),toggle=document.createElement("input"),list=document.createElement("div");title.textContent="\u8c03\u5ea6\u8bc4\u5206";toggle.id="scheduler-health-switch";toggle.type="checkbox";label.append(toggle,document.createTextNode("\u8bc4\u5206\u63a7\u5236\u8c03\u5ea6"));header.append(title,label);list.id="scheduler-health-list";list.textContent="\u6b63\u5728\u52a0\u8f7d\u2026";root.append(header,list);document.body.appendChild(root);toggle.addEventListener("change",async e=>{e.target.disabled=true;try{const r=await request("/scheduler-health-control-enabled",{method:"PATCH",body:JSON.stringify({value:e.target.checked})});if(!r.ok)throw new Error();await refresh()}catch(_){e.target.checked=!e.target.checked;alert("\u8c03\u5ea6\u8bc4\u5206\u5f00\u5173\u4fdd\u5b58\u5931\u8d25")}finally{e.target.disabled=false}});return root}function decorate(){for(const f of files){const name=f.name||f.id;if(!name)continue;for(const node of document.querySelectorAll("body *")){if(node.children.length||node.textContent.indexOf(name)<0)continue;const parent=node.parentElement;if(!parent||Array.from(parent.querySelectorAll(".scheduler-health-card-badge")).some(b=>b.getAttribute("data-auth")===name))continue;const badge=document.createElement("span");badge.className="scheduler-health-card-badge";badge.setAttribute("data-auth",name);badge.textContent="\u8c03\u5ea6\u8bc4\u5206 "+String(f.scheduler_health_score)+" · "+(statusText[f.scheduler_work_status]||f.scheduler_work_status||"\u672a\u77e5");node.appendChild(badge);break}}}async function reset(name,button){button.disabled=true;try{const r=await request("/auth-files/scheduler-health/reset",{method:"POST",body:JSON.stringify({name:name})});if(!r.ok)throw new Error();await refresh()}catch(_){alert("\u91cd\u7f6e\u8bc4\u5206\u5931\u8d25")}finally{button.disabled=false}}async function refresh(){const root=mount();try{const results=await Promise.all([request("/scheduler-health-control-enabled"),request("/auth-files")]);if(!results[0].ok||!results[1].ok)throw new Error();const cfg=await results[0].json(),payload=await results[1].json();files=payload.files||[];root.querySelector("#scheduler-health-switch").checked=!!cfg["scheduler-health-control-enabled"];const list=root.querySelector("#scheduler-health-list");list.textContent="";for(const f of files){const item=document.createElement("div"),row1=document.createElement("div"),row2=document.createElement("div"),nameEl=document.createElement("span"),scoreEl=document.createElement("span"),statusEl=document.createElement("span"),button=document.createElement("button"),name=f.name||f.id;item.className="scheduler-health-item";row1.className=row2.className="scheduler-health-row";nameEl.className="scheduler-health-name";nameEl.title=name;nameEl.textContent=name;scoreEl.className="scheduler-health-score";scoreEl.textContent=String(f.scheduler_health_score);statusEl.className="scheduler-health-status";statusEl.textContent="\u6700\u7ec8\u5de5\u4f5c\u72b6\u6001："+(statusText[f.scheduler_work_status]||f.scheduler_work_status||"\u672a\u77e5");button.className="scheduler-health-reset";button.type="button";button.textContent="\u91cd\u7f6e\u4e3a100";button.addEventListener("click",()=>reset(name,button));row1.append(nameEl,scoreEl);row2.append(statusEl,button);item.append(row1,row2);list.appendChild(item)}decorate()}catch(_){root.querySelector("#scheduler-health-list").textContent="\u8bc4\u5206\u72b6\u6001\u52a0\u8f7d\u5931\u8d25"}}window.addEventListener("load",()=>{refresh();setInterval(refresh,5000)});new MutationObserver(()=>{if(files.length)decorate()}).observe(document.documentElement,{childList:true,subtree:true})})();
</script>`
*/

const schedulerHealthPanelVersion = `data-answer-scheduler-health-panel-version="5"`
const schedulerDOMStableMarker = `data-answer-scheduler-dom-stable="1"`
const fingerprintCardMarker = `data-answer-fingerprint-cards="1"`

const schedulerStopEvidenceMarker = `data-answer-scheduler-stop-evidence="1"`

const schedulerHealthPanelV2 = `<style data-scheduler-health-panel data-answer-scheduler-health-panel-version="5" data-answer-scheduler-stop-evidence="1" data-answer-scheduler-dom-stable="1" data-answer-fingerprint-cards="1">
.answer-fingerprint-card{display:flex;align-items:center;justify-content:space-between;gap:10px;margin:10px 0;padding:10px 12px;border:1px solid #a8c9e8;border-radius:9px;background:#eff6ff;color:#172033;font:13px/1.5 system-ui,sans-serif}.answer-fingerprint-card small{display:block;font-size:11px;color:#52657a}.answer-fingerprint-card .answer-fingerprint-error{color:#b91c1c}.answer-fingerprint-card button{flex-shrink:0;border:1px solid #94a3b8;border-radius:7px;padding:5px 12px;background:#fff;color:#172033;cursor:pointer}.answer-fingerprint-card button[aria-checked="true"]{background:#175ea8;color:#fff}.answer-fingerprint-card button:disabled{cursor:default;opacity:.65}
#scheduler-health-control{position:fixed;right:20px;bottom:96px;max-height:calc(100dvh - 120px);display:flex;flex-direction:column;box-sizing:border-box;z-index:2147483000;width:360px;padding:14px;border:1px solid #d8e2ee;border-radius:14px;background:#fff;box-shadow:0 12px 36px rgba(15,23,42,.18);font:13px/1.45 system-ui,sans-serif;color:#172033}
#scheduler-health-control header,.scheduler-health-row{display:flex;align-items:center;justify-content:space-between;gap:8px;min-width:0}
#scheduler-health-control header{margin-bottom:10px;font-weight:700}#scheduler-health-control label{display:flex;align-items:center;gap:7px;font-weight:500}
#scheduler-health-list{display:grid;gap:8px;min-height:0;max-height:min(300px,calc(100dvh - 240px));overflow-y:auto;overflow-x:hidden}.scheduler-health-item{min-width:0;padding:9px;border-radius:10px;background:#f5f8fc;overflow:hidden}
#scheduler-health-upload-group{display:flex;align-items:center;justify-content:space-between;gap:8px;margin:0 0 10px;padding:7px 9px;border-radius:9px;background:#eef5ff;color:#334155}.scheduler-health-group-select{min-width:86px;border:1px solid #cad5e2;border-radius:7px;background:#fff;padding:4px 7px;color:#172033}
.scheduler-health-name{min-width:0;flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:600}.scheduler-health-score{flex:0 0 auto;font-weight:800;color:#175ea8}.scheduler-health-status{font-size:12px;color:#64748b}.scheduler-health-stop-details{margin:7px 0 0;padding:8px;max-height:180px;overflow:auto;white-space:pre-wrap;word-break:break-word;border-radius:7px;background:#fff7ed;color:#7c2d12;font:12px/1.45 ui-monospace,SFMono-Regular,Consolas,monospace}.scheduler-health-card-badge{display:inline-flex;margin-left:8px;padding:2px 7px;border-radius:999px;background:#e8f2ff;color:#175ea8;font:600 12px/1.5 system-ui,sans-serif}.scheduler-health-card-badge[data-runtime-unavailable="1"]{background:#fee2e2;color:#b91c1c}
.scheduler-health-header-actions{display:flex;align-items:center;gap:7px}.scheduler-health-reset,.scheduler-health-minimize{border:1px solid #cad5e2;border-radius:7px;background:#fff;padding:3px 8px;cursor:pointer}.scheduler-health-minimize{min-width:28px;font-size:16px;line-height:18px;padding:2px 7px}.scheduler-health-card-badge{display:inline-flex;margin-left:8px;padding:2px 7px;border-radius:999px;background:#e8f2ff;color:#175ea8;font:600 12px/1.5 system-ui,sans-serif}
#scheduler-health-control.scheduler-health-collapsed{right:0;width:auto;max-width:150px;padding:10px 8px 10px 12px;border-right:0;border-radius:14px 0 0 14px}
#scheduler-health-control.scheduler-health-collapsed header{margin-bottom:0}#scheduler-health-control.scheduler-health-collapsed label,#scheduler-health-control.scheduler-health-collapsed #scheduler-health-upload-group,#scheduler-health-control.scheduler-health-collapsed #scheduler-health-list{display:none}#scheduler-health-control.scheduler-health-collapsed .scheduler-health-header-actions{margin-left:4px}
</style><script data-scheduler-health-panel data-answer-scheduler-health-panel-version="5" data-answer-scheduler-stop-evidence="1" data-answer-scheduler-dom-stable="1" data-answer-fingerprint-cards="1">
(()=>{
  if(window.__schedulerHealthPanelV2)return;
  window.__schedulerHealthPanelV2=true;
  const api="/v0/management";
  const statusText={schedulable:"\u53ef\u8c03\u5ea6",stopped:"\u5df2\u505c\u6b62",score_cooling:"\u8bc4\u5206\u51b7\u5374",model_cooling:"\u6a21\u578b\u51b7\u5374",model_disabled:"\u6a21\u578b\u5df2\u505c\u7528",disabled:"\u5df2\u505c\u7528",unavailable:"\u4e0d\u53ef\u7528"};
  const reasonText={ready:"\u6b63\u5e38",operator_disabled:"\u7ba1\u7406\u5458\u624b\u52a8\u505c\u7528",health_score_zero:"\u8fde\u7eed20\u6b21\u8bf7\u6c42\u5931\u8d25\uff0c\u8bc4\u5206\u5f52\u96f6",score_below_threshold:"\u8bc4\u5206\u4f4e\u4e8e\u8c03\u5ea6\u9608\u503c",model_cooling:"\u6a21\u578b\u51b7\u5374\u4e2d",quota_exceeded:"\u989d\u5ea6\u5df2\u7528\u5c3d",disposable_expired:"\u4e34\u65f6\u51ed\u8bc1\u5df2\u8fc7\u671f"};
  let files=[],refreshTimer=0,refreshSequence=0,refreshAbort=null,managementAuthorization="",uploadGroup="default";
  const expandedStops=new Set();
  const collapsedKey="cpa:scheduler-health-collapsed";
  const uploadGroupKey="cpa:credential-upload-group",nativeFetch=window.fetch.bind(window),xhrOpen=XMLHttpRequest.prototype.open,xhrSend=XMLHttpRequest.prototype.send,xhrSetRequestHeader=XMLHttpRequest.prototype.setRequestHeader,xhrURL=Symbol("scheduler-health-url"),xhrMethod=Symbol("scheduler-health-method");
  function isManagementURL(value){return String(value||"").indexOf(api)>=0}
  function hasAnswerSession(){try{return sessionStorage.getItem("cpa:answer-session")==="1"||localStorage.getItem("managementKey")==="__answer_session_cookie__"}catch(_){return false}}
  function canUseManagementAPI(){return !!managementAuthorization||hasAnswerSession()}
  function rememberAuthorization(value){const authorization=String(value||"").trim();if(!/^Bearer\s+\S/i.test(authorization)||authorization===managementAuthorization)return;managementAuthorization=authorization;queueMicrotask(start)}
  function isAuthUpload(url,method){try{return String(method||"GET").toUpperCase()==="POST"&&new URL(String(url||""),location.href).pathname===api+"/auth-files"}catch(_){return false}}
  function tagUpload(body){if(body instanceof FormData)body.set("credential_group",uploadGroup||"default");return body}
  window.fetch=function(input,options){try{const url=typeof input==="string"?input:input&&input.url,headers=new Headers(options&&options.headers||(input&&input.headers));if(isManagementURL(url))rememberAuthorization(headers.get("Authorization"));if(options&&isAuthUpload(url,options.method)&&options.body)tagUpload(options.body)}catch(_){}return nativeFetch(input,options)};
  XMLHttpRequest.prototype.open=function(method,url){this[xhrURL]=url;this[xhrMethod]=method;return xhrOpen.apply(this,arguments)};
  XMLHttpRequest.prototype.send=function(body){if(isAuthUpload(this[xhrURL],this[xhrMethod]))body=tagUpload(body);return xhrSend.call(this,body)};
  XMLHttpRequest.prototype.setRequestHeader=function(name,value){if(String(name).toLowerCase()==="authorization"&&isManagementURL(this[xhrURL]))rememberAuthorization(value);return xhrSetRequestHeader.apply(this,arguments)};
  function request(path,options){const requestOptions=Object.assign({credentials:"include"},options||{}),headers=new Headers(requestOptions.headers||{});headers.set("Content-Type","application/json");if(managementAuthorization)headers.set("Authorization",managementAuthorization);requestOptions.headers=headers;return nativeFetch(api+path,requestOptions)}
  function setCollapsed(root,collapsed){root.classList.toggle("scheduler-health-collapsed",collapsed);const button=root.querySelector(".scheduler-health-minimize");if(!button)return;button.textContent=collapsed?"\u2039":"\u203a";button.setAttribute("aria-expanded",String(!collapsed));const hint=collapsed?"\u5c55\u5f00\u8c03\u5ea6\u8bc4\u5206":"\u6536\u8d77\u8c03\u5ea6\u8bc4\u5206";button.setAttribute("aria-label",hint);button.title=hint}
  function savedCollapsed(){try{return localStorage.getItem(collapsedKey)==="1"}catch(_){return false}}
  function mount(){
    let root=document.getElementById("scheduler-health-control");if(root)return root;
    root=document.createElement("section");root.id="scheduler-health-control";
    const header=document.createElement("header"),title=document.createElement("span"),actions=document.createElement("div"),label=document.createElement("label"),toggle=document.createElement("input"),minimize=document.createElement("button"),uploadRow=document.createElement("div"),uploadLabel=document.createElement("span"),uploadSelect=groupSelect(),list=document.createElement("div");
    title.textContent="\u8c03\u5ea6\u8bc4\u5206";toggle.id="scheduler-health-switch";toggle.type="checkbox";
    actions.className="scheduler-health-header-actions";minimize.className="scheduler-health-minimize";minimize.type="button";
    label.append(toggle,document.createTextNode("\u8bc4\u5206\u63a7\u5236\u8c03\u5ea6"));actions.append(label,minimize);header.append(title,actions);
    try{uploadGroup=localStorage.getItem(uploadGroupKey)||"default"}catch(_){}uploadSelect.value=uploadGroup;uploadRow.id="scheduler-health-upload-group";uploadLabel.textContent="\u65b0\u4e0a\u4f20\u5361\u5206\u7ec4";uploadRow.append(uploadLabel,uploadSelect);uploadSelect.addEventListener("change",()=>{uploadGroup=uploadSelect.value;try{localStorage.setItem(uploadGroupKey,uploadGroup)}catch(_){}});
    list.id="scheduler-health-list";list.textContent="\u6b63\u5728\u52a0\u8f7d\u8c03\u5ea6\u72b6\u6001\u2026";root.append(header,uploadRow,list);document.body.appendChild(root);
    setCollapsed(root,savedCollapsed());
    minimize.addEventListener("click",()=>{const collapsed=!root.classList.contains("scheduler-health-collapsed");setCollapsed(root,collapsed);try{localStorage.setItem(collapsedKey,collapsed?"1":"0")}catch(_){}});
    toggle.addEventListener("change",async event=>{event.target.disabled=true;try{const response=await request("/scheduler-health-control-enabled",{method:"PATCH",body:JSON.stringify({value:event.target.checked})});if(!response.ok)throw new Error();await refresh()}catch(_){event.target.checked=!event.target.checked;alert("\u8c03\u5ea6\u8bc4\u5206\u5f00\u5173\u4fdd\u5b58\u5931\u8d25")}finally{event.target.disabled=false}});
    return root;
  }
  function groupSelect(){const select=document.createElement("select");select.className="scheduler-health-group-select";for(const pair of [["default","\u9ed8\u8ba4"],["welfare","grok\u5361\u6c60"],["gemini-3.1","Gemini 3.1"]]){const option=document.createElement("option");option.value=pair[0];option.textContent=pair[1];select.appendChild(option)}return select}
  const fingerprintPending=new Set(),fingerprintErrors=new Map();
  function fingerprintText(node,text){if(node.textContent!==text)node.textContent=text}
  function decorateFingerprintCards(){
    for(const card of document.querySelectorAll('[class*="AuthFileCard-module__card___"]')){
      const label=card.querySelector('[class*="AuthFileCard-module__fileName___"]');
      const labelText=label?Array.from(label.childNodes).filter(node=>node.nodeType===3).map(node=>node.textContent).join("").trim():"";
      const file=files.find(item=>{const name=String(item.name||item.id||"");return name&&(labelText===name||labelText===name.replace(/\.json$/i,""))});
      let row=card.querySelector(".answer-fingerprint-card");
      if(!file||String(file.type||file.provider||"").toLowerCase()!=="codex"||file.runtime_only){if(row)row.remove();continue}
      const name=file.name||file.id;
      if(row&&row.dataset.auth!==name){row.remove();row=null}
      if(!row){
        const actions=card.querySelector('[class*="AuthFileCard-module__actions___"]');if(!actions)continue;
        row=document.createElement("div");row.className="answer-fingerprint-card";row.dataset.auth=name;
        const copy=document.createElement("div"),status=document.createElement("strong"),hint=document.createElement("small"),error=document.createElement("small"),toggle=document.createElement("button");
        status.className="answer-fingerprint-status";hint.textContent="GPT WSS 原生指纹通讯";error.className="answer-fingerprint-error";error.setAttribute("role","status");
        toggle.type="button";toggle.setAttribute("role","switch");toggle.setAttribute("aria-label","指纹出口");
        toggle.addEventListener("click",event=>{event.stopPropagation();saveFingerprint(name)});
        copy.append(status,hint,error);row.append(copy,toggle);actions.before(row);
      }
      const inherited=file.native_wss_default===true,enabled=inherited||file.native_wss===true,pending=fingerprintPending.has(name),button=row.querySelector("button");
      fingerprintText(row.querySelector(".answer-fingerprint-status"),"指纹出口："+(inherited?"由全局启用":enabled?"已启用":"已关闭"));
      fingerprintText(row.querySelector(".answer-fingerprint-error"),fingerprintErrors.get(name)||"");
      fingerprintText(button,pending?"保存中…":inherited?"全局已开启":enabled?"关闭":"开启");
      button.disabled=pending||inherited;button.setAttribute("aria-checked",String(enabled));button.title=inherited?"全局默认已启用；需先关闭全局默认才能按卡控制":"仅设置此卡的 GPT WSS 出口，不改变卡片启停";
    }
  }
  async function saveFingerprint(name){
    const file=files.find(item=>(item.name||item.id)===name);if(!file||file.native_wss_default||fingerprintPending.has(name))return;
    const enabled=file.native_wss!==true;fingerprintPending.add(name);fingerprintErrors.delete(name);decorateFingerprintCards();
    try{const response=await request("/auth-files/fields",{method:"PATCH",body:JSON.stringify({name:name,native_wss:enabled})});if(!response.ok){fingerprintErrors.set(name,"保存失败（HTTP "+response.status+"），请重试");return}file.native_wss=enabled;file.native_wss_effective=enabled;await refresh()}
    catch(_){fingerprintErrors.set(name,"保存失败，请检查网络后重试")}
    finally{fingerprintPending.delete(name);decorateFingerprintCards()}
  }
  function decorate(){
    decorateFingerprintCards();
    const nodes=Array.from(document.querySelectorAll("body *")).filter(node=>!node.closest("#scheduler-health-control, .scheduler-health-card-badge, .answer-fingerprint-card")&&node.children.length===0);
    const badges=Array.from(document.querySelectorAll(".scheduler-health-card-badge"));
    for(const file of files){const name=file.name||file.id;if(!name)continue;const aliases=[name,String(name).replace(/\.json$/i,""),file.email,file.id].filter(Boolean);
      let badge=badges.find(candidate=>candidate.getAttribute("data-auth")===name);
      if(!badge){const node=nodes.find(candidate=>aliases.some(alias=>candidate.textContent.indexOf(alias)>=0));if(!node)continue;
        badge=document.createElement("span");badge.className="scheduler-health-card-badge";badge.setAttribute("data-auth",name);node.appendChild(badge);badges.push(badge)}
        const status=file.scheduler_work_status||"unknown",runtimeUnavailable=status!=="schedulable";badge.dataset.runtimeUnavailable=runtimeUnavailable?"1":"0";badge.title=runtimeUnavailable?String(file.scheduler_stop_reason||file.scheduler_work_reason||status):"\u5f53\u524d\u53ef\u8c03\u5ea6";const badgeText="\u8c03\u5ea6\u8bc4\u5206 "+String(file.scheduler_health_score)+" - "+(statusText[status]||status)+" - "+(runtimeUnavailable?String(file.scheduler_stop_reason||file.scheduler_work_reason||"\u8fd0\u884c\u6001\u4e0d\u53ef\u7528"):"\u5f53\u524d\u53ef\u8c03\u5ea6")+" - "+(file.credential_group==="welfare"?"grok\u5361\u6c60":file.credential_group==="gemini-3.1"?"Gemini 3.1":"\u9ed8\u8ba4\u5206\u7ec4");if(badge.textContent!==badgeText)badge.textContent=badgeText;
    }
  }
  async function reset(name,button){button.disabled=true;try{const response=await request("/auth-files/scheduler-health/reset",{method:"POST",body:JSON.stringify({name:name})});if(!response.ok)throw new Error();await refresh()}catch(_){alert("\u91cd\u7f6e\u8bc4\u5206\u5931\u8d25")}finally{button.disabled=false}}
  async function restore(name,button){button.disabled=true;try{const response=await request("/auth-files/scheduler/restore",{method:"POST",body:JSON.stringify({name:name})});if(!response.ok)throw new Error();await refresh()}catch(_){alert("\u6062\u590d\u5361\u7247\u5931\u8d25\uff0c\u8bf7\u68c0\u67e5\u662f\u5426\u4e3a\u7ba1\u7406\u5458\u624b\u52a8\u505c\u7528")}finally{button.disabled=false}}
  async function changeGroup(name,select){select.disabled=true;try{const response=await request("/auth-files/fields",{method:"PATCH",body:JSON.stringify({name:name,credential_group:select.value})});if(!response.ok)throw new Error(await response.text());await refresh()}catch(_){alert("\u79fb\u52a8\u5361\u7247\u5206\u7ec4\u5931\u8d25");await refresh()}finally{select.disabled=false}}
  function stopDetailsText(file){const current=file.scheduler_work_status||"unknown",last=file.scheduler_last_stop||{};const lines=["\u5f53\u524d\u8fd0\u884c\u6001\uff1a"+(statusText[current]||current),"\u5f53\u524d\u539f\u56e0\uff1a"+(file.scheduler_stop_reason||file.scheduler_work_reason||"\u65e0")];if(last.source)lines.push("\u505c\u7528\u6765\u6e90\uff1a"+(last.source==="automatic"?"\u81ea\u52a8\u89e6\u53d1":"\u624b\u52a8\u505c\u7528"));if(file.scheduler_stop_until||last.until)lines.push("\u9884\u8ba1\u6062\u590d\uff1a"+(file.scheduler_stop_until||last.until));if(last.at)lines.push("\u4e0a\u6b21\u505c\u7528\u65f6\u95f4\uff1a"+last.at);if(last.request_id)lines.push("\u89e6\u53d1\u8bf7\u6c42 ID\uff1a"+last.request_id);if(last.model)lines.push("\u6a21\u578b\uff1a"+last.model);if(last.http_status)lines.push("HTTP\uff1a"+last.http_status);if(last.code)lines.push("\u9519\u8bef\u7801\uff1a"+last.code);if(last.raw){let rawText="";try{rawText=typeof last.raw==="string"?last.raw:JSON.stringify(last.raw,null,2)}catch(_){rawText=String(last.raw)}lines.push("\u89e6\u53d1\u505c\u7528\u7684\u8bf7\u6c42\u9519\u8bef\u539f\u6587\uff1a\n"+rawText)}return lines.join("\n")}  const stopLogSequence=new Map();
  async function loadRequestLog(file,name,details){const requestID=String((file.scheduler_last_stop||{}).request_id||"").trim();if(!requestID)return;const sequence=(stopLogSequence.get(name)||0)+1;stopLogSequence.set(name,sequence);try{const response=await request("/request-log-by-id/"+encodeURIComponent(requestID));if(stopLogSequence.get(name)!==sequence||!document.contains(details))return;let raw="";if(response.ok){raw=await response.text()}else if(response.status===404){raw="\u5173\u8054\u8bf7\u6c42\u65e5\u5fd7\u4e0d\u53ef\u7528\uff08HTTP 404\uff09"}else{raw="\u5173\u8054\u8bf7\u6c42\u65e5\u5fd7\u8bfb\u53d6\u5931\u8d25\uff08HTTP "+response.status+"\uff09"}if(raw)details.textContent=stopDetailsText(file)+"\n\n\u5173\u8054\u8bf7\u6c42\u5e94\u7b54\u65e5\u5fd7\u539f\u6587\uff1a\n"+raw}catch(_){if(stopLogSequence.get(name)===sequence&&document.contains(details))details.textContent=stopDetailsText(file)+"\n\n\u5173\u8054\u8bf7\u6c42\u65e5\u5fd7\u8bfb\u53d6\u5931\u8d25"}}  function render(root){
    const list=root.querySelector("#scheduler-health-list");list.textContent="";
    for(const file of files){const name=file.name||file.id,item=document.createElement("div"),row1=document.createElement("div"),row2=document.createElement("div"),row3=document.createElement("div"),row4=document.createElement("div"),row429=document.createElement("div"),row5=document.createElement("div"),nameElement=document.createElement("span"),score=document.createElement("span"),status=document.createElement("span"),reason=document.createElement("span"),concurrencyLimit=document.createElement("span"),rateLimit429=document.createElement("span"),groupLabel=document.createElement("span"),group=groupSelect(),button=document.createElement("button"),restoreButton=document.createElement("button"),stopButton=document.createElement("button"),stopDetails=document.createElement("pre");
      item.className="scheduler-health-item";row1.className=row2.className="scheduler-health-row";nameElement.className="scheduler-health-name";nameElement.title=name;nameElement.textContent=name;score.className="scheduler-health-score";score.textContent="\u8bc4\u5206\uff1a"+String(file.scheduler_health_score);
      status.className="scheduler-health-status";status.textContent="\u6700\u7ec8\u5de5\u4f5c\u72b6\u6001\uff1a"+(statusText[file.scheduler_work_status]||file.scheduler_work_status||"\u672a\u77e5");reason.className="scheduler-health-status";reason.textContent="\u505c\u7528\u539f\u56e0\uff1a"+(reasonText[file.scheduler_work_reason]||file.scheduler_work_reason||"\u65e0");button.className="scheduler-health-reset";button.type="button";button.textContent="\u91cd\u7f6e\u4e3a100";button.addEventListener("click",()=>reset(name,button));restoreButton.className="scheduler-health-reset";restoreButton.type="button";restoreButton.textContent="\u624b\u52a8\u590d\u539f";restoreButton.disabled=!file.scheduler_work_recoverable;restoreButton.addEventListener("click",()=>restore(name,restoreButton));const lastStop=file.scheduler_last_stop||{},hasStopDetails=!!(lastStop.at||lastStop.raw||lastStop.reason),stopExpanded=expandedStops.has(name);stopButton.className="scheduler-health-reset";stopButton.type="button";stopButton.textContent=hasStopDetails?"\u67e5\u770b\u4e0a\u6b21\u505c\u7528\u539f\u56e0":"\u6682\u65e0\u505c\u7528\u8bb0\u5f55";stopButton.disabled=!hasStopDetails;stopButton.setAttribute("aria-expanded",String(hasStopDetails&&stopExpanded));stopButton.addEventListener("click",()=>{if(!hasStopDetails)return;if(expandedStops.has(name))expandedStops.delete(name);else expandedStops.add(name);const open=expandedStops.has(name);stopDetails.hidden=!open;stopButton.setAttribute("aria-expanded",String(open));if(open&&lastStop.request_id)loadRequestLog(file,name,stopDetails)});stopDetails.className="scheduler-health-stop-details";stopDetails.setAttribute("role","region");stopDetails.textContent=stopDetailsText(file);stopDetails.hidden=!stopExpanded;const recentRequests=Array.isArray(file.recent_requests)?file.recent_requests:[],recentTenMinutes=recentRequests.length?Number(recentRequests[recentRequests.length-1].model_concurrency_limit_count||0):0,recentTwoHundredMinutes=recentRequests.reduce((total,bucket)=>total+Number(bucket.model_concurrency_limit_count||0),0),rateLimitTenMinutes=recentRequests.length?Number(recentRequests[recentRequests.length-1].rate_limit_429_count||0):0,rateLimitTwoHundredMinutes=recentRequests.reduce((total,bucket)=>total+Number(bucket.rate_limit_429_count||0),0),rateLimitCurrentHour=Number(file.rate_limit_429_current_hour||0);concurrencyLimit.className="scheduler-health-status";concurrencyLimit.textContent="\u6a21\u578b\u5e76\u53d1\u9650\u6d41\u6b21\u6570\uff08\u8fd110\u5206\u949f/200\u5206\u949f\uff09\uff1a"+String(recentTenMinutes)+" / "+String(recentTwoHundredMinutes);rateLimit429.className="scheduler-health-status";rateLimit429.textContent="429 \u6b21\u6570\uff08\u8fd110\u5206\u949f/200\u5206\u949f/\u672c\u81ea\u7136\u5c0f\u65f6\uff09\uff1a"+String(rateLimitTenMinutes)+" / "+String(rateLimitTwoHundredMinutes)+" / "+String(rateLimitCurrentHour);groupLabel.className="scheduler-health-status";groupLabel.textContent="\u56fa\u5b9a\u5206\u7ec4";group.value=["default","welfare","gemini-3.1"].includes(file.credential_group)?file.credential_group:"default";group.addEventListener("change",()=>changeGroup(name,group));row1.append(nameElement,score);row2.append(status,button);row3.className="scheduler-health-row";row3.append(reason,restoreButton,stopButton);row4.className="scheduler-health-row";row4.append(concurrencyLimit);row429.className="scheduler-health-row";row429.append(rateLimit429);row5.className="scheduler-health-row";row5.append(groupLabel,group);item.append(row1,row2,row3,stopDetails,row4,row429,row5);list.appendChild(item);if(stopExpanded&&lastStop.request_id)loadRequestLog(file,name,stopDetails);
    }
    decorate();
  }
  async function refresh(){
    const root=mount(),list=root.querySelector("#scheduler-health-list"),sequence=++refreshSequence;if(refreshAbort)refreshAbort.abort();const controller=new AbortController();refreshAbort=controller;
    try{const results=await Promise.all([request("/scheduler-health-control-enabled",{signal:controller.signal}),request("/auth-files",{signal:controller.signal})]);if(sequence!==refreshSequence||controller.signal.aborted)return;if(!results[0].ok||!results[1].ok){list.textContent="\u8c03\u5ea6\u72b6\u6001\u52a0\u8f7d\u5931\u8d25\uff08HTTP "+results[0].status+"/"+results[1].status+"\uff09";return}
      const config=await results[0].json(),payload=await results[1].json();if(sequence!==refreshSequence||controller.signal.aborted)return;files=Array.isArray(payload.files)?payload.files:[];root.querySelector("#scheduler-health-switch").checked=!!config["scheduler-health-control-enabled"];render(root);
    }catch(_){if(sequence!==refreshSequence||controller.signal.aborted)return;list.textContent="\u8c03\u5ea6\u72b6\u6001\u52a0\u8f7d\u5931\u8d25\uff08\u7f51\u7edc\u6216\u4f1a\u8bdd\u5f02\u5e38\uff09"}finally{if(sequence===refreshSequence)refreshAbort=null}
  }
  function start(){if(!canUseManagementAPI())return;mount();refresh();if(!refreshTimer)refreshTimer=window.setInterval(()=>{if(canUseManagementAPI())refresh()},5000)}
  if(document.readyState==="loading")window.addEventListener("DOMContentLoaded",start,{once:true});else start();
  new MutationObserver(()=>{if(files.length)decorate()}).observe(document.documentElement,{childList:true,subtree:true});
})();
</script>`

// CustomizeForAnswerAuthHTML adapts the upstream management panel to use the
// Answer account system while keeping the original management UI features.
func CustomizeForAnswerAuthHTML(html []byte) []byte {
	text := string(html)
	// management.html is cached on disk and can already contain an older
	// bootstrap. A presence-only check leaves the stale session/reauth logic in
	// place forever after an application upgrade. Version the injection and
	// replace every older injected bootstrap before installing the current one.
	if !strings.Contains(text, answerSessionBootstrapVersion) {
		text = removeInjectedElements(text, "script", `data-answer-session-bootstrap`)
		lower := strings.ToLower(text)
		// The handoff marker must execute before the upstream module bundle. The
		// bundle starts restoring its session immediately; if it runs first,
		// answer_session=1 can leave the document stuck before React mounts.
		if moduleStart := strings.Index(lower, `<script type="module"`); moduleStart >= 0 {
			text = text[:moduleStart] + answerSessionBootstrap + text[moduleStart:]
		} else if headEnd := strings.Index(lower, "</head>"); headEnd >= 0 {
			text = text[:headEnd] + answerSessionBootstrap + text[headEnd:]
		} else {
			text = answerSessionBootstrap + text
		}
	}
	// management.html is cached on disk and may already contain an older
	// customization. A presence-only check would keep serving that stale script
	// forever after an application upgrade. Remove legacy injected elements and
	// install the current version; leave an already-current document untouched so
	// repeated customization remains idempotent.
	if !strings.Contains(text, schedulerHealthPanelVersion) || !strings.Contains(text, schedulerStopEvidenceMarker) || !strings.Contains(text, schedulerDOMStableMarker) || !strings.Contains(text, fingerprintCardMarker) {
		text = removeInjectedElements(text, "style", `data-scheduler-health-panel`)
		text = removeInjectedElements(text, "script", `data-scheduler-health-panel`)
		if headEnd := strings.Index(strings.ToLower(text), "</head>"); headEnd >= 0 {
			text = text[:headEnd] + schedulerHealthPanelV2 + text[headEnd:]
		} else {
			text = schedulerHealthPanelV2 + text
		}
	}
	replacements := []struct {
		old string
		new string
	}{
		{
			old: "restoreSession:()=>em||(em=(async()=>{El.migratePlaintextKeys([`apiBase`,`apiUrl`,`managementKey`]);let n=localStorage.getItem(`isLoggedIn`)===`true`,r=El.getItem(`apiBase`)||El.getItem(`apiUrl`,{encrypt:!0}),i=El.getItem(`managementKey`),{apiBase:a,managementKey:o,rememberPassword:s}=t(),c=Qf(a||r||ep()),l=o||i||``,u=s||!!o||!!i;",
			new: "restoreSession:()=>em||(em=(async()=>{let answerSessionURL=new URL(window.location.href),answerSessionMarker=answerSessionURL.searchParams.get(`answer_session`)===`1`;answerSessionMarker&&(answerSessionURL.searchParams.delete(`answer_session`),history.replaceState(null,``,answerSessionURL.pathname+answerSessionURL.search+answerSessionURL.hash),sessionStorage.setItem(`cpa:answer-session`,`1`));let answerSession=sessionStorage.getItem(`cpa:answer-session`)===`1`;El.migratePlaintextKeys([`apiBase`,`apiUrl`,`managementKey`]);let n=answerSession||localStorage.getItem(`isLoggedIn`)===`true`,r=El.getItem(`apiBase`)||El.getItem(`apiUrl`,{encrypt:!0}),i=answerSession?`__answer_session_cookie__`:El.getItem(`managementKey`),{apiBase:a,managementKey:o,rememberPassword:s}=t(),c=Qf(a||r||ep()),l=o||i||``,u=answerSession?!1:s||!!o||!!i;",
		},
		{
			old: "[f,p]=(0,y.useState)(``),[m,h]=(0,y.useState)(``),[g,_]=(0,y.useState)(!1)",
			new: "[f,p]=(0,y.useState)(``),[m,h]=(0,y.useState)(``),[answerAccount,setAnswerAccount]=(0,y.useState)(``),[g,_]=(0,y.useState)(!1)",
		},
		{
			old: "let F=(0,y.useCallback)(async()=>{if(!m.trim()){j(e(`login.error_required`));return}let n=f?gf(f):M;T(!0),j(``);try{await s({apiBase:n,managementKey:m.trim(),rememberPassword:S}),r(e(`common.connected_status`),`success`),t(`/`,{replace:!0})}catch(t){let n=yp(t,e);j(n),r(`${e(`notification.login_failed`)}: ${n}`,`error`)}finally{T(!1)}},[f,M,s,m,t,S,r,e])",
			new: "let F=(0,y.useCallback)(async()=>{let answerLogin=answerAccount.trim(),answerPassword=m.trim();if(!answerLogin||!answerPassword){j(e(`login.error_required`));return}let n=f?gf(f):M,answerToken=`answer:${btoa(unescape(encodeURIComponent(`${answerLogin}:${answerPassword}`)))}`;T(!0),j(``);try{await s({apiBase:n,managementKey:answerToken,rememberPassword:S}),r(e(`common.connected_status`),`success`),t(`/`,{replace:!0})}catch(t){let n=yp(t,e);j(n),r(`${e(`notification.login_failed`)}: ${n}`,`error`)}finally{T(!1)}},[f,M,s,m,answerAccount,t,S,r,e])",
		},
		{
			old: "(0,R.jsx)(Zo,{autoFocus:!0,label:e(`login.management_key_label`),placeholder:e(`login.management_key_placeholder`),type:v?`text`:`password`,name:`cpa-management-key`,autoComplete:`current-password`,value:m,onChange:e=>h(e.target.value),onKeyDown:I,rightElement:",
			new: "(0,R.jsx)(Zo,{autoFocus:!0,label:e(`login.account_label`,{defaultValue:`\\u7528\\u6237\\u540d\\u6216\\u90ae\\u7bb1:`}),placeholder:e(`login.account_placeholder`,{defaultValue:`\\u8bf7\\u8f93\\u5165\\u95ee\\u7b54\\u7ad9\\u7528\\u6237\\u540d\\u6216\\u90ae\\u7bb1`}),type:`text`,name:`answer-account`,autoComplete:`username`,value:answerAccount,onChange:e=>setAnswerAccount(e.target.value),onKeyDown:I}),(0,R.jsx)(Zo,{autoFocus:!1,label:e(`login.password_label`,{defaultValue:`\\u5bc6\\u7801:`}),placeholder:e(`login.password_placeholder`,{defaultValue:`\\u8bf7\\u8f93\\u5165\\u95ee\\u7b54\\u7ad9\\u5bc6\\u7801`}),type:v?`text`:`password`,name:`answer-password`,autoComplete:`current-password`,value:m,onChange:e=>h(e.target.value),onKeyDown:I,rightElement:",
		},
		{
			old: "children:e(`login.subtitle`)",
			new: "children:e(`login.answer_subtitle`,{defaultValue:`\\u4f7f\\u7528\\u95ee\\u7b54\\u7ad9\\u7ba1\\u7406\\u5458\\u8d26\\u53f7\\u767b\\u5f55`})",
		},
		{
			old: "return r===401?o(t(`login.error_unauthorized`))",
			new: "return r===401?o(t(`login.error_answer_unauthorized`,{defaultValue:`\\u8d26\\u53f7\\u6216\\u5bc6\\u7801\\u9519\\u8bef\\uff0c\\u6216\\u8d26\\u53f7\\u6ca1\\u6709\\u7ba1\\u7406\\u6743\\u9650`}))",
		},
		// Management Center v1.22.2 changed minified identifiers while keeping
		// the same behavior. Keep this compatibility profile explicit so an
		// upstream asset update cannot silently restore the management-key UI.
		{
			old: "restoreSession:()=>im||(im=(async()=>{El.migratePlaintextKeys([`apiBase`,`apiUrl`,`managementKey`]);let n=localStorage.getItem(`isLoggedIn`)===`true`,r=El.getItem(`apiBase`)||El.getItem(`apiUrl`,{encrypt:!0}),i=El.getItem(`managementKey`),{apiBase:a,managementKey:o,rememberPassword:s}=t(),c=Zf(a||r||$f()),l=o||i||``,u=s||!!o||!!i;",
			new: "restoreSession:()=>im||(im=(async()=>{let answerSessionURL=new URL(window.location.href),answerSessionMarker=answerSessionURL.searchParams.get(`answer_session`)===`1`;answerSessionMarker&&(answerSessionURL.searchParams.delete(`answer_session`),history.replaceState(null,``,answerSessionURL.pathname+answerSessionURL.search+answerSessionURL.hash),sessionStorage.setItem(`cpa:answer-session`,`1`));let answerSession=sessionStorage.getItem(`cpa:answer-session`)===`1`;El.migratePlaintextKeys([`apiBase`,`apiUrl`,`managementKey`]);let n=answerSession||localStorage.getItem(`isLoggedIn`)===`true`,r=El.getItem(`apiBase`)||El.getItem(`apiUrl`,{encrypt:!0}),i=answerSession?`__answer_session_cookie__`:El.getItem(`managementKey`),{apiBase:a,managementKey:o,rememberPassword:s}=t(),c=Zf(a||r||$f()),l=o||i||``,u=answerSession?!1:s||!!o||!!i;",
		},
		{
			old: "let F=(0,y.useCallback)(async()=>{if(!m.trim()){j(e(`login.error_required`));return}let n=f?Zf(f):M;T(!0),j(``);try{await s({apiBase:n,managementKey:m.trim(),rememberPassword:S}),r(e(`common.connected_status`),`success`),t(`/`,{replace:!0})}catch(t){let n=sm(t,e);j(n),r(`${e(`notification.login_failed`)}: ${n}`,`error`)}finally{T(!1)}},[f,M,s,m,t,S,r,e])",
			new: "let F=(0,y.useCallback)(async()=>{let answerLogin=answerAccount.trim(),answerPassword=m.trim();if(!answerLogin||!answerPassword){j(e(`login.error_required`));return}let n=f?Zf(f):M,answerToken=`answer:${btoa(unescape(encodeURIComponent(`${answerLogin}:${answerPassword}`)))}`;T(!0),j(``);try{await s({apiBase:n,managementKey:answerToken,rememberPassword:S}),r(e(`common.connected_status`),`success`),t(`/`,{replace:!0})}catch(t){let n=sm(t,e);j(n),r(`${e(`notification.login_failed`)}: ${n}`,`error`)}finally{T(!1)}},[f,M,s,m,answerAccount,t,S,r,e])",
		},
		{
			old: "(0,H.jsx)(us,{autoFocus:!0,label:e(`login.management_key_label`),placeholder:e(`login.management_key_placeholder`),type:v?`text`:`password`,name:`cpa-management-key`,autoComplete:`current-password`,value:m,onChange:e=>h(e.target.value),onKeyDown:I,rightElement:",
			new: "(0,H.jsx)(us,{autoFocus:!0,label:e(`login.account_label`,{defaultValue:`\\u7528\\u6237\\u540d\\u6216\\u90ae\\u7bb1:`}),placeholder:e(`login.account_placeholder`,{defaultValue:`\\u8bf7\\u8f93\\u5165\\u95ee\\u7b54\\u7ad9\\u7528\\u6237\\u540d\\u6216\\u90ae\\u7bb1`}),type:`text`,name:`answer-account`,autoComplete:`username`,value:answerAccount,onChange:e=>setAnswerAccount(e.target.value),onKeyDown:I}),(0,H.jsx)(us,{autoFocus:!1,label:e(`login.password_label`,{defaultValue:`\\u5bc6\\u7801:`}),placeholder:e(`login.password_placeholder`,{defaultValue:`\\u8bf7\\u8f93\\u5165\\u95ee\\u7b54\\u7ad9\\u5bc6\\u7801`}),type:v?`text`:`password`,name:`answer-password`,autoComplete:`current-password`,value:m,onChange:e=>h(e.target.value),onKeyDown:I,rightElement:",
		},
	}
	for _, replacement := range replacements {
		text = strings.Replace(text, replacement.old, replacement.new, 1)
	}
	return []byte(text)
}

func removeInjectedElements(text, tag, marker string) string {
	openPrefix := "<" + tag
	closeTag := "</" + tag + ">"
	for {
		lower := strings.ToLower(text)
		searchFrom := 0
		removed := false
		for {
			relStart := strings.Index(lower[searchFrom:], openPrefix)
			if relStart < 0 {
				break
			}
			start := searchFrom + relStart
			openEndRel := strings.Index(lower[start:], ">")
			if openEndRel < 0 {
				break
			}
			openEnd := start + openEndRel + 1
			if !strings.Contains(lower[start:openEnd], strings.ToLower(marker)) {
				searchFrom = openEnd
				continue
			}
			closeRel := strings.Index(lower[openEnd:], closeTag)
			if closeRel < 0 {
				break
			}
			end := openEnd + closeRel + len(closeTag)
			text = text[:start] + text[end:]
			removed = true
			break
		}
		if !removed {
			return text
		}
	}
}

// ValidateAnswerAuthCustomization rejects partially patched upstream panels.
// Serving the original management-key form when Answer auth is enabled is a
// release failure, not a usable fallback.
func ValidateAnswerAuthCustomization(html []byte) error {
	text := string(html)
	required := []string{
		answerSessionBootstrapVersion,
		"answerSessionMarker",
		"cpa:answer-session",
		"__answer_session_cookie__",
		"answerAccount",
		"answerToken",
		"name:`answer-account`",
		"name:`answer-password`",
		"login.answer_subtitle",
		"login.error_answer_unauthorized",
		"relay_reauth=1",
		"XMLHttpRequest.prototype.open",
		"data-scheduler-health-panel",
		"scheduler-health-control-enabled",
		"auth-files/scheduler-health/reset",
		"auth-files/scheduler/restore",
		"scheduler_work_reason",
		"scheduler_work_recoverable",
		"model_concurrency_limit_count",
		"scheduler-health-minimize",
		"cpa:scheduler-health-collapsed",
		schedulerStopEvidenceMarker,
	}
	for _, marker := range required {
		if !strings.Contains(text, marker) {
			return fmt.Errorf("Answer auth panel customization missing marker %q", marker)
		}
	}
	return nil
}
