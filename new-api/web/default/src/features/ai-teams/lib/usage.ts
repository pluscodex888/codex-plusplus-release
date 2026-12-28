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
export type TeamUsageWindow = {
  start: number
  end: number
  timezone_offset_minutes: number
}

export const MAX_TEAM_USAGE_SECONDS = 31 * 24 * 60 * 60

export function usageLocalDateTime(epochSeconds: number): string {
  const date = new Date(epochSeconds * 1000)
  if (!Number.isFinite(date.getTime())) return ''
  const two = (value: number): string => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}T${two(date.getHours())}:${two(date.getMinutes())}:${two(date.getSeconds())}`
}

export function parseTeamUsageWindow(
  startText: string,
  endText: string
): TeamUsageWindow | null {
  const parse = (text: string): number | null => {
    if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(text)) return null
    const value = new Date(text).getTime() / 1000
    if (!Number.isSafeInteger(value) || value < 0) return null
    if (usageLocalDateTime(value).slice(0, text.length) !== text) return null
    return value
  }
  const start = parse(startText)
  const end = parse(endText)
  if (
    start === null ||
    end === null ||
    start >= end ||
    end - start > MAX_TEAM_USAGE_SECONDS
  ) {
    return null
  }
  return {
    start,
    end,
    timezone_offset_minutes: -new Date(start * 1000).getTimezoneOffset(),
  }
}

export function defaultTeamUsageWindow(
  nowSeconds = Math.floor(Date.now() / 1000)
): TeamUsageWindow {
  const end = Math.floor(nowSeconds)
  const start = end - 7 * 24 * 60 * 60
  return {
    start,
    end,
    timezone_offset_minutes: -new Date(start * 1000).getTimezoneOffset(),
  }
}

export function teamUsageQueryKey(
  userId: number | undefined,
  teamId: number,
  window: TeamUsageWindow,
  kind: 'summary' | 'steps',
  cursor = ''
): readonly unknown[] {
  return [
    'ai-team-usage',
    userId,
    teamId,
    window.start,
    window.end,
    window.timezone_offset_minutes,
    kind,
    cursor,
  ]
}

export function usageTokenValue(counter: {
  value: number
  known_steps: number
}): number | null {
  return counter.known_steps > 0 ? counter.value : null
}

export function parseComparisonModels(text: string): string[] | null {
  const models = text
    .split(/[,\n]/)
    .map((model) => model.trim())
    .filter(Boolean)
  if (
    models.length === 0 ||
    models.length > 5 ||
    new Set(models).size !== models.length ||
    models.some(
      (model) =>
        model.length > 128 ||
        [...model].some((character) => {
          const code = character.charCodeAt(0)
          return code < 32 || code === 127
        })
    )
  ) {
    return null
  }
  return models
}

type TeamUsagePriceIdentity = {
  model: string
  group: string
  reasoning_effort: string
  price_digest: string
}

export function teamUsagePriceKey(price: TeamUsagePriceIdentity): string {
  return JSON.stringify([
    price.model,
    price.group,
    price.reasoning_effort,
    price.price_digest,
  ])
}

export function distinctTeamUsagePrices<T extends TeamUsagePriceIdentity>(
  prices: T[]
): T[] {
  return [
    ...new Map(
      prices.map((price) => [teamUsagePriceKey(price), price])
    ).values(),
  ]
}

export function teamUsagePurposeLabel(purpose: string): string {
  const labels: Record<string, string> = {
    planner: 'Planning',
    goal_patrol: 'Goal patrol',
    expert_help: 'Expert help',
    role_work: 'Role work',
    assistant_side: 'Assistant side task',
  }
  return labels[purpose] || purpose
}

export function teamUsageStateLabel(state: string): string {
  const labels: Record<string, string> = {
    settled: 'Settled',
    unsettled: 'Unsettled',
    unknown: 'Unknown',
    reserved: 'Reserved',
    prepared: 'Prepared',
    sent: 'Sent',
    completed: 'Completed',
    discarded: 'Discarded',
    failed: 'Failed',
    canceled: 'Canceled',
    historical_unknown: 'Historical evidence missing',
  }
  return labels[state] || state
}

export function teamUsageExclusionLabel(reason: string): string {
  const labels: Record<string, string> = {
    not_a_verified_model_attempt: 'No confirmed model send',
    settlement_or_snapshot_unknown: 'Settlement or execution snapshot missing',
    actual_usage_missing: 'Actual input or output usage missing',
    billing_usage_invalid: 'Billing usage cannot be verified',
    modality_not_comparable: 'Image or audio usage cannot be compared',
    cache_measurement_missing: 'Required cache usage missing',
    cache_ttl_not_verified: 'Cache write lifetime cannot be verified',
    quota_unit_changed: 'Quota unit changed',
    token_count_too_large: 'Token count exceeds comparison bounds',
    actual_billing_price_missing: 'Actual billing price missing',
    actual_billing_price_invalid: 'Actual billing price cannot be verified',
    unreconciled_extra_charge_inputs:
      'Additional charge inputs cannot be reconciled',
    target_price_unavailable_or_unsupported:
      'Target pricing unavailable or unsupported',
    unsupported_target_price: 'Target pricing cannot be compared',
  }
  return labels[reason] || reason
}
