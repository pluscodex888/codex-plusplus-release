import type {RoutingPanelState} from "./channel-panel-types";
import type {RoutingChannel} from "./channel-panel-types";

const channelNames:Record<RoutingChannel,string>={vip2:"VIP2",vip1:"VIP1",short:"普通"};
const reasons:Record<string,string>={USER_LEVEL_SNAPSHOT_EXPIRED:"等级信息正在更新，新会话暂用普通通道",ADMISSION_HISTORY_INCOMPLETE:"窗口记录正在准备，新会话暂用普通通道",ROUTING_RESULT_PENDING:"进入结果待确认，正在等待服务器确认实际通道",ROUTING_STATUS_UNAVAILABLE:"通道操作超时，未收到服务器通道结果",ROUTING_PROTOCOL_UNAVAILABLE:"服务器尚未支持会话选择，请稍后重试",NO_ROUTING_CAPACITY:"当前没有可用容量，请稍后再试",USER_VIP_SESSION_WINDOW_LIMIT:"本窗口的 VIP 会话额度已用完",VIP2_USER_CONCURRENCY_LIMIT:"VIP2 同时使用额度已满",VIP1_USER_CONCURRENCY_LIMIT:"VIP1 同时使用额度已满",LEVEL_NOT_ELIGIBLE:"当前等级不可进入此通道"};
export function routingReason(value:string){if(value==="ROUTING_OPERATION_TIMEOUT")return "通道操作超时，请稍后重试";if(value==="NO_ROUTING_CAPACITY")return "通道已满";if(value==="VIP2_QUOTA_FULL")return "VIP2通道额度已满，请选择普通通道。";if(value==="VIP1_QUOTA_FULL")return "VIP1通道额度已满，请选择普通通道。";if(value==="ROUTING_BINDING_SAVE_FAILED")return "通道结果已确认，但本地保存失败；当前结果仍有效。";if(value==="SESSION_LEVEL_TRANSITION_PENDING")return "原 VIP1 请求仍在进行，结束后可进入 VIP2 或普通通道";if(value==="CHANNEL_PANEL_UNAVAILABLE")return "通道窗口暂时无法打开，请修复或更新客户端后重试";return reasons[value]??"通道状态待确认，正在等待服务器结果";}

export function channelPanelView(state:RoutingPanelState,illustrationPng?:string,previews=new Map<string,string>()) {
 const snapshot=state.snapshot,budget=snapshot?.window_budget;
 // The account status endpoint is refreshed after admission and is newer than
 // the options snapshot. Prefer it when present so a passive downgrade to the
 // ordinary channel cannot leave the old VIP card selected.
 const existingActual=state.existing_session?.session_id===state.session_id?state.existing_session.channel:null;
 const snapshotActual=snapshot?.session_id===state.session_id&&snapshot.assignment.state==="assigned"?snapshot.assignment.actual_channel:null;
 const actual=existingActual??snapshotActual;
 const label=(id:RoutingChannel)=>channelNames[id];
 const automatic=state.phase==="automatic"||state.phase==="fallback";
 const selectable=snapshot?.options.filter(option=>option.selectable)??[];
 const preferred=selectable.find(option=>option.channel==="vip2")??selectable.find(option=>option.channel==="vip1")??selectable.find(option=>option.channel==="short");
 const receiptActual=state.receipt?.session_id===state.session_id&&["assigned","reused"].includes(state.receipt?.outcome??"")?state.receipt?.actual_channel??null:null;
 // A receipt is the final admission authority; a cached status snapshot may
 // still describe the requested level while passive downgrade is settling.
 const confirmedActual=receiptActual??actual;
 const defaultChannel=confirmedActual??preferred?.channel??null;
 const phase=state.phase==="fallback"?"默认普通通道":automatic?(confirmedActual?`当前 ${label(confirmedActual)}`:"等待通道绑定"):!state.session_id&&state.visible?"请选择会话通道":{loading:"正在查询与确认",choose:"请选择会话通道",assigned:confirmedActual?`已进入 ${label(confirmedActual)}`:"已分配",unassigned:"当前未分配通道",unknown:"状态待确认",hidden:"已关闭",automatic:"等待通道绑定",fallback:"默认普通通道"}[state.phase];
 const displayPhase=state.phase==="unassigned"&&!confirmedActual?"\u901a\u9053\u5df2\u6ee1":phase;
 const receipt=state.receipt;
 const level=state.existing_level??snapshot?.level;
 const usage=snapshot?.vip_usage||state.existing_vip_usage?{...state.existing_vip_usage,...snapshot?.vip_usage}:undefined;
 const draft=state.session_id===null&&state.draft_selection_enabled===true;
 const sampledAt=snapshot?.server_time??state.existing_server_time;
 const usageView=(["vip2","vip1"] as const).flatMap(id=>{
  const channel=usage?.[id];if(!channel)return [];
  return [{Name:label(id),Quota:`${channel.active}/${channel.max}`,Full:channel.remaining===0,Sessions:channel.sessions.map(session=>({Name:previews.get(session.session_id)||"会话内容暂不可用",BoundAt:session.bound_at}))}];
 });
 const receiptReason=receipt?.session_id===state.session_id?receipt.reason_code??null:null;
 const fallback=receipt?.fallback&&receipt.session_id===state.session_id&&confirmedActual===receipt.actual_channel&&confirmedActual&&["assigned","reused"].includes(receipt.outcome)
  ?`${["NO_ROUTING_CAPACITY","REQUESTED_CHANNEL_UNAVAILABLE","concurrent_limit","vip2_new_session_rate_limit","vip1_new_session_rate_limit","channel_capacity_exhausted","vip2_capacity_exhausted","vip1_capacity_exhausted"].includes(receipt.reason_code??"")?"因通道拥挤":routingReason(receipt.reason_code??"")}，已回退到${label(confirmedActual)}通道`:"";
 const confirmedAssignment=state.phase==="assigned"&&Boolean(confirmedActual);
 const panelError=confirmedAssignment&&state.error!=="ROUTING_BINDING_SAVE_FAILED"
  ?"":state.error==="ROUTING_SYNC_FALLBACK"?"通道操作超时，已按普通通道继续。":state.error?routingReason(state.error):receiptReason?routingReason(receiptReason):snapshot?.reason_code?routingReason(snapshot.reason_code):"";
 return {Intent:state.intent,Visible:state.visible&&level!=="A",Session:state.session_id,Level:level?`级别 ${level}`:"",Status:displayPhase,AutomaticMatching:automatic,ExistingSelection:snapshot?.selection_mode==="existing_matching",VIPUsage:usageView,UsageKnown:usage!==undefined,UsageSampledAt:sampledAt??null,
  Budget:automatic?"用户级别匹配已开启，发送消息时由服务器按当前等级和容量分配通道。":budget?`${budget.window_seconds/3600} 小时内 VIP 会话：${budget.used} / ${budget.limit} · 还可进入 ${budget.remaining} 个`:state.session_id?"正在读取窗口额度":"发送消息前可选择当前会话通道。",
  NextSlot:budget?.next_slot_at?`下一个窗口额度：${new Date(budget.next_slot_at).toLocaleString()}`:"",
  Error:panelError,
  NoticeTitle:state.catalog?.notice.title??"",NoticeHtml:state.catalog?.notice.html??null,IllustrationPng:illustrationPng??null,
  Selected:draft?state.selected_channel??"short":defaultChannel??(selectable.some(option=>option.channel===state.selected_channel)?state.selected_channel??null:null),ActualChannel:confirmedActual,DraftSelection:draft,PendingChannel:state.pending_channel??null,FallbackMessage:fallback,DefaultCollapsed:level==="A"||selectable.length===1||(selectable.length===0&&Boolean(defaultChannel)),CanChoose:state.phase!=="assigned"&&state.phase!=="loading"&&(draft||selectable.length>0),Busy:state.phase==="loading",
  Channels:(["vip2","vip1","short"] as RoutingChannel[]).map(id=>{
   const option=snapshot?.options.find(o=>o.channel===id),capacity=snapshot?.channels[id];
   const idleSeconds=confirmedActual===id?snapshot?.assignment.idle_remaining_seconds??null:null;
   const countdown=idleSeconds!==null&&idleSeconds!==undefined?`占用结束倒计时 ${Math.max(0,Math.floor(idleSeconds/60))}分${Math.max(0,idleSeconds%60)}秒`:"";
   // Account capacity is authoritative before a draft has a session snapshot,
   // and while the selected session is still loading. Missing is not zero.
   const existing=state.existing_channels?.[id];
   const useAccountCapacity=automatic||!capacity;
   const utilization=useAccountCapacity?existing?.utilization:capacity?.utilization;
   const unlimited=useAccountCapacity?existing?.capacity===null:capacity?.capacity_sessions===null;
   const health=typeof utilization==="number"&&Number.isFinite(utilization)&&utilization>=0?Math.max(0,Math.min(1,1-utilization)):undefined;
   const congestion=health!==undefined?`${Number((health*100).toFixed(1))}%`:unlimited?"不限":"—";
   const existingCapacity=existing?`活跃 ${existing.active} 个会话 · 容量 ${existing.capacity??"未提供上限"} · 剩余 ${existing.remaining??"未提供"}`:"服务器暂未提供容量数据";
   const levelEligible=id==="short"||level==="C"||level==="D"&&id==="vip2";
   const quotaFull=id!=="short"&&confirmedActual!==id&&(usage?.[id]?.remaining===0||option?.reason_codes.some(reason=>["USER_VIP_SESSION_WINDOW_LIMIT","VIP2_USER_CONCURRENCY_LIMIT","VIP1_USER_CONCURRENCY_LIMIT","concurrent_limit","vip2_new_session_rate_limit","vip1_new_session_rate_limit"].includes(reason))===true);
   const draftSelectable=draft&&levelEligible&&(id==="short"||Boolean(usage?.[id]&&usage[id]!.remaining>0));
   return {Id:id,Name:label(id),Visible:levelEligible,Selectable:!quotaFull&&(draftSelectable||option?.selectable===true),QuotaFull:quotaFull,Selected:draft?state.selected_channel===id:confirmedActual===id,
    Count:automatic?"发送消息时由服务器自动匹配":option?`已用 ${option.user_active_sessions} 个会话 · ${option.new_session_admissible_count===null?"普通通道不占 VIP 额度":`目前可进 ${option.new_session_admissible_count} 个`}`:"等待服务器返回",
    Capacity:[congestion,useAccountCapacity?existingCapacity:capacity?`${capacity.active_users} 人 · ${capacity.active_sessions} 个会话${capacity.capacity_sessions===null?"":capacity.capacity_sessions===0&&capacity.active_sessions>0?" · 存量续用，暂无新增容量":` · 容量占用 ${capacity.capacity_occupied_sessions}/${capacity.capacity_sessions}`}`:"暂无拥挤度数据",unlimited?"未设置固定容量上限，不计算拥挤百分比":""].filter(Boolean).join("\n"),
    Congestion:congestion,Utilization:health??-1,OccupancyCountdown:countdown,Reason:[...(option?.reason_codes.map(routingReason)??[]),...(id==="vip2"&&(capacity?.returning_reserved_sessions??0)>0?[option?.returning_reserved_eligible?"可尝试原卡的回归专用位，仍受个人额度和卡片容量限制":"容量含回归专用位，仅供近期使用过同一卡片的用户"]:[])].join("；"),
    DescriptionHtml:state.catalog?.channels.find(c=>c.id===id)?.description_html??null};
  })};
}
