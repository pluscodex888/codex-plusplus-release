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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import type { InternalAxiosRequestConfig } from 'axios'
import { createInstance } from 'i18next'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'

import { api } from '@/lib/api'

import { TeamUsageComparisonResult } from '../components/TeamUsageCompare'
import { TeamUsageDetails } from '../components/TeamUsageDetails'
import {
  TeamUsageSummary,
  TeamUsageTokenCounter,
} from '../components/TeamUsageSummary'
import {
  getTeamUsage,
  getTeamUsageSteps,
  teamUsageCompareSchema,
  teamUsagePageSchema,
  type TeamUsageCompareResult,
  type TeamUsageSummary as UsageSummary,
} from '../usage-api'
import {
  defaultTeamUsageWindow,
  MAX_TEAM_USAGE_SECONDS,
  parseComparisonModels,
  parseTeamUsageWindow,
  teamUsageQueryKey,
  usageLocalDateTime,
  usageTokenValue,
} from './usage'

async function render(
  component: ReturnType<typeof createElement>
): Promise<string> {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', fallbackLng: 'en', resources: {} })
  return renderToStaticMarkup(
    createElement(I18nextProvider, { i18n }, component)
  )
}

describe('team usage time, scope and coverage contracts', () => {
  test('local inputs preserve UTC instants and the exclusive end without double offsets', () => {
    const original = defaultTeamUsageWindow(1790899200)
    const result = parseTeamUsageWindow(
      usageLocalDateTime(original.start),
      usageLocalDateTime(original.end)
    )
    assert.deepEqual(result, original)
    assert.equal(original.end - original.start, 7 * 86400)
    assert.equal(
      result?.timezone_offset_minutes,
      -new Date(original.start * 1000).getTimezoneOffset()
    )
    assert.equal(
      parseTeamUsageWindow('2026-02-30T12:00:00', '2026-03-03T12:00:00'),
      null
    )
    assert.equal(
      parseTeamUsageWindow('2026-10-02T12:00', '2026-10-02T12:00'),
      null
    )
    assert.equal(
      parseTeamUsageWindow('2026-10-03T12:00', '2026-10-02T12:00'),
      null
    )
    assert.equal(parseTeamUsageWindow('not-a-date', '2026-10-02T12:00'), null)
    const start = original.start
    assert.ok(
      parseTeamUsageWindow(
        usageLocalDateTime(start),
        usageLocalDateTime(start + MAX_TEAM_USAGE_SECONDS)
      )
    )
    assert.equal(
      parseTeamUsageWindow(
        usageLocalDateTime(start),
        usageLocalDateTime(start + MAX_TEAM_USAGE_SECONDS + 1)
      ),
      null
    )
  })

  test('query identity separates owner, team, time window and opaque page cursor', () => {
    const window = defaultTeamUsageWindow(1790899200)
    const key = teamUsageQueryKey(1, 2, window, 'steps', 'opaque:one')
    for (const candidate of [
      teamUsageQueryKey(3, 2, window, 'steps', 'opaque:one'),
      teamUsageQueryKey(1, 4, window, 'steps', 'opaque:one'),
      teamUsageQueryKey(
        1,
        2,
        { ...window, end: window.end - 1 },
        'steps',
        'opaque:one'
      ),
      teamUsageQueryKey(1, 2, window, 'steps', 'opaque:two'),
      teamUsageQueryKey(1, 2, window, 'summary'),
    ]) {
      assert.notDeepEqual(candidate, key)
    }
  })

  test('actual API requests disable shared GET deduplication and preserve independent cancellation', async () => {
    const window = defaultTeamUsageWindow(1790899200)
    const counter = { value: 0, known_steps: 0 }
    const summary: UsageSummary = {
      team_id: 2,
      ...window,
      bucket_seconds: 3600,
      as_of: window.end,
      time_basis: 'step_created_at:[start,end)',
      roles: [],
      purposes: [],
      trend: [],
      totals: {
        recorded_quota: 0,
        reserved_quota: 0,
        steps: 0,
        model_attempts: 0,
        unknown_attempt_steps: 0,
        logical_tasks: 0,
        settled_steps: 0,
        unsettled_steps: 0,
        historical_unknown_steps: 0,
        states: {},
        tokens: {
          input: counter,
          output: counter,
          cache_read: counter,
          cache_write: counter,
          reasoning: counter,
        },
      },
    }
    const calls: InternalAxiosRequestConfig[] = []
    const previousAdapter = api.defaults.adapter
    api.defaults.adapter = async (config: InternalAxiosRequestConfig) => {
      calls.push(config)
      const data = config.url?.endsWith('/steps')
        ? { steps: [], next_cursor: '' }
        : summary
      return {
        data: { success: true, data },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      }
    }
    const first = new AbortController()
    const second = new AbortController()
    try {
      await Promise.all([
        getTeamUsage(2, window, first.signal),
        getTeamUsage(2, window, second.signal),
        getTeamUsageSteps(2, window, 'opaque-cursor', first.signal),
      ])
      assert.equal(calls.length, 3)
      for (const call of calls) {
        assert.equal(call.disableDuplicate, true)
        assert.equal(call.params.start, window.start)
        assert.equal(call.params.end, window.end)
        assert.equal(
          call.params.timezone_offset_minutes,
          window.timezone_offset_minutes
        )
      }
      assert.equal(calls[0].signal, first.signal)
      assert.equal(calls[1].signal, second.signal)
      assert.equal(calls[2].params.cursor, 'opaque-cursor')
    } finally {
      api.defaults.adapter = previousAdapter
    }
  })

  test('unknown usage never becomes zero and explicit zero remains visible', async () => {
    assert.equal(usageTokenValue({ value: 0, known_steps: 0 }), null)
    assert.equal(usageTokenValue({ value: 500, known_steps: 0 }), null)
    assert.equal(usageTokenValue({ value: 0, known_steps: 1 }), 0)
    const unknown = await render(
      createElement(TeamUsageTokenCounter, {
        counter: { value: 0, known_steps: 0 },
        steps: 4,
      })
    )
    const zero = await render(
      createElement(TeamUsageTokenCounter, {
        counter: { value: 0, known_steps: 1 },
        steps: 4,
      })
    )
    assert.match(unknown, /Unknown/)
    assert.match(unknown, /0 \/ 4 steps/)
    assert.doesNotMatch(zero, /Unknown/)
    assert.match(zero, /1 \/ 4 steps/)
  })

  test('role charge shares use the ledger total and zero charges remain distinct from unknown tokens', async () => {
    const emptyCounter = { value: 0, known_steps: 0 }
    const totals = {
      recorded_quota: 1000,
      reserved_quota: 0,
      steps: 2,
      model_attempts: 1,
      unknown_attempt_steps: 1,
      logical_tasks: 1,
      settled_steps: 1,
      unsettled_steps: 1,
      historical_unknown_steps: 1,
      states: { unknown: 1, completed: 1 },
      tokens: {
        input: emptyCounter,
        output: emptyCounter,
        cache_read: emptyCounter,
        cache_write: emptyCounter,
        reasoning: emptyCounter,
      },
    }
    const summary: UsageSummary = {
      team_id: 2,
      start: 1,
      end: 2,
      timezone_offset_minutes: 0,
      bucket_seconds: 3600,
      as_of: 2,
      time_basis: 'created_at',
      totals,
      roles: [
        {
          ...totals,
          role_key: 'stable-role',
          display_name: 'Current name',
          recorded_quota: 250,
        },
      ],
      purposes: [],
      trend: [],
    }
    const html = await render(createElement(TeamUsageSummary, { summary }))
    assert.match(html, /Share of recorded charges/)
    assert.match(html, /25\.0%/)
    const zero = await render(
      createElement(TeamUsageSummary, {
        summary: {
          ...summary,
          totals: { ...totals, recorded_quota: 0 },
          roles: [{ ...summary.roles[0], recorded_quota: 0 }],
        },
      })
    )
    assert.match(zero, /No recorded charges/)
    assert.match(zero, /Unknown/)
    assert.doesNotMatch(zero, /NaN|Infinity/)
  })

  test('comparison inputs are bounded and do not silently drop duplicate models', () => {
    assert.deepEqual(parseComparisonModels('model-a, model-b\nmodel-c'), [
      'model-a',
      'model-b',
      'model-c',
    ])
    for (const invalid of [
      '',
      'a,a',
      'a,b,c,d,e,f',
      'a\u0000b',
      'x'.repeat(129),
    ]) {
      assert.equal(parseComparisonModels(invalid), null)
    }
  })

  test('detail rendering distinguishes actual and reserved prices and excludes raw payloads', async () => {
    const page = teamUsagePageSchema.parse({
      next_cursor: '',
      steps: [
        {
          id: 'step-1',
          run_id: 'run-1',
          task_id: 'task-1',
          role_key: 'planner',
          display_name: 'Current role name',
          purpose: 'planner',
          model: 'executed-model',
          reasoning_effort: 'high',
          state: 'unknown',
          settlement: 'unsettled',
          created_at: 1790899200,
          sent_at: 1790899201,
          updated_at: 1790909200,
          model_attempt: true,
          recorded_quota: 100,
          reserved_quota: 200,
          snapshot: {
            schema: 'team-usage-price/v1',
            role_key: 'planner',
            role_name: 'Historical role name',
            purpose: 'planner',
            model: 'executed-model',
            reasoning_effort: 'high',
            price_digest: 'reserved-price-sha',
            quota_per_unit: 500000,
            group: 'test',
            captured_at: 1790899190,
            price: { untrusted_private_field: 'do-not-render-this' },
          },
          usage: {
            schema: 'team-usage/v1',
            source: 'provider',
            semantic: 'openai',
            input_includes_cache: true,
            reasoning_included_in_output: true,
            tokens: {
              input: 120,
              output: 80,
              cache_read: 0,
              cache_write: null,
              reasoning: 10,
            },
            actual: true,
            raw_usage_sha256: 'white-list-sha',
            provider_usage_sha256: 'provider-sha',
            billing_price_digest: 'settled-price-sha',
            raw_usage: { private: 'do-not-render-this' },
          },
        },
      ],
    })
    const html = await render(
      createElement(TeamUsageDetails, { steps: page.steps })
    )
    for (const text of [
      'Current role name',
      'Historical role name',
      'Actual billing price digest',
      'settled-price-sha',
      'Reservation price digest',
      'reserved-price-sha',
      'Unknown',
    ]) {
      assert.ok(html.includes(text), text)
    }
    assert.doesNotMatch(html, /do-not-render-this|latency|duration/i)
    assert.equal('price' in (page.steps[0].snapshot || {}), false)
  })

  test('comparison shows matched basis and exclusions, never a zero estimate for absent coverage', async () => {
    const price = {
      schema: 'team-usage-price/v1',
      model: 'candidate-a',
      group: 'target-group-a',
      reasoning_effort: 'high',
      price_digest: 'shared-price-sha',
      quota_per_unit: 500000,
      role_key: '',
      role_name: '',
      purpose: '',
      captured_at: 1790899200,
    }
    const result: TeamUsageCompareResult = {
      team_id: 2,
      start: 1,
      end: 2,
      as_of: 1790899200,
      total_steps: 3,
      estimate_only: true,
      assumption: 'synthetic comparison',
      comparisons: [
        {
          model: 'candidate-a',
          estimated_quota: 2000000,
          source_quota: 1000000,
          difference_quota: 1000000,
          matched_steps: 2,
          excluded_steps: 1,
          exclusions: { actual_usage_missing: 1 },
          prices: [price, { ...price }, { ...price, group: 'target-group-b' }],
          components: { token_quota: 2000000 },
        },
        {
          model: 'candidate-b',
          estimated_quota: null,
          source_quota: null,
          difference_quota: null,
          matched_steps: 0,
          excluded_steps: 3,
          exclusions: { cache_measurement_missing: 3 },
          prices: [],
          components: {},
        },
      ],
    }
    const html = await render(
      createElement(TeamUsageComparisonResult, { result })
    )
    assert.match(html, /Actual charge for matched steps/)
    assert.match(html, /2 matched; 1 excluded/)
    assert.match(html, /0 matched; 3 excluded/)
    assert.match(html, /Cannot estimate/)
    assert.match(html, /does not change the ledger/)
    assert.match(html, /Required cache usage missing/)
    assert.equal(html.match(/shared-price-sha/g)?.length, 2)
    assert.equal(html.match(/target-group-a/g)?.length, 1)
    assert.equal(html.match(/target-group-b/g)?.length, 1)
    assert.equal(
      teamUsageCompareSchema.safeParse({ ...result, estimate_only: false })
        .success,
      false
    )
    assert.equal(
      teamUsageCompareSchema.safeParse({
        ...result,
        comparisons: [
          {
            ...result.comparisons[0],
            estimated_quota: Number.MAX_SAFE_INTEGER + 1,
          },
        ],
      }).success,
      false
    )
  })
})
