import { z } from 'zod';
import { encodeUtf8 } from './utf8.js';
import { TeamVisualLabelSchema, TeamVisualReviewScopeSchema } from './team-visual-review.js';

// Dedicated UI contracts only. Exporting these schemas does not register a
// transport action or advertise the separate teamVisualDecisionsV1 capability.
export const TEAM_VISUAL_DECISION_ACTIONS = [
  'team.visual_review.prepare_decision', 'team.visual_review.decide',
  'team.visual_review.decision_get', 'team.visual_review.decision_lookup',
  'team.visual_review.prepare_revoke', 'team.visual_review.revoke',
] as const;
export type TeamVisualDecisionAction = typeof TEAM_VISUAL_DECISION_ACTIONS[number];
const scope = TeamVisualReviewScopeSchema.shape;
const uuid = z.string().length(36).uuid();
const id = z.string().length(32).regex(/^[a-f0-9]{32}$/);
/** Authoritative New API project identity. Never substitute native workspace
 * projectId or infer this from a model label. No grant is implied by the hint. */
export const TeamVisualDecisionAvailabilitySchema = z.object({
  schema: z.literal('team-visual-decision-availability/v1'), available: z.literal(true), projectId: id,
}).strict();
const sha = z.string().length(64).regex(/^[a-f0-9]{64}$/);
const positive = z.number().int().positive().max(Number.MAX_SAFE_INTEGER);
const version = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER - 1);
const labels = (limit: number) => z.array(TeamVisualLabelSchema).min(1).max(limit)
  .refine(values => new Set(values).size === values.length);
const states = labels(32), requirements = labels(128);
function validText(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = value.charCodeAt(++i); if (!(next >= 0xdc00 && next <= 0xdfff)) return false;
    } else if (code >= 0xdc00 && code <= 0xdfff) return false;
  }
  return encodeUtf8(value).length <= 4096 && value.trim().length > 0
    && !/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/u.test(value);
}
const event = {
  commandId: uuid, eventId: uuid, inputText: z.string().min(1).max(4096).refine(validText),
  tapAtMs: positive, foregroundGeneration: positive,
};
const lease = { actionNonce: uuid, issuedAtMs: positive, expiresAtMs: positive };
const liveLease = (v: { issuedAtMs: number; expiresAtMs: number }) =>
  v.expiresAtMs > v.issuedAtMs && v.expiresAtMs - v.issuedAtMs <= 60000;

// Keep NA's existing strict historical/current projection together. Mobile
// never reduces this record to a permanent "approved" Boolean.
export const TeamVisualDecisionEffectiveStateSchema = z.object({
  state_id: TeamVisualLabelSchema, page_id: TeamVisualLabelSchema,
  candidate_id: id, decision_id: id, decision_version: positive,
  manifest_digest: sha, state_inputs_digest: sha, requirement_ids: requirements,
  state: z.enum(['approved', 'rejected', 'revoked']),
}).strict();
export const TeamVisualDecisionRecordSchema = z.object({
  decision_id: id, scope_id: id, candidate_id: id, recorded_version: positive,
  decision: z.enum(['approve', 'reject', 'revoke']), state_ids: states,
  requirement_ids: requirements, request_raw_sha256: sha, created_at_ms: positive,
  replayed: z.boolean(), current_scope_version: positive,
  effective_states: z.array(TeamVisualDecisionEffectiveStateSchema).min(1).max(32),
}).strict().refine(v => v.current_scope_version >= v.recorded_version
  && v.effective_states.length === v.state_ids.length
  && new Set(v.effective_states.map(s => s.state_id)).size === v.state_ids.length
  && v.effective_states.every((s, i) => s.state_id === v.state_ids[i]
    && s.decision_version <= v.current_scope_version
    && (s.decision_id !== v.decision_id ? s.decision_version > v.recorded_version : s.candidate_id === v.candidate_id
      && s.decision_version === v.recorded_version
      && s.state === ({ approve: 'approved', reject: 'rejected', revoke: 'revoked' } as const)[v.decision])));

export const TeamVisualPrepareDecisionRequestSchema = z.object({
  ...scope, reviewSessionId: uuid, decision: z.enum(['approve', 'reject']),
}).strict();
export const TeamVisualPrepareDecisionResponseSchema = z.object({
  schema: z.literal('team-visual-decision-ready/v1'), ...lease,
  reviewSessionId: uuid, presentationId: uuid, displayGeneration: positive,
  decision: z.enum(['approve', 'reject']), projectId: id, candidateId: id, sourceRunId: id,
  challengeId: id, challengeDigest: sha, manifestDigest: sha, galleryDigest: sha,
  stateIds: states, requirementIds: requirements, expectedDecisionVersion: version,
  displayReceiptId: id.nullable(),
}).strict().refine(liveLease).refine(v => v.decision === 'approve' ? v.displayReceiptId !== null : v.displayReceiptId === null);
const decideRequest = z.object({
  ...scope, ...event, projectId: id, reviewSessionId: uuid, presentationId: uuid,
  displayGeneration: positive, decision: z.enum(['approve', 'reject']), actionNonce: uuid,
}).strict();
export const TeamVisualDecideRequestSchema = decideRequest;
export const TeamVisualDecideInputSchema = decideRequest.omit({ commandId: true });
export const TeamVisualDecisionWriteResponseSchema = z.object({
  schema: z.literal('team-visual-decision-recorded/v1'), projectId: id,
  commandId: uuid, eventId: uuid, record: TeamVisualDecisionRecordSchema,
}).strict();

export const TeamVisualDecisionGetRequestSchema = z.object({ ...scope, projectId: id, decisionId: id }).strict();
export const TeamVisualDecisionReadResponseSchema = z.object({
  schema: z.literal('team-visual-decision-read/v1'), projectId: id, record: TeamVisualDecisionRecordSchema,
}).strict();
export const TeamVisualDecisionLookupRequestSchema = z.object({ ...scope, projectId: id, commandId: uuid }).strict();
export const TeamVisualDecisionLookupResponseSchema = z.discriminatedUnion('outcome', [
  z.object({ schema: z.literal('team-visual-decision-lookup/v1'), projectId: id, commandId: uuid,
    outcome: z.literal('recorded'), record: TeamVisualDecisionRecordSchema }).strict(),
  // A 404 is a read result, not permission to repeat a lost write.
  z.object({ schema: z.literal('team-visual-decision-lookup/v1'), projectId: id, commandId: uuid,
    outcome: z.literal('not_found'), record: z.null() }).strict(),
]);
export const TeamVisualPrepareRevokeRequestSchema = z.object({
  ...scope, projectId: id, decisionId: id, stateIds: states,
}).strict();
export const TeamVisualPrepareRevokeResponseSchema = z.object({
  schema: z.literal('team-visual-revoke-ready/v1'), ...lease, projectId: id,
  stateIds: states, expectedDecisionVersion: version, record: TeamVisualDecisionRecordSchema,
}).strict().refine(liveLease).refine(v => v.record.decision === 'approve'
  && v.expectedDecisionVersion === v.record.current_scope_version
  && v.stateIds.every(id => v.record.effective_states.some(s => s.state_id === id
    && s.state === 'approved' && s.decision_id === v.record.decision_id)));
const revokeRequest = z.object({ ...scope, ...event, projectId: id, actionNonce: uuid }).strict();
export const TeamVisualRevokeRequestSchema = revokeRequest;
export const TeamVisualRevokeInputSchema = revokeRequest.omit({ commandId: true });
export const TeamVisualDecisionRequestSchemas = {
  'team.visual_review.prepare_decision': TeamVisualPrepareDecisionRequestSchema,
  'team.visual_review.decide': TeamVisualDecideRequestSchema,
  'team.visual_review.decision_get': TeamVisualDecisionGetRequestSchema,
  'team.visual_review.decision_lookup': TeamVisualDecisionLookupRequestSchema,
  'team.visual_review.prepare_revoke': TeamVisualPrepareRevokeRequestSchema,
  'team.visual_review.revoke': TeamVisualRevokeRequestSchema,
} as const;
export const TeamVisualDecisionResponseSchemas = {
  'team.visual_review.prepare_decision': TeamVisualPrepareDecisionResponseSchema,
  'team.visual_review.decide': TeamVisualDecisionWriteResponseSchema,
  'team.visual_review.decision_get': TeamVisualDecisionReadResponseSchema,
  'team.visual_review.decision_lookup': TeamVisualDecisionLookupResponseSchema,
  'team.visual_review.prepare_revoke': TeamVisualPrepareRevokeResponseSchema,
  'team.visual_review.revoke': TeamVisualDecisionWriteResponseSchema,
} as const;
export type TeamVisualDecisionRecord = z.infer<typeof TeamVisualDecisionRecordSchema>;
export type TeamVisualDecisionReady = z.infer<typeof TeamVisualPrepareDecisionResponseSchema>;
export type TeamVisualRevokeReady = z.infer<typeof TeamVisualPrepareRevokeResponseSchema>;
