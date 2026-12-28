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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { listTeamTemplates } from '../api'
import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { dashboardNamespace } from '../lib/project-dashboard'
import {
  getDashboardRepositoryChoices,
  registerDashboardProject,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import { DashboardError } from './DashboardFields'

const schema = z.object({
  display_name: z.string().trim().min(1).max(128),
  template_key: z.string().min(1),
  repository_id: z.string().min(1),
  confirm_repository_authorization: z.boolean().refine((value) => value),
})

export function ProjectRegistration(props: {
  userId: number | undefined
  enabled: boolean
  registered: (projectId: string) => void
}) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const prefix = useId()
  const client = useQueryClient()
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      display_name: '',
      template_key: '',
      repository_id: '',
      confirm_repository_authorization: false,
    },
  })
  const templates = useQuery({
    queryKey: ['team-project-registration-templates', props.userId],
    queryFn: listTeamTemplates,
    enabled: props.enabled,
    retry: false,
  })
  const repositories = useDashboardQuery({
    userId: props.userId,
    resource: 'repository-choices',
    enabled: props.enabled,
    read: getDashboardRepositoryChoices,
  })
  const mutation = useMutation({
    mutationKey: ['team-project-registration', props.userId],
    mutationFn: registerDashboardProject,
    retry: false,
    onSuccess: async (result) => {
      await client.invalidateQueries({
        queryKey: [dashboardNamespace, props.userId],
      })
      props.registered(result.project_id)
      form.reset()
    },
  })
  return (
    <details className='rounded border p-4'>
      <summary className='cursor-pointer font-medium'>
        {t('Register a project')}
      </summary>
      <form
        className='mt-3 max-w-xl space-y-3'
        onSubmit={form.handleSubmit((input) => {
          if (props.enabled && !mutation.isPending) mutation.mutate(input)
        })}
      >
        <p>
          {t(
            'Register your project and authorize its repository. This does not start AI execution or create task progress.'
          )}
        </p>
        <DashboardError error={templates.error ?? repositories.error} />
        <fieldset
          disabled={!props.enabled || mutation.isPending}
          className='space-y-3'
        >
          <label htmlFor={`${prefix}-name`} className='block'>
            {t('Project name')}
          </label>
          <Input
            id={`${prefix}-name`}
            maxLength={128}
            required
            {...form.register('display_name')}
          />
          <label htmlFor={`${prefix}-template`} className='block'>
            {t('Team template')}
          </label>
          <select
            id={`${prefix}-template`}
            required
            className='bg-background w-full rounded border p-2'
            {...form.register('template_key')}
          >
            <option value=''>{t('Select a team template')}</option>
            {templates.data
              ?.filter((template) => template.enabled)
              .map((template) => (
                <option
                  key={template.template_key}
                  value={template.template_key}
                >
                  {template.name}
                </option>
              ))}
          </select>
          <label htmlFor={`${prefix}-repository`} className='block'>
            {t('Repository')}
          </label>
          <select
            id={`${prefix}-repository`}
            required
            className='bg-background w-full rounded border p-2'
            {...form.register('repository_id', {
              onChange: () =>
                form.setValue('confirm_repository_authorization', false),
            })}
          >
            <option value=''>{t('Select a repository')}</option>
            {repositories.data?.items.map((item) => (
              <option
                key={item.repository_id}
                value={item.repository_id}
                disabled={!item.credential_loader_configured}
              >
                {item.remote_url} · {item.branch}
              </option>
            ))}
          </select>
          <label className='flex items-start gap-2'>
            <input
              type='checkbox'
              required
              {...form.register('confirm_repository_authorization')}
            />
            {t(
              'Authorize this project to use the selected private repository and AI team.'
            )}
          </label>
          {Object.keys(form.formState.errors).length > 0 && (
            <p role='alert'>
              {t(
                'Complete the project name, template and repository authorization.'
              )}
            </p>
          )}
          <Button type='submit'>{t('Register a project')}</Button>
        </fieldset>
        {mutation.isError && (
          <p role='alert'>
            {t(
              'Registration was not confirmed. Retry with the same project name; it will not create a duplicate.'
            )}
          </p>
        )}
        {mutation.isSuccess && (
          <p role='status'>
            {t('Project registered. Select it to view its roles and tasks.')}
          </p>
        )}
      </form>
    </details>
  )
}
