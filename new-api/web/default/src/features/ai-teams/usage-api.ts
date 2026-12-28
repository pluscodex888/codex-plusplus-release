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
import { isAxiosError } from 'axios'
import { z } from 'zod'

import { api } from '@/lib/api'

import type { TeamUsageWindow } from './lib/usage'

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const tokens = z.object({
  input: count.nullable(),
  output: count.nullable(),
  cache_read: count.nullable(),
  cache_write: count.nullable(),
  reasoning: count.nullable(),
})
const counter = z.object({ value: count, known_steps: count })
const tokenTotals = z.object({
  input: counter,
  output: counter,
  cache_read: counter,
  cache_write: counter,
  reasoning: counter,
})
const totals = z.object({
  recorded_quota: count,
  reserved_quota: count,
  steps: count,
  model_attempts: count,
  unknown_attempt_steps: count,
  logical_tasks: count,
  settled_steps: count,
  unsettled_steps: count,
  historical_unknown_steps: count,
  tokens: tokenTotals,
  states: z.record(z.string(), count),
})
export const teamUsageSummarySchema = z.object({
  team_id: count,
  start: count,
  end: count,
  timezone_offset_minutes: z.number().int().min(-840).max(840),
  bucket_seconds: count,
  as_of: count,
  time_basis: z.string(),
  totals,
  roles: z.array(
    totals.extend({ role_key: z.string(), display_name: z.string() })
  ),
  purposes: z.array(totals.extend({ purpose: z.string() })),
  trend: z.array(totals.extend({ start: count })),
})
const snapshot = z.object({
  schema: z.string(),
  role_key: z.string(),
  role_name: z.string(),
  purpose: z.string(),
  model: z.string(),
  reasoning_effort: z.string(),
  price_digest: z.string(),
  quota_per_unit: z.number().finite().positive(),
  group: z.string(),
  captured_at: count,
})
const measurement = z.object({
  schema: z.string(),
  source: z.string(),
  semantic: z.string(),
  input_includes_cache: z.boolean(),
  reasoning_included_in_output: z.boolean(),
  tokens,
  raw_usage_sha256: z.string(),
  billing_price_digest: z.string().optional(),
  provider_usage_sha256: z.string().optional(),
  actual: z.boolean(),
})
export const teamUsagePageSchema = z.object({
  steps: z.array(
    z.object({
      id: z.string(),
      run_id: z.string(),
      task_id: z.string(),
      role_key: z.string(),
      display_name: z.string(),
      purpose: z.string(),
      model: z.string(),
      reasoning_effort: z.string(),
      state: z.string(),
      created_at: count,
      sent_at: count,
      updated_at: count,
      model_attempt: z.boolean().nullable(),
      recorded_quota: count,
      reserved_quota: count,
      settlement: z.string(),
      snapshot: snapshot.nullable(),
      usage: measurement.nullable(),
    })
  ),
  next_cursor: z.string(),
})
export type TeamUsageSummary = z.infer<typeof teamUsageSummarySchema>
export type TeamUsageTotals = z.infer<typeof totals>
export type TeamUsageStep = z.infer<typeof teamUsagePageSchema>['steps'][number]
export type TeamUsagePage = z.infer<typeof teamUsagePageSchema>
export type TeamUsageTokenKey = keyof z.infer<typeof tokens>

const signedQuota = z
  .number()
  .int()
  .min(-Number.MAX_SAFE_INTEGER)
  .max(Number.MAX_SAFE_INTEGER)
export const teamUsageCompareSchema = z.object({
  team_id: count,
  start: count,
  end: count,
  as_of: count,
  total_steps: count,
  estimate_only: z.literal(true),
  assumption: z.string(),
  comparisons: z.array(
    z.object({
      model: z.string(),
      estimated_quota: count.nullable(),
      source_quota: count.nullable(),
      difference_quota: signedQuota.nullable(),
      matched_steps: count,
      excluded_steps: count,
      exclusions: z.record(z.string(), count),
      prices: z.array(snapshot),
      components: z.record(z.string(), count),
    })
  ),
})
export type TeamUsageCompareResult = z.infer<typeof teamUsageCompareSchema>

type Envelope = { success: boolean; message?: string; data: unknown }

export function isTeamUsageRangeError(error: unknown): boolean {
  if (
    !isAxiosError<{ code?: unknown }>(error) ||
    error.response?.status !== 422
  ) {
    return false
  }
  const code = error.response.data?.code
  return (
    code === 'team_usage_range_too_large' || code === 'team_usage_sum_too_large'
  )
}

function dataOrError(envelope: Envelope): unknown {
  if (!envelope.success) {
    throw new Error(envelope.message || 'Team usage unavailable')
  }
  return envelope.data
}

export async function getTeamUsage(
  teamId: number,
  window: TeamUsageWindow,
  signal?: AbortSignal
): Promise<TeamUsageSummary> {
  const response = await api.get<Envelope>(
    `/api/team/instances/${teamId}/usage`,
    {
      params: window,
      signal,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    }
  )
  const result = teamUsageSummarySchema.parse(dataOrError(response.data))
  if (
    result.team_id !== teamId ||
    result.start !== window.start ||
    result.end !== window.end ||
    result.timezone_offset_minutes !== window.timezone_offset_minutes
  ) {
    throw new Error('Team usage scope changed')
  }
  return result
}

export async function getTeamUsageSteps(
  teamId: number,
  window: TeamUsageWindow,
  cursor: string,
  signal?: AbortSignal
): Promise<TeamUsagePage> {
  const response = await api.get<Envelope>(
    `/api/team/instances/${teamId}/usage/steps`,
    {
      params: { ...window, cursor: cursor || undefined },
      signal,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    }
  )
  return teamUsagePageSchema.parse(dataOrError(response.data))
}

export async function compareTeamUsage(
  teamId: number,
  window: TeamUsageWindow,
  models: string[]
): Promise<TeamUsageCompareResult> {
  const response = await api.post<Envelope>(
    `/api/team/instances/${teamId}/usage/compare`,
    { ...window, models },
    { skipErrorHandler: true, skipBusinessError: true }
  )
  const result = teamUsageCompareSchema.parse(dataOrError(response.data))
  if (
    result.team_id !== teamId ||
    result.start !== window.start ||
    result.end !== window.end ||
    result.comparisons.length !== models.length ||
    result.comparisons.some(
      (comparison, index) => comparison.model !== models[index]
    )
  ) {
    throw new Error('Team usage comparison scope changed')
  }
  return result
}
