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
import { Button } from '@/components/ui/button'
import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { getDashboardRoleActivity, isDashboardAccessError } from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import type { RoleActivityKind, RoleActivityItem } from '../lib/role-activity-contract'
import { DashboardError, DashboardPagination, DashboardTimestamp } from './DashboardFields'

export function RoleActivityItems(props: {items: RoleActivityItem[]; kind?: RoleActivityKind}) {
  const {t} = useTranslation(dashboardTranslationNamespace)
  const stateLabel = (state: string) => {
    if ((props.kind ?? 'results') === 'results') {
      return ({accepted: 'Result recorded', proposed: 'Result awaiting validation', locally_committed: 'Result saved locally', needs_revision: 'Result needs revision'} as Record<string,string>)[state] ?? state
    }
    return state === 'accepted' ? 'Dispatch accepted' : state
  }
  return <ol className='space-y-2'>{props.items.map(item => <li key={item.id} className='space-y-1 rounded bg-muted/40 p-2 text-sm'>
    <p>{t('Task')}: {item.task_id} · {t(stateLabel(item.state))}</p>
    {item.summary && <p className='whitespace-pre-wrap break-words'>{item.summary}</p>}
    {item.recipient && <p>{t('Target role')}: {t(item.recipient)}</p>}
    {item.next_action && <p>{t('Next action')}: {item.next_action}</p>}
    <p className='text-muted-foreground text-xs'>{t('Updated')}: <DashboardTimestamp value={item.updated_at}/></p>
    {item.files.map(file => <p key={`${file.artifact_ref}:${file.digest}`} className='break-all'>{t('Submitted file reference')}: {file.artifact_ref} · {t(file.status)}</p>)}
  </li>)}</ol>
}

export function ProjectRoleActivity(props: {userId: number | undefined; projectId: string; runId: string; roleKey: string; enabled: boolean}) {
  const {t} = useTranslation(dashboardTranslationNamespace)
  const [page, setPage] = useState<{kind: RoleActivityKind; cursors: string[]}>({kind: 'results', cursors: ['']})
  const cursor = page.cursors.at(-1) ?? ''
  const query = useDashboardQuery({userId: props.userId, projectId: props.projectId,
    resource: `role-activity:${props.runId}:${props.roleKey}:${page.kind}`, version: 'live-role-activity/v1', cursor,
    enabled: props.enabled && !!props.runId, poll: cursor === '',
    read: signal => getDashboardRoleActivity(props.projectId, props.runId, props.roleKey, page.kind, cursor, signal)})
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return <section className='space-y-2 rounded border p-3' aria-label={t('Recent role activity')}>
    <h4 className='font-medium'>{t('Recent role activity')}</h4>
    <p className='text-muted-foreground text-xs'>{t('Live ledger; separate from the saved progress version.')}</p>
    <div className='flex flex-wrap gap-1'>
      {(['results', 'problems', 'dispatches', 'dispatch_history'] as const).map(kind => <Button key={kind} size='sm' variant={page.kind === kind ? 'default' : 'outline'} aria-pressed={page.kind === kind} onClick={() => setPage({kind, cursors: ['']})}>{t({results: 'Role results and files', problems: 'Role problems', dispatches: 'Role dispatch messages', dispatch_history: 'Dispatch history'}[kind])}</Button>)}
    </div>
    <DashboardError error={query.error} hasData={!!value}/>
    {query.isPending && props.runId && <p role='status'>{t('Loading...')}</p>}
    {value && <>
      <p className='text-muted-foreground text-xs'>{t('Observed at')}: <DashboardTimestamp value={value.observed_at}/></p>
      {value.coverage_gaps.length > 0 && <p role='status'>{t('Coverage gaps')}: {value.coverage_gaps.join(', ')}</p>}
      {value.items.length === 0 && <p>{t('No records received')}</p>}
      <RoleActivityItems items={value.items} kind={page.kind}/>
      <p className='text-muted-foreground text-xs'>{t('Submission is not acceptance. Open task details for verified files and Git evidence.')}</p>
      <DashboardPagination busy={query.isFetching} hasPrevious={page.cursors.length > 1} hasNext={!!value.next_cursor}
        previous={() => setPage(p => ({...p, cursors: p.cursors.slice(0, -1)}))}
        next={() => {const next=value.next_cursor; if(next) setPage(p => ({...p, cursors: [...p.cursors, next]}))}}/>
    </>}
  </section>
}
