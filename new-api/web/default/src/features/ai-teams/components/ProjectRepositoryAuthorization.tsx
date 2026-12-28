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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { dashboardNamespace } from '../lib/project-dashboard'
import type { DashboardProject } from '../lib/project-dashboard-contract'
import {
  bindDashboardRepository,
  DashboardReadError,
  getDashboardRepositoryChoices,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import { DashboardError, DashboardFields } from './DashboardFields'

export function ProjectRepositoryAuthorization(props: {
  project: DashboardProject
  userId: number | undefined
  enabled: boolean
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const client = useQueryClient()
  const selectId = useId()
  const [open, setOpen] = useState(!props.project.board_available)
  const [repositoryId, setRepositoryId] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  const [aiEnabled, setAIEnabled] = useState(props.project.team_enabled)
  const pending = useRef(false)
  const controller = useRef<AbortController | null>(null)
  useEffect(() => () => controller.current?.abort(), [])
  useEffect(
    () => setConfirmed(false),
    [props.project.repository?.revision, props.project.team_enabled]
  )
  const choices = useDashboardQuery({
    userId: props.userId,
    resource: 'repository-choices',
    enabled: props.enabled && open,
    read: getDashboardRepositoryChoices,
  })
  const choice = choices.data?.items.find(
    (item) => item.repository_id === repositoryId
  )
  const mutation = useMutation({
    mutationKey: [
      'team-project-repository-authorization',
      props.userId,
      props.project.project_id,
    ],
    retry: false,
    mutationFn: async () => {
      if (!choice?.credential_loader_configured || !confirmed) {
        throw new DashboardReadError(
          400,
          'Explicit repository authorization is required.'
        )
      }
      controller.current = new AbortController()
      return bindDashboardRepository(
        props.project.project_id,
        {
          repository_id: choice.repository_id,
          expected_revision: props.project.repository?.revision ?? 0,
          confirm_repository_authorization: confirmed,
          ai_enabled: aiEnabled,
        },
        controller.current.signal
      )
    },
    onSuccess: async () => {
      setConfirmed(false)
      await client.invalidateQueries({
        queryKey: [dashboardNamespace, props.userId],
      })
    },
  })
  let errorLabel =
    'Authorization result must be checked by refreshing the project.'
  if (
    mutation.error instanceof DashboardReadError &&
    mutation.error.status === 409
  ) {
    errorLabel = 'Repository binding changed. Refresh before authorizing again.'
  }
  return (
    <details
      open={open}
      className='rounded border p-4'
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className='cursor-pointer font-medium'>
        {t('Authorize a project repository')}
      </summary>
      <div className='mt-3 space-y-3'>
        <p className='text-muted-foreground'>
          {t(
            'A default repository still requires your authorization. Binding does not verify a connection or start execution.'
          )}
        </p>
        <DashboardError error={choices.error} />
        {choices.isPending && <p role='status'>{t('Loading...')}</p>}
        {choices.data?.items.length === 0 && (
          <p>
            {t('No private repository has been provided for this account.')}
          </p>
        )}
        <label htmlFor={selectId} className='block font-medium'>
          {t('Repository')}
        </label>
        <select
          id={selectId}
          className='bg-background w-full rounded border p-2'
          value={repositoryId}
          disabled={mutation.isPending || !props.enabled || choices.isError}
          onChange={(event) => {
            setRepositoryId(event.target.value)
            setConfirmed(false)
            mutation.reset()
          }}
        >
          <option value=''>{t('Select a repository')}</option>
          {choices.data?.items.map((item) => (
            <option
              key={item.repository_id}
              value={item.repository_id}
              disabled={!item.credential_loader_configured}
            >
              {item.repository_id}
              {item.default ? ` · ${t('Default repository')}` : ''}
              {!item.credential_loader_configured
                ? ` · ${t('Connection credentials are not configured')}`
                : ''}
            </option>
          ))}
        </select>
        {choice && (
          <DashboardFields
            rows={[
              ['Repository', choice.remote_url],
              ['Branch', choice.branch],
            ]}
          />
        )}
        <label className='flex items-start gap-2'>
          <input
            type='checkbox'
            checked={confirmed}
            disabled={
              !choice?.credential_loader_configured || mutation.isPending
            }
            onChange={(event) => setConfirmed(event.target.checked)}
          />
          <span>
            {t(
              'I authorize this private repository for this project’s documents and evidence.'
            )}
          </span>
        </label>
        <label className='flex items-start gap-2'>
          <input
            type='checkbox'
            checked={aiEnabled}
            disabled={mutation.isPending}
            onChange={(event) => setAIEnabled(event.target.checked)}
          />
          <span>
            {t(
              'Enable the AI team for this project. Global execution controls remain in effect.'
            )}
          </span>
        </label>
        <Button
          type='button'
          disabled={
            !props.enabled ||
            !choice?.credential_loader_configured ||
            !confirmed ||
            choices.isError ||
            mutation.isPending
          }
          onClick={async () => {
            if (pending.current) return
            pending.current = true
            try {
              await mutation.mutateAsync()
            } catch {
              /* The exact outcome is shown below; never auto-retry a write. */
            } finally {
              pending.current = false
            }
          }}
        >
          {t('Authorize and bind repository')}
        </Button>
        {mutation.isError && (
          <p role='alert' className='text-destructive'>
            {t(errorLabel)}
          </p>
        )}
        {mutation.isSuccess && (
          <p role='status'>
            {t(
              'Authorization recorded. Connection and archive verification are separate.'
            )}
          </p>
        )}
      </div>
    </details>
  )
}
