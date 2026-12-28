export interface RoutingPanelState {
  visible:boolean; session_id:string|null; intent:number; phase:"loading"|"choose"|"assigned"|"unassigned"|"unknown"|"hidden"|"automatic"|"fallback";
  snapshot?:RoutingSnapshot; catalog?:RoutingCatalog; selected_channel?:RoutingChannel|null; receipt?:RoutingReceipt|null; error?:string;
  existing_session?:ExistingRoutingSession;
  existing_channels?:ExistingChannelCapacities;
  existing_level?:string;
  existing_vip_usage?:RoutingCapabilities["existing_vip_usage"];
  existing_server_time?:string;
  pending_channel?:RoutingChannel|null;
  draft_selection_enabled?:boolean;
}

export interface RoutingSnapshot extends Omit<RoutingCapabilities,"capabilities"> {
  selection_mode?:"existing_matching";
  vip_usage?:VIPUsages;
  session_id: string; session_revision: string; snapshot_revision: string;
  level: string; assignment: RoutingAssignment;
  window_budget: { counting_mode: string; window_seconds: number; limit: number; used: number; remaining: number; next_slot_at: string | null; this_session_counted: boolean };
  recommended_channel: RoutingChannel | null; options: RoutingOption[];
  capacity_revision: string; channels: Record<RoutingChannel, RoutingCapacity>;
}

export interface RoutingCapabilities {
  enabled: boolean; mode: "enabled" | "disabled" | "degraded";
  matching_enabled?: boolean;
  existing_matching_enabled?: boolean;
  existing_matching_unavailable?: boolean;
  existing_session?:ExistingRoutingSession;
  existing_channels?:ExistingChannelCapacities;
  existing_level?:string;
  existing_selection_enabled?:boolean;
  existing_vip_usage?:VIPUsages;
  existing_server_time?:string;
  existing_sessions?:ExistingRoutingSession[];
  policy_version: string; catalog_version: string; server_time: string;
  capabilities: string[]; reason_code?: string | null;
}

export interface ExistingRoutingSession { session_id:string;channel:"vip2"|"vip1"|"short";status:"idle"|"in_flight"|"streaming" }

export type ExistingChannelCapacities = Partial<Record<ExistingRoutingSession["channel"],ExistingChannelCapacity>>;

export interface ExistingChannelCapacity { active:number;capacity:number|null;remaining:number|null;utilization:number|null }

export type VIPUsages = Partial<Record<"vip1"|"vip2",VIPUsage>>;

export interface VIPUsage { active:number;max:number;remaining:number;sessions:{session_id:string;bound_at:string}[] }

export interface RoutingAssignment {
  state: "assigned" | "unassigned"; actual_channel: RoutingChannel | null;
  lease_version: string | null; bound_at: string | null; last_message_at: string | null;
  request_status: string | null; idle_remaining_seconds: number | null; reason_code?: string;
}

export type RoutingChannel = "vip2" | "vip1" | "short";

export interface RoutingOption {

  returning_reserved_eligible?: boolean;
  channel: RoutingChannel; eligible: boolean; selectable: boolean; reason_codes: string[];
  user_active_sessions: number; user_concurrent_limit: number | null;
  user_remaining_sessions: number | null; new_session_admissible_count: number | null;
}

export interface RoutingCapacity {
  base_capacity_sessions?: number | null; returning_reserved_sessions?: number | null;
  active_users: number; active_sessions: number; capacity_occupied_sessions: number | null;
  capacity_sessions: number | null; remaining_sessions: number | null; utilization: number | null;
  congestion: string; sampled_at: string;
}

export interface RoutingCatalog {
  catalog_version: string; server_time: string;
  notice: { title: string; html: string | null; illustration: {url:string; alt:string; width:number; height:number} | null };
  channels: {id:RoutingChannel; display_name:string; priority:number; icon_key:string; description_html:string|null;idle_timeout_seconds?:number;returning_reserved_sessions_per_card?:number;returning_user_window_seconds?:number}[];
}

export interface RoutingReceipt {
  decision_id: string; session_id: string; outcome: "assigned" | "reused" | "unassigned";
  requested_channel: RoutingChannel; actual_channel: RoutingChannel | null; fallback: boolean;
  expires_at: string; is_replay: boolean; reason_code: string | null;
}
