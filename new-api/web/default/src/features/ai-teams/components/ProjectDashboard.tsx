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

import {
  useDashboardQuery,
  useDashboardVisibility,
} from '../hooks/use-project-dashboard'
import {
  dashboardTime,
  safeRepositoryUrl,
  previousDashboardPage,
} from '../lib/project-dashboard'
import type { DashboardProject } from '../lib/project-dashboard-contract'
import {
  getDashboardProgress,
  getDashboardProjects,
  isDashboardAccessError,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import {
  DashboardError,
  DashboardFields,
  DashboardPagination,
} from './DashboardFields'
import { ProjectDocuments, ProjectEvidenceVersions } from './ProjectDocuments'
import { ProjectRecordStatus } from './ProjectRecordStatus'
import { ProjectLoopStatus } from './ProjectLoopStatus'
import { ProjectRegistration } from './ProjectRegistration'
import { ProjectRepositoryAuthorization } from './ProjectRepositoryAuthorization'
import { ProjectRoleCards } from './ProjectRoleCards'

function ProjectProgress(props: {
  project: DashboardProject
  userId: number | undefined
  enabled: boolean
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const [page, setPage] = useState({
    version: 'progress-current',
    cursors: [''],
  })
  const [documentsOpen, setDocumentsOpen] = useState(false)
  const [evidenceOpen, setEvidenceOpen] = useState(false)
  const cursor = page.cursors.at(-1) ?? ''
  const query = useDashboardQuery({
    userId: props.userId,
    projectId: props.project.project_id,
    resource: 'progress',
    version: page.version,
    cursor,
    enabled: props.enabled && props.project.board_available,
    poll: true,
    read: (signal) =>
      getDashboardProgress(
        props.project.project_id,
        page.version,
        cursor,
        signal
      ),
  })
  const value =
    isDashboardAccessError(query.error) || !props.project.board_available
      ? undefined
      : query.data
  const repositoryLink = safeRepositoryUrl(value?.repository?.remote_url)
  return (
    <section className='min-w-0 space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h2 className='text-xl font-semibold'>{props.project.project_name}</h2>
        <Button
          type='button'
          variant='outline'
          disabled={!props.enabled || query.isFetching}
          onClick={() => {
            if (page.version !== 'progress-current') {
              setPage({ version: 'progress-current', cursors: [''] })
            } else void query.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      <ProjectRepositoryAuthorization
        project={props.project}
        userId={props.userId}
        enabled={props.enabled}
      />
      <DashboardError error={query.error} hasData={!!value} />
      {!props.project.board_available && (
        <p>
          {t('Project is not available')}:{' '}
          {props.project.unavailable_reason ?? t('Unknown')}
        </p>
      )}
      {props.project.board_available && query.isPending && (
        <p role='status'>{t('Loading...')}</p>
      )}
      {value && (
        <>
          {value.page_scope === 'task_page' && (
            <p>
              {t(
                'Tasks are paged. Role totals include all tasks in this saved version.'
              )}
            </p>
          )}
          {value.progress.percent != null && (
            <progress
              className='h-3 w-full'
              max={100}
              value={value.progress.percent}
              aria-label={t('Acceptance')}
            />
          )}
          <DashboardFields
            rows={[
              ['Accepted', value.progress.accepted],
              ['Required', value.progress.total],
              [
                'Acceptance',
                value.progress.percent == null
                  ? null
                  : `${value.progress.percent}%`,
              ],
            ]}
          />
          <details className='rounded border p-4'>
            <summary className='cursor-pointer font-medium'>
              {t('Version and repository details')}
            </summary>
            <div className='mt-3 space-y-3'>
              <DashboardFields
                rows={[
                  ['Data version', value.data_version],
                  [
                    'Observed at',
                    dashboardTime(value.observed_at, i18n.language),
                  ],
                  ['Freshness', value.freshness],
                  ['Baseline', value.progress.baseline_version],
                  ['Basis', value.progress.basis],
                  ['Archive state', value.archive?.state],
                  ['Archive commit', value.archive?.git_commit],
                  ['Manifest SHA256', value.archive?.manifest_sha256],
                  [
                    'Verified at',
                    dashboardTime(
                      value.archive?.verified_at ?? null,
                      i18n.language
                    ),
                  ],
                  ['Repository', value.repository?.repository_id],
                  ['Branch', value.repository?.branch],
                  ['Verified commit', value.repository?.verified_commit],
                ]}
              />
              {repositoryLink && (
                <a
                  href={repositoryLink}
                  target='_blank'
                  rel='noopener noreferrer'
                  className='text-primary break-all underline'
                >
                  {t('Repository')}: {repositoryLink}
                </a>
              )}
            </div>
          </details>
          {value.coverage_gaps.length > 0 && (
            <p className='text-amber-700 dark:text-amber-400'>
              {t('Coverage gaps')}: {value.coverage_gaps.join(', ')}
            </p>
          )}
          {!value.board_available && (
            <p>
              {t('Project is not available')}:{' '}
              {value.unavailable_reason ?? t('Unknown')}
            </p>
          )}
          {value.board_available && (
            <>
              <ProjectRoleCards
                value={value}
                userId={props.userId}
                enabled={props.enabled}
              />
              <DashboardPagination
                busy={query.isFetching}
                hasPrevious={page.cursors.length > 1}
                hasNext={!!value.next_cursor}
                previous={() => setPage(previousDashboardPage)}
                next={() => {
                  const next = value.next_cursor
                  if (next) {
                    setPage((current) => ({
                      version: value.data_version,
                      cursors: [...current.cursors, next],
                    }))
                  }
                }}
              />
              <details
                className='rounded border p-4'
                onToggle={(event) => setDocumentsOpen(event.currentTarget.open)}
              >
                <summary className='cursor-pointer font-medium'>
                  {t('Project documents')}
                </summary>
                {documentsOpen && (
                  <div className='mt-3'>
                    <ProjectDocuments
                      key={value.data_version}
                      userId={props.userId}
                      projectId={value.project_id}
                      version={value.data_version}
                      enabled={props.enabled}
                    />
                  </div>
                )}
              </details>
              <details
                className='rounded border p-4'
                onToggle={(event) => setEvidenceOpen(event.currentTarget.open)}
              >
                <summary className='cursor-pointer font-medium'>
                  {t('Evidence versions')}
                </summary>
                {evidenceOpen && (
                  <div className='mt-3'>
                    <ProjectEvidenceVersions
                      key={value.data_version}
                      userId={props.userId}
                      projectId={value.project_id}
                      version={value.data_version}
                      enabled={props.enabled}
                    />
                  </div>
                )}
              </details>
            </>
          )}
        </>
      )}
      {props.project.board_available && (
        <ProjectLoopStatus
          key={`${props.userId}:${props.project.project_id}`}
          projectId={props.project.project_id}
          userId={props.userId}
          enabled={props.enabled}
        />
      )}
      {props.project.board_available && (
        <details className='rounded border p-4'>
          <summary className='cursor-pointer font-medium'>
            {t('Archive diagnostics')}
          </summary>
          <div className='mt-3'>
            <ProjectRecordStatus
              projectId={props.project.project_id}
              userId={props.userId}
              enabled={props.enabled}
            />
          </div>
        </details>
      )}
    </section>
  )
}

export function ProjectDashboard(props: {
  active: boolean
  userId: number | undefined
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const visibility = useDashboardVisibility(props.active, props.userId)
  const [cursors, setCursors] = useState([''])
  const [selected, setSelected] = useState<DashboardProject | null>(null)
  const [registeredId, setRegisteredId] = useState('')
  const cursor = cursors.at(-1) ?? ''
  const query = useDashboardQuery({
    userId: props.userId,
    resource: 'projects',
    cursor,
    enabled: visibility.enabled,
    poll: true,
    read: (signal) => getDashboardProjects(cursor, signal),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  const selectedProject =
    value?.items.find(
      (item) => item.project_id === (registeredId || selected?.project_id)
    ) ?? selected
  return (
    <div className='space-y-4'>
      <ProjectRegistration
        userId={props.userId}
        enabled={visibility.enabled}
        registered={(projectId) => {
          setCursors([''])
          setRegisteredId(projectId)
        }}
      />
      <p className='text-muted-foreground'>
        {t(
          'Progress refresh only reads data; repository authorization is a separate action.'
        )}
      </p>
      {!visibility.online && (
        <p role='status'>{t('Updates paused while offline.')}</p>
      )}
      <DashboardError error={query.error} hasData={!!value} />
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      <div className='grid items-start gap-6 xl:grid-cols-[minmax(14rem,19rem)_1fr]'>
        <aside className='space-y-3' aria-label={t('Project list')}>
          <Button
            type='button'
            variant='outline'
            disabled={!visibility.enabled || query.isFetching}
            onClick={() => {
              void query.refetch()
            }}
          >
            {t('Refresh')}
          </Button>
          {value?.items.length === 0 && <p>{t('No projects received')}</p>}
          {value?.items.map((project) => (
            <div
              key={project.project_id}
              className='space-y-2 rounded border p-3'
            >
              <Button
                type='button'
                variant={
                  selected?.project_id === project.project_id
                    ? 'secondary'
                    : 'outline'
                }
                className='h-auto w-full justify-start text-left break-words whitespace-normal'
                aria-pressed={selected?.project_id === project.project_id}
                onClick={() => {
                  setRegisteredId('')
                  setSelected(project)
                }}
              >
                {project.project_name || project.project_id}
              </Button>
              <DashboardFields
                rows={[
                  ['Team enabled', String(project.team_enabled)],
                  ['Pending reviews', project.pending_review_count],
                  [
                    'Last business progress',
                    dashboardTime(
                      project.last_business_progress_at,
                      i18n.language
                    ),
                  ],
                  ['Data version', project.latest_data_version],
                  ['Repository', project.repository?.state],
                ]}
              />
              {!project.board_available && (
                <p>
                  {t('Project is not available')}:{' '}
                  {project.unavailable_reason ?? t('Unknown')}
                </p>
              )}
            </div>
          ))}
          <DashboardPagination
            busy={query.isFetching}
            hasPrevious={cursors.length > 1}
            hasNext={!!value?.next_cursor}
            previous={() => setCursors((items) => items.slice(0, -1))}
            next={() => {
              const next = value?.next_cursor
              if (next) setCursors((items) => [...items, next])
            }}
          />
        </aside>
        {selectedProject && !isDashboardAccessError(query.error) ? (
          <ProjectProgress
            key={selectedProject.project_id}
            project={selectedProject}
            userId={props.userId}
            enabled={visibility.enabled}
          />
        ) : (
          <p>{t('Select a project')}</p>
        )}
      </div>
    </div>
  )
}
