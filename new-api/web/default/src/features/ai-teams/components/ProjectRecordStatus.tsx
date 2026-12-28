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
import { useTranslation } from 'react-i18next'

import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { dashboardTime } from '../lib/project-dashboard'
import {
  getDashboardRecordStatus,
  isDashboardAccessError,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import { DashboardError, DashboardFields } from './DashboardFields'

const stages = {
  waiting: 'Waiting for maintenance',
  unavailable: 'Project is not available',
  capture: 'Saving a fixed data version',
  paging: 'Paging saved facts',
  execution_index: 'Indexing execution evidence',
  preparation: 'Preparing encrypted evidence',
  publishing: 'Archiving evidence to Git',
  needs_review: 'Archive requires review',
  verified: 'Execution evidence archived',
} as const

export function ProjectRecordStatus(props: {
  projectId: string
  userId: number | undefined
  enabled: boolean
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const query = useDashboardQuery({
    userId: props.userId,
    projectId: props.projectId,
    resource: 'record-status',
    enabled: props.enabled,
    poll: true,
    read: (signal) => getDashboardRecordStatus(props.projectId, signal),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return (
    <section
      className='space-y-3 rounded-lg border p-4'
      aria-label={t('Execution evidence archive')}
    >
      <h3 className='font-semibold'>{t('Execution evidence archive')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Archive status does not change task acceptance or include all project documents.'
        )}
      </p>
      <DashboardError error={query.error} hasData={!!value} />
      {query.isPending && props.enabled && (
        <p role='status'>{t('Loading...')}</p>
      )}
      {value && (
        <>
          <p role='status'>{t(stages[value.stage])}</p>
          <DashboardFields
            rows={[
              ['Unavailable reason', value.unavailable_reason],
              ['Capture ID', value.capture_id],
              ['Data version', value.data_version],
              ['Observed at', dashboardTime(value.captured_at, i18n.language)],
              ['Saved fact pages', value.fact_pages],
              ['Saved fact rows', value.fact_rows],
              ['Execution evidence pages', value.execution_pages],
              ['Published archive steps', value.published_steps],
              ['Failure reason', value.failure_code],
              [
                'Next archive retry',
                dashboardTime(value.next_retry_at, i18n.language),
              ],
              ['Archive commit', value.git_commit],
              ['Verified at', dashboardTime(value.verified_at, i18n.language)],
              ['Previous archived capture', value.previous_verified_capture_id],
              ['Previous archived commit', value.previous_verified_commit],
            ]}
          />
          {value.project_records && (
            <CapturedRecords value={value.project_records} />
          )}
        </>
      )}
    </section>
  )
}

function CapturedRecords(props: {
  value: NonNullable<
    Awaited<ReturnType<typeof getDashboardRecordStatus>>['project_records']
  >
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const recordStages = {
    waiting: 'Waiting for maintenance',
    facts: 'Archiving captured facts',
    documents: 'Archiving captured documents',
    audit: 'Checking archive continuity',
    root: 'Publishing project archive receipt',
    verified: 'Captured project records archived',
    needs_review: 'Archive requires review',
    retry_wait: 'Waiting for archive retry',
    integrity_failed: 'Archive receipt check failed',
  } as const
  return (
    <section
      className='space-y-3 border-t pt-4'
      aria-label={t('Captured project records')}
    >
      <h4 className='font-semibold'>{t('Captured project records')}</h4>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Covers saved project facts and document bodies. Missing or undiscovered documents and task acceptance remain separate.'
        )}
      </p>
      <p role='status'>{t(recordStages[props.value.stage])}</p>
      {props.value.restoration && (
        <ProjectRestorationStatus value={props.value.restoration} />
      )}
      <DashboardFields
        rows={[
          ['Capture ID', props.value.capture_id],
          ['Versions waiting for archive', props.value.pending_captures],
          ['Versions requiring archive review', props.value.review_captures],
          ['Published archive steps', props.value.published_steps],
          ['Checked archive steps', props.value.audited_steps],
          ['Archive failures', props.value.failure_count],
          ['Failure reason', props.value.failure_code],
          [
            'Next archive retry',
            dashboardTime(props.value.next_retry_at, i18n.language),
          ],
          ['Archive commit', props.value.git_commit],
          [
            'Verified at',
            dashboardTime(props.value.verified_at, i18n.language),
          ],
          [
            'Previous archived capture',
            props.value.previous_verified_capture_id,
          ],
          ['Previous archived commit', props.value.previous_verified_commit],
          ['Previous archive check failure', props.value.previous_failure_code],
        ]}
      />
    </section>
  )
}

export function ProjectRestorationStatus(props: {
  value: NonNullable<
    NonNullable<
      Awaited<ReturnType<typeof getDashboardRecordStatus>>['project_records']
    >['restoration']
  >
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const labels = {
    pending: 'Restoration index pending',
    retry_pending: 'Restoration index retry pending',
    retry_wait: 'Waiting for restoration index retry',
    needs_review: 'Restoration index requires review',
    indexed: 'Restoration index ready',
    integrity_failed: 'Restoration index integrity failed',
  } as const
  const current = props.value.current
  return (
    <section
      className='space-y-3 rounded border p-3'
      aria-label={t('Document restoration index')}
    >
      <h5 className='font-semibold'>{t('Document restoration index')}</h5>
      <p className='text-muted-foreground text-sm'>
        {t(
          'A verified archive or ready index does not mean document bytes have been restored.'
        )}
      </p>
      <DashboardFields
        rows={[
          [
            'Versions waiting for restoration index',
            props.value.pending_versions,
          ],
          [
            'Versions requiring restoration review',
            props.value.review_versions,
          ],
        ]}
      />
      {current && (
        <>
          <p role='status'>{t(labels[current.stage])}</p>
          <DashboardFields
            rows={[
              ['Checked archive steps', current.completed_steps],
              ['Total archive steps', current.total_steps],
              ['Restoration failures', current.failure_count],
              ['Failure reason', current.failure_code],
              [
                'Next restoration retry',
                dashboardTime(current.next_retry_at, i18n.language),
              ],
            ]}
          />
        </>
      )}
      {props.value.review_items.map((item) => (
        <article className='rounded border p-2' key={item.publication_id}>
          <p>{t(labels[item.stage])}</p>
          <DashboardFields
            rows={[
              ['Capture ID', item.capture_id],
              ['Archive publication ID', item.publication_id],
              ['Review revision', item.revision],
              ['Checked archive steps', item.completed_steps],
              ['Total archive steps', item.total_steps],
              ['Restoration failures', item.failure_count],
              ['Failure reason', item.failure_code],
              [
                'Next restoration retry',
                dashboardTime(item.next_retry_at, i18n.language),
              ],
            ]}
          />
        </article>
      ))}
      {props.value.more_reviews && (
        <p role='status'>
          {t(
            'Showing the first 10 restoration issues. More unresolved versions remain.'
          )}
        </p>
      )}
    </section>
  )
}
