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

import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

import {
  dashboardDuration,
  dashboardReviewLabel,
  dashboardTaskDepth,
  dashboardTime,
} from '../lib/project-dashboard'
import type {
  DashboardProgress,
  DashboardTask,
} from '../lib/project-dashboard-contract'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import { DashboardFields } from './DashboardFields'
import { DashboardTaskDetails } from './DashboardTaskDetails'
import { ProjectRoleActivity } from './ProjectRoleActivity'

function ProjectTask(props: {
  task: DashboardTask
  userId: number | undefined
  projectId: string
  version: string
  enabled: boolean
  parents: Map<string, string | null>
}) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const [open, setOpen] = useState(false)
  const task = props.task
  const depth = dashboardTaskDepth(task.task_id, props.parents)
  return (
    <details
      className='rounded border p-3'
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className='cursor-pointer break-words'>
        {depth.depth > 0 && (
          <span aria-hidden='true'>
            {'↳ '.repeat(Math.min(depth.depth, 4))}
          </span>
        )}
        {task.title || task.task_key} · {t(task.state)}
      </summary>
      <div className='mt-3 space-y-3'>
        {depth.cycle && <p role='alert'>{t('Task relationship cycle')}</p>}
        {depth.missingParent && <p>{t('Parent is outside this page')}</p>}
        <DashboardFields
          rows={[
            ['Task', task.task_id],
            ['Run', task.run_id],
            ['Plan version', task.plan_version],
            ['Parent task', task.parent_task_id],
            ['Task lineage', task.task_lineage_id],
            ['Attempts', task.attempt_count],
            ['Acceptance', task.acceptance_state],
            ['Waiting reason', task.waiting_reason],
            ['Next action', task.next_action],
            ['Result digest', task.result_digest],
            ['Started', dashboardTime(task.timing.started_at, i18n.language)],
            ['Ended', dashboardTime(task.timing.ended_at, i18n.language)],
            [
              'Current attempt started',
              dashboardTime(
                task.timing.current_attempt_started_at,
                i18n.language
              ),
            ],
            ['Wall time', dashboardDuration(task.timing.wall_seconds)],
            ['Active time', dashboardDuration(task.timing.active_seconds)],
            [
              'Current attempt time',
              dashboardDuration(task.timing.current_attempt_seconds),
            ],
            [
              'No-result time',
              dashboardDuration(task.timing.no_result_seconds),
            ],
            ['Timing evidence', task.timing.status],
            [
              'Expert review',
              dashboardReviewLabel(
                task.timing.no_result_seconds,
                task.review?.state ?? null
              ),
            ],
          ]}
        />
        <p className='text-muted-foreground text-xs'>
          {t('Time format: hours:minutes:seconds')}
        </p>
        {task.review && (
          <DashboardFields
            rows={[
              ['Review episode', task.review.episode_id],
              [
                'Detected at',
                dashboardTime(task.review.detected_at, i18n.language),
              ],
              ['Neighboring tasks', task.review.neighbor_task_ids.join(', ')],
              ['Expert conclusion', task.review.summary],
              ['Disposition', task.review.disposition],
            ]}
          />
        )}
        {open && (
          <DashboardTaskDetails
            key={`${task.task_id}:${props.version}`}
            userId={props.userId}
            projectId={props.projectId}
            taskId={task.task_id}
            version={props.version}
            enabled={props.enabled}
          />
        )}
      </div>
    </details>
  )
}

export function ProjectRoleCards(props: {
  value: DashboardProgress
  userId: number | undefined
  enabled: boolean
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const parents = new Map(
    props.value.roles.flatMap((role) =>
      role.tasks.map((task) => [task.task_id, task.parent_task_id] as const)
    )
  )
  if (props.value.roles.length === 0) {
    return <p>{t('No participating roles received')}</p>
  }
  return (
    <div className='grid items-start gap-4 lg:grid-cols-2 2xl:grid-cols-3'>
      {props.value.roles.map((role) => (
        <Card key={`${role.run_id}:${role.role_key}`}>
          <CardHeader>
            <CardTitle>
              {role.display_name || role.role_key} · {t(role.state)}
            </CardTitle>
          </CardHeader>
          <CardContent className='space-y-3'>
            <ProjectRoleActivity userId={props.userId} projectId={props.value.project_id} runId={role.run_id} roleKey={role.role_key} enabled={props.enabled}/>
            <DashboardFields
              rows={[
                ['Run', role.run_id],
                ['Tasks', role.counts.tasks],
                ['Delivered', role.counts.delivered],
                ['Accepted', role.counts.accepted],
                ['Waiting', role.counts.waiting],
                ['Failed', role.counts.failed],
                [
                  role.current_tasks_scope === 'page'
                    ? 'Current tasks on this page'
                    : 'Current tasks',
                  role.current_task_ids.join(', '),
                ],
              ]}
            />
            {role.tasks.map((task) => (
              <ProjectTask
                key={task.task_id}
                task={task}
                userId={props.userId}
                projectId={props.value.project_id}
                version={props.value.data_version}
                enabled={props.enabled}
                parents={parents}
              />
            ))}
          </CardContent>
        </Card>
      ))}
    </div>
  )
}
