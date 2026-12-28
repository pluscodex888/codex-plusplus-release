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

import { Button } from '@/components/ui/button'

import { dashboardTime } from '../lib/project-dashboard'
import type { DashboardEvidence } from '../lib/project-dashboard-contract'
import {
  DashboardReadError,
  isDashboardAccessError,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'

export function DashboardFields(props: {
  rows: [string, string | number | null | undefined][]
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  return (
    <dl className='grid grid-cols-[minmax(6rem,auto)_1fr] gap-x-3 gap-y-1 text-sm'>
      {props.rows.map(([label, value]) => (
        <div key={label} className='contents'>
          <dt className='text-muted-foreground'>{t(label)}</dt>
          <dd className='min-w-0 break-all whitespace-pre-wrap'>
            {value == null || value === '' ? t('Unknown') : t(String(value))}
          </dd>
        </div>
      ))}
    </dl>
  )
}

export function DashboardError(props: { error: unknown; hasData?: boolean }) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  if (!props.error) return null
  let label = props.hasData
    ? 'Update failed; previous data is not current.'
    : 'Unable to read project data.'
  if (isDashboardAccessError(props.error)) {
    label = 'Project access is no longer available.'
  }
  if (props.error instanceof DashboardReadError && props.error.status === 409) {
    label = 'Snapshot changed; refresh this project.'
    if (props.error.code === 'team_dashboard_capture_pending') {
      label =
        'Project data is waiting for server maintenance. Retry after the saved version is ready.'
    }
    if (props.error.code === 'team_document_capture_pending') {
      label =
        'Documents are waiting for server maintenance. Retry after the saved version is ready.'
    }
  }
  return (
    <p role='alert' className='text-destructive'>
      {t(label)}
    </p>
  )
}

export function DashboardPagination(props: {
  previous: () => void
  next: () => void
  hasPrevious: boolean
  hasNext: boolean
  busy: boolean
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  return (
    <div className='flex gap-2'>
      <Button
        type='button'
        variant='outline'
        disabled={!props.hasPrevious || props.busy}
        onClick={props.previous}
      >
        {t('Previous page')}
      </Button>
      <Button
        type='button'
        variant='outline'
        disabled={!props.hasNext || props.busy}
        onClick={props.next}
      >
        {t('Next page')}
      </Button>
    </div>
  )
}

export function DashboardEvidenceRows(props: { items: DashboardEvidence[] }) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  return (
    <div className='space-y-3'>
      {props.items.length === 0 && <p>{t('No records received')}</p>}
      {props.items.map((item) => (
        <details key={item.evidence_id} className='rounded border p-3'>
          <summary className='cursor-pointer break-all'>
            {item.relative_git_path || item.evidence_id} ·{' '}
            {t(item.availability)}
          </summary>
          <DashboardFields
            rows={[
              ['Evidence', item.evidence_id],
              ['Kind', item.source_kind],
              ['Source ID', item.source_id],
              ['Version ID', item.source_version],
              ['Content SHA256', item.content_sha256],
              ['Bytes', item.bytes],
              ['Logical path', item.relative_git_path],
              ['Archive commit', item.git_commit],
              ['Verified reference', item.git_remote_ref],
              ['Git ciphertext SHA256', item.git_sha256],
              [
                'Verified at',
                dashboardTime(item.git_verified_at ?? null, i18n.language),
              ],
              ['Availability', item.availability],
              ['Upload script', item.uploader_script],
              ['Deletion script', item.deletion_script],
              ['Receipt reference', item.receipt_ref],
            ]}
          />
        </details>
      ))}
    </div>
  )
}

export function DashboardTimestamp(props: { value: number | null }) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  return (
    <span>{dashboardTime(props.value, i18n.language) ?? t('Unknown')}</span>
  )
}
