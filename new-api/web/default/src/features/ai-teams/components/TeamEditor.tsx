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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { lazy, Suspense, useCallback, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import {
  saveTeamEdit,
  upgradeTeamTemplate,
  type Team,
  type TeamEdit,
  type TeamTemplate,
} from '../api'
import { evaluationNamespace } from '../evaluation-summary-i18n'
import { teamIdentitySchema, type TeamIdentityValues } from '../lib/schema'
import { previewTeamTemplateUpgrade } from '../lib/template-upgrade'
import { RoleEditor } from './RoleEditor'
import { TemplateUpgradePanel } from './TemplateUpgradePanel'

const TeamUsageDialog = lazy(() => import('./TeamUsageDialog'))
const TeamEvaluationDialog = lazy(() => import('./TeamEvaluationDialog'))

export function TeamEditor(props: {
  team: Team
  queryKey: readonly unknown[]
  refreshing: boolean
  template?: TeamTemplate
  templateRefreshing: boolean
}) {
  const { t } = useTranslation()
  const evaluation = useTranslation(evaluationNamespace)
  const queryClient = useQueryClient()
  const [conflict, setConflict] = useState(false)
  const [usageOpen, setUsageOpen] = useState(false)
  const [evaluationOpen, setEvaluationOpen] = useState(false)
  const [dirtyRoles, setDirtyRoles] = useState<Record<number, boolean>>({})
  const onRoleDirtyChange = useCallback((roleId: number, dirty: boolean) => {
    setDirtyRoles((current) => {
      if (Boolean(current[roleId]) === dirty) return current
      return { ...current, [roleId]: dirty }
    })
  }, [])
  const form = useForm<TeamIdentityValues>({
    resolver: zodResolver(teamIdentitySchema),
    defaultValues: {
      name: props.team.name,
      description: props.team.description,
    },
  })
  const mutation = useMutation({
    mutationKey: ['ai-teams'],
    mutationFn: (edit: TeamEdit) => saveTeamEdit(props.team, edit),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: props.queryKey })
      toast.success(t('Team configuration saved.'))
    },
    onError: (error: unknown) => {
      if (isAxiosError(error) && error.response?.status === 409) {
        setConflict(true)
      } else {
        handleServerError(error)
      }
    },
  })
  const save = async (edit: TeamEdit): Promise<boolean> => {
    try {
      await mutation.mutateAsync(edit)
      return true
    } catch {
      return false
    }
  }
  const upgrade = useMutation({
    mutationKey: ['ai-teams'],
    mutationFn: (template: TeamTemplate) =>
      upgradeTeamTemplate(props.team, template),
    onSuccess: async (updated) => {
      queryClient.setQueryData<Team[]>(props.queryKey, (teams) =>
        teams?.map((team) => (team.id === updated.id ? updated : team))
      )
      await queryClient.invalidateQueries({ queryKey: props.queryKey })
      toast.success(t('Team template upgraded. Existing runs are unchanged.'))
    },
    onError: (error: unknown) => {
      if (isAxiosError(error) && error.response?.status === 409) {
        setConflict(true)
      } else {
        handleServerError(error)
      }
    },
  })
  const disabled =
    mutation.isPending || upgrade.isPending || conflict || props.refreshing
  const hasUnsavedEdits =
    form.formState.isDirty || Object.values(dirtyRoles).some(Boolean)
  const preview = previewTeamTemplateUpgrade(props.team, props.template)
  return (
    <Card>
      <CardHeader>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <CardTitle>{props.team.name}</CardTitle>
          <Button
            type='button'
            variant='outline'
            onClick={() => setEvaluationOpen(true)}
          >
            {evaluation.t('Evaluation scores')}
          </Button>
          <Button
            type='button'
            variant='outline'
            onClick={() => setUsageOpen(true)}
          >
            {t('Calls and spending')}
          </Button>
        </div>
        <CardDescription>
          {t('Template name')}: {props.team.default_name} ·{' '}
          {t('Execution configuration revision')}:{' '}
          {props.team.execution_config_revision} · {t('Display revision')}:{' '}
          {props.team.catalog_revision}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-5'>
        {conflict && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t(
                'This team changed elsewhere. Refresh to review the latest configuration before saving again. Unsaved edits will be cleared.'
              )}
            </AlertDescription>
          </Alert>
        )}
        {preview && (
          <TemplateUpgradePanel
            team={props.team}
            preview={preview}
            disabled={disabled || props.templateRefreshing}
            hasUnsavedEdits={hasUnsavedEdits}
            onUpgrade={() => {
              if (disabled || props.templateRefreshing || hasUnsavedEdits) {
                return
              }
              upgrade.mutate(preview.template)
            }}
          />
        )}
        <form
          className='space-y-3'
          onSubmit={form.handleSubmit(async (values) => {
            if (await save({ kind: 'identity', ...values })) form.reset(values)
          })}
        >
          <Label htmlFor={`team-${props.team.id}-name`}>{t('Team name')}</Label>
          <Input
            id={`team-${props.team.id}-name`}
            disabled={disabled}
            {...form.register('name')}
            aria-invalid={!!form.formState.errors.name}
          />
          {form.formState.errors.name?.message && (
            <p role='alert' className='text-destructive text-sm'>
              {t(form.formState.errors.name.message)}
            </p>
          )}
          <Label htmlFor={`team-${props.team.id}-description`}>
            {t('Description')}
          </Label>
          <Textarea
            id={`team-${props.team.id}-description`}
            disabled={disabled}
            {...form.register('description')}
            aria-invalid={!!form.formState.errors.description}
          />
          {form.formState.errors.description?.message && (
            <p role='alert' className='text-destructive text-sm'>
              {t(form.formState.errors.description.message)}
            </p>
          )}
          <Button type='submit' disabled={disabled || !form.formState.isDirty}>
            {t('Save team details')}
          </Button>
        </form>
        <div className='grid gap-4 xl:grid-cols-2'>
          {props.team.roles.map((role) => (
            <RoleEditor
              key={role.id}
              role={role}
              disabled={disabled}
              onSave={save}
              onDirtyChange={onRoleDirtyChange}
            />
          ))}
        </div>
      </CardContent>
      {usageOpen && (
        <Suspense fallback={<p role='status'>{t('Loading team usage...')}</p>}>
          <TeamUsageDialog
            team={props.team}
            onClose={() => setUsageOpen(false)}
          />
        </Suspense>
      )}
      {evaluationOpen && (
        <Suspense
          fallback={
            <p role='status'>{evaluation.t('Loading evaluation...')}</p>
          }
        >
          <TeamEvaluationDialog
            team={props.team}
            onClose={() => setEvaluationOpen(false)}
          />
        </Suspense>
      )}
    </Card>
  )
}
