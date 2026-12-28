/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { z } from 'zod'

import { api } from '@/lib/api'

import { teamUsageSummarySchema } from './usage-api'

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const score = z.number().min(0).max(100)
export const evaluationSelectionSchema = z.object({
  planId: z.string().trim().min(1).max(64),
  resultId: z.string().trim().min(1).max(64),
  reviewId: z.string().trim().max(64),
})
export type EvaluationSelection = z.infer<typeof evaluationSelectionSchema>

export const evaluationSummarySchema = z.object({
  schema: z.literal('team-evaluation-summary/v1'),
  plan_id: z.string(),
  result_id: z.string(),
  review_id: z.string(),
  weights: z.object({ quality: score, cost: score, time: score }),
  scoring_scale: z
    .object({
      schema: z.literal('target-ratio/v1'),
      cost_target_quota: count.positive(),
      relay_time_target_ms: count.positive(),
    })
    .nullable(),
  totals: teamUsageSummarySchema.shape.totals,
  relay_duration_ms: count,
  known_duration_steps: count,
  time_basis: z.literal(
    'sum_of_recorded_local_relay_duration_ms_not_wall_clock'
  ),
  quality_score: score.int().nullable(),
  composite_score: score.nullable(),
  roles: z.array(
    z.object({
      role_key: z.string(),
      model: z.string(),
      assessment: z
        .object({
          role_key: z.string(),
          score: score.int(),
          reason: z.string(),
          evidence_refs: z.array(z.string()),
        })
        .nullable(),
    })
  ),
  evidence: z.array(
    z.object({
      id: z.string(),
      sha256: z.string(),
      document_version_id: z.string(),
      archive_git_commit: z.string(),
      archive_state: z.string(),
    })
  ),
  gaps: z.array(z.string()),
  state: z.enum([
    'incomplete',
    'provisional',
    'evidence_complete_not_business_acceptance',
  ]),
})
export type EvaluationSummary = z.infer<typeof evaluationSummarySchema>

export async function getEvaluationSummary(
  teamId: number,
  selection: EvaluationSelection,
  signal?: AbortSignal
): Promise<EvaluationSummary> {
  const selected = evaluationSelectionSchema.parse(selection)
  const response = await api.get<{ success: boolean; data: unknown }>(
    `/api/team/instances/${teamId}/evaluations/${encodeURIComponent(selected.planId)}/results/${encodeURIComponent(selected.resultId)}/summary`,
    {
      params: selected.reviewId ? { review_id: selected.reviewId } : undefined,
      signal,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    }
  )
  if (!response.data.success) throw new Error('Evaluation summary unavailable')
  const result = evaluationSummarySchema.parse(response.data.data)
  if (
    result.plan_id !== selected.planId ||
    result.result_id !== selected.resultId ||
    result.review_id !== selected.reviewId
  ) {
    throw new Error('Evaluation selection changed')
  }
  return result
}
