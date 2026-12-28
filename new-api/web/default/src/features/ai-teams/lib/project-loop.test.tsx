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
import { test } from 'node:test'
import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'
import { api } from '@/lib/api'
import { ProjectLoopRows } from '../components/ProjectLoopStatus'
import { getDashboardLoopReviews } from '../project-dashboard-api'
import { projectLoopSchema, type ProjectLoopDashboard } from './project-loop-contract'

const empty: ProjectLoopDashboard = { project_id: 'project-a', observed_at: 400, next_cursor: '', execution_authority: false, workflows: [] }

test('loop view distinguishes absent coverage and overdue unresolved findings', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', fallbackLng: 'en', resources: {} })
  const render = (value: ProjectLoopDashboard) => renderToStaticMarkup(<I18nextProvider i18n={i18n}><ProjectLoopRows value={value} /></I18nextProvider>)
  assert.match(render(empty), /Coverage is not proven/)
  const value: ProjectLoopDashboard = { ...empty, workflows: [{
    workflow_id: 'flow-a', workflow_key: '<script>not HTML</script>', status: 'overdue',
    last_checked_at: 0, next_due_at: 300, last_due_at: 0, delay_seconds: 0,
    evidence_status: 'reported_git_references_not_independently_verified', more_findings: true,
    findings: [{ id: 'finding', parent_stage: 'release', node: 'install', code: 'repeated_node_failure', state: 'diagnosis_required', first_detected_at: 100, last_detected_at: 200, evidence_refs: ['docs/evidence.json'] }],
  }] }
  const html = render(value)
  assert.match(html, /Loop check overdue/)
  assert.match(html, /Repeated failure at the same step/)
  assert.match(html, /not independently verified/)
  assert.match(html, /more unresolved issues remain/)
  assert.doesNotMatch(html, /<script>/)
})

test('loop contract rejects invented healthy states and execution authority', () => {
  assert.equal(projectLoopSchema.safeParse({ ...empty, execution_authority: true }).success, false)
  assert.equal(projectLoopSchema.safeParse({ ...empty, workflows: [{ status: 'healthy' }] }).success, false)
})

test('loop reader rejects mismatched projects and encodes scoped pagination', async () => {
  const original = api.get
  const signal = new AbortController().signal
  let path: unknown
  let params: unknown
  api.get = (async (url, config) => {
    path = url
    params = config?.params
    return { data: { success: true, data: empty } }
  }) as typeof api.get
  try {
    await assert.rejects(getDashboardLoopReviews('project/other', 'after-a', signal), /Project data changed/)
    assert.equal(path, '/api/team/dashboard/projects/project%2Fother/loop-reviews')
    assert.deepEqual(params, { cursor: 'after-a' })
    assert.deepEqual(await getDashboardLoopReviews('project-a', '', signal), empty)
  } finally { api.get = original }
})
