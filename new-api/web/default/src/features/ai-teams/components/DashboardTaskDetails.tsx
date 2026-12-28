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
import {
  getDashboardTask,
  isDashboardAccessError,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import {
  DashboardError,
  DashboardEvidenceRows,
  DashboardFields,
  DashboardPagination,
  DashboardTimestamp,
} from './DashboardFields'
import { DashboardDocumentItem } from './ProjectDocuments'

export function DashboardTaskDetails(props: {
  userId: number | undefined
  projectId: string
  taskId: string
  version: string
  enabled: boolean
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const [cursors, setCursors] = useState([''])
  const cursor = cursors.at(-1) ?? ''
  const query = useDashboardQuery({
    ...props,
    resource: `task:${props.taskId}`,
    cursor,
    read: (signal) =>
      getDashboardTask(
        props.projectId,
        props.taskId,
        props.version,
        cursor,
        signal
      ),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return (
    <div className='space-y-4 border-t pt-3'>
      <DashboardError error={query.error} hasData={!!value} />
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      {value && (
        <>
          {value.coverage_gaps.length > 0 && (
            <p className='text-amber-700 dark:text-amber-400'>
              {t('Coverage gaps')}: {value.coverage_gaps.join(', ')}
            </p>
          )}
          {(['dependencies', 'children', 'replaces'] as const).map((kind) => (
            <section key={kind}>
              <h4 className='font-medium'>
                {t(
                  {
                    dependencies: 'Dependencies',
                    children: 'Children',
                    replaces: 'Replaces',
                  }[kind]
                )}
              </h4>
              {value[kind].length === 0 && <p>{t('No records received')}</p>}
              <ul className='space-y-1'>
                {value[kind].map((item) => (
                  <li
                    key={`${item.run_id}:${item.task_id}`}
                    className='break-all'
                  >
                    {item.task_key} · {item.task_id} · {t(item.state)} (
                    {t('Run')}: {item.run_id})
                  </li>
                ))}
              </ul>
            </section>
          ))}
          <section>
            <h4 className='font-medium'>{t('Events')}</h4>
            <ol className='space-y-1'>
              {value.events.map((event) => (
                <li key={event.id}>
                  #{event.sequence} {event.kind} ·{' '}
                  <DashboardTimestamp value={event.created_at} />
                </li>
              ))}
            </ol>
            {value.events.length === 0 && <p>{t('No records received')}</p>}
          </section>
          <section className='space-y-2'>
            <h4 className='font-medium'>{t('Expert feedback')}</h4>
            {value.expert_feedback.length === 0 && (
              <p>{t('No records received')}</p>
            )}
            {value.expert_feedback.map((feedback) => (
              <details key={feedback.id} className='rounded border p-2'>
                <summary className='cursor-pointer'>
                  {t(feedback.kind)} · {t(feedback.state)}
                </summary>
                <DashboardFields
                  rows={[
                    ['Task', feedback.task_id],
                    ['Expert conclusion', feedback.summary],
                    ['Disposition', feedback.disposition],
                    ['Receipt reference', feedback.result_ref],
                  ]}
                />
              </details>
            ))}
          </section>
          <section>
            <h4 className='mb-2 font-medium'>{t('Evidence')}</h4>
            <DashboardEvidenceRows items={value.evidence} />
          </section>
          <section className='space-y-2'>
            <h4 className='font-medium'>{t('Project documents')}</h4>
            {value.documents.length === 0 && <p>{t('No records received')}</p>}
            {value.documents.map((document) => (
              <DashboardDocumentItem
                key={document.version_id}
                userId={props.userId}
                projectId={props.projectId}
                document={document}
                version={props.version}
                enabled={props.enabled}
              />
            ))}
          </section>
          <DashboardPagination
            busy={query.isFetching}
            hasPrevious={cursors.length > 1}
            hasNext={!!value.next_cursor}
            previous={() => setCursors((items) => items.slice(0, -1))}
            next={() => {
              const next = value.next_cursor
              if (next) setCursors((items) => [...items, next])
            }}
          />
        </>
      )}
    </div>
  )
}
