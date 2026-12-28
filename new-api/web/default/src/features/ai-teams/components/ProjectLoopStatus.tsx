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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { dashboardTime } from '../lib/project-dashboard'
import type { ProjectLoopDashboard } from '../lib/project-loop-contract'
import { getDashboardLoopReviews, isDashboardAccessError } from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import { DashboardError, DashboardFields, DashboardPagination } from './DashboardFields'

const labels = {
  awaiting_first_check: 'Awaiting first loop check',
  checked_bounded_scope: 'Recent observations checked',
  overdue: 'Loop check overdue',
  observation_failed: 'Loop observation failed',
  project_disabled: 'Project checks paused',
} as const
const findingLabels: Record<string, string> = {
  repeated_node_failure: 'Repeated failure at the same step',
  unchanged_failed_action_repeated: 'Failed action repeated without changed input',
  adjacent_failure_concentration: 'Failures concentrated at nearby steps',
}

export function ProjectLoopRows(props: { value: ProjectLoopDashboard }) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  return <div className='space-y-3'>
    {props.value.workflows.length === 0 && <p role='status'>{t('No workflow observations registered on this page. Coverage is not proven.')}</p>}
    {props.value.workflows.map((flow) => <article key={flow.workflow_id} className='space-y-2 rounded border p-3'>
      <h4 className='font-medium break-all'>{flow.workflow_key}</h4>
      <p role='status'>{t(labels[flow.status])}</p>
      <DashboardFields rows={[
        ['Last loop check', dashboardTime(flow.last_checked_at, i18n.language)],
        ['Last check was due', dashboardTime(flow.last_due_at, i18n.language)],
        ['Next loop check due', dashboardTime(flow.next_due_at, i18n.language)],
        ['Check delay (seconds)', flow.delay_seconds],
        ['Failure reason', flow.last_error],
      ]} />
      <p className='text-muted-foreground text-sm'>{t('Git references are reported, not independently verified. Checks do not accept tasks.')}</p>
      {flow.findings.length === 0 && <p>{t('No open issues recorded; this is not proof of complete coverage.')}</p>}
      {flow.findings.map((finding) => <details key={finding.id} className='rounded border p-2'>
        <summary className='cursor-pointer break-all'>{finding.parent_stage} · {finding.node} · {t(findingLabels[finding.code] ?? 'Workflow issue needs diagnosis')}</summary>
        <p>{t('Workflow issue needs diagnosis')}</p>
        <DashboardFields rows={[
          ['First detected', dashboardTime(finding.first_detected_at, i18n.language)],
          ['Last detected', dashboardTime(finding.last_detected_at, i18n.language)],
        ]} />
        <ul className='list-inside list-disc text-sm break-all'>{[...new Set(finding.evidence_refs)].map((ref) => <li key={ref}>{ref}</li>)}</ul>
      </details>)}
      {flow.more_findings && <p role='status'>{t('Only the first 50 issues are shown; more unresolved issues remain.')}</p>}
    </article>)}
  </div>
}

export function ProjectLoopStatus(props: { projectId: string; userId: number | undefined; enabled: boolean }) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const [pages, setPages] = useState([''])
  const cursor = pages.at(-1) ?? ''
  const query = useDashboardQuery({
    userId: props.userId, projectId: props.projectId, resource: 'loop-reviews', cursor,
    enabled: props.enabled, poll: true,
    read: (signal) => getDashboardLoopReviews(props.projectId, cursor, signal),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return <section aria-label={t('Workflow loop checks')} className='space-y-3 rounded-lg border p-4'>
    <h3 className='font-semibold'>{t('Workflow loop checks')}</h3>
    <p className='text-muted-foreground text-sm'>{t('Each workflow is checked every 30 minutes. This view only reads saved results.')}</p>
    <DashboardError error={query.error} hasData={!!value} />
    {query.isPending && props.enabled && <p role='status'>{t('Loading...')}</p>}
    {value && <ProjectLoopRows value={value} />}
    <DashboardPagination
      previous={() => setPages((old) => old.slice(0, -1))}
      next={() => { if (value?.next_cursor) setPages((old) => [...old, value.next_cursor]) }}
      hasPrevious={pages.length > 1} hasNext={!!value?.next_cursor} busy={query.isFetching || !props.enabled}
    />
  </section>
}
