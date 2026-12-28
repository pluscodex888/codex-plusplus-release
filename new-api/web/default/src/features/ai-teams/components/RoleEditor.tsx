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
import { useEffect } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import type { TeamEdit, TeamRole } from '../api'
import {
  roleModelSchema,
  roleNameSchema,
  type RoleModelValues,
  type RoleNameValues,
} from '../lib/schema'

type Props = {
  role: TeamRole
  disabled: boolean
  onSave: (edit: TeamEdit) => Promise<boolean>
  onDirtyChange: (roleId: number, dirty: boolean) => void
}

export function RoleEditor(props: Props) {
  const { t } = useTranslation()
  const nameForm = useForm<RoleNameValues>({
    resolver: zodResolver(roleNameSchema),
    defaultValues: { displayName: props.role.role_name_override ?? '' },
  })
  const modelForm = useForm<RoleModelValues>({
    resolver: zodResolver(roleModelSchema),
    defaultValues: { model: props.role.effective_model },
  })
  const nameDirty = nameForm.formState.isDirty
  const modelDirty = modelForm.formState.isDirty
  const onDirtyChange = props.onDirtyChange
  const resetModel = modelForm.reset
  const resetName = nameForm.reset
  useEffect(() => {
    onDirtyChange(props.role.id, nameDirty || modelDirty)
  }, [onDirtyChange, props.role.id, nameDirty, modelDirty])
  useEffect(
    () => () => onDirtyChange(props.role.id, false),
    [onDirtyChange, props.role.id]
  )
  // An explicit upgrade may change a default model while retaining this role's
  // stable ID. Refresh pristine forms only; another unsaved edit stays local.
  useEffect(() => {
    if (!modelDirty) resetModel({ model: props.role.effective_model })
  }, [props.role.effective_model, modelDirty, resetModel])
  useEffect(() => {
    if (!nameDirty) {
      resetName({ displayName: props.role.role_name_override ?? '' })
    }
  }, [props.role.role_name_override, nameDirty, resetName])
  const modelEditable =
    props.role.model_changeable &&
    !props.role.base_role &&
    props.role.role_key !== 'assistant'
  const prefix = `team-role-${props.role.id}`
  return (
    <section
      className='space-y-3 rounded-md border p-4'
      aria-label={props.role.display_name}
    >
      <div className='flex flex-wrap items-center gap-2'>
        <h3 className='font-medium'>{props.role.display_name}</h3>
        <Badge variant='outline'>
          {props.role.activation_mode === 'on_escalation'
            ? t('Activated on escalation')
            : t('Activated on assignment')}
        </Badge>
      </div>
      <p className='text-muted-foreground text-sm'>{props.role.description}</p>
      <p className='text-muted-foreground text-sm'>
        {t('Default role name')}: {props.role.name} · {t('Reasoning effort')}:{' '}
        {props.role.default_reasoning_effort}
      </p>
      <form
        className='space-y-2'
        onSubmit={nameForm.handleSubmit(async (values) => {
          if (
            await props.onSave({
              kind: 'role-name',
              roleKey: props.role.role_key,
              displayName: values.displayName,
            })
          ) {
            nameForm.reset(values)
          }
        })}
      >
        <Label htmlFor={`${prefix}-name`}>{t('Custom role name')}</Label>
        <div className='flex flex-wrap gap-2'>
          <Input
            id={`${prefix}-name`}
            className='min-w-48 flex-1'
            disabled={props.disabled}
            {...nameForm.register('displayName')}
            aria-invalid={!!nameForm.formState.errors.displayName}
            aria-describedby={`${prefix}-name-help`}
          />
          <Button
            type='submit'
            variant='outline'
            disabled={props.disabled || !nameForm.formState.isDirty}
          >
            {t('Save role name')}
          </Button>
        </div>
        <p id={`${prefix}-name-help`} className='text-muted-foreground text-xs'>
          {t('Leave blank to restore the default role name.')}
        </p>
        {nameForm.formState.errors.displayName?.message && (
          <p role='alert' className='text-destructive text-sm'>
            {t(nameForm.formState.errors.displayName.message)}
          </p>
        )}
      </form>
      {modelEditable ? (
        <form
          className='space-y-2'
          onSubmit={modelForm.handleSubmit(async (values) => {
            if (
              await props.onSave({
                kind: 'role-model',
                roleKey: props.role.role_key,
                model: values.model,
              })
            ) {
              modelForm.reset(values)
            }
          })}
        >
          <Label htmlFor={`${prefix}-model`}>{t('Model')}</Label>
          <div className='flex flex-wrap gap-2'>
            <Input
              id={`${prefix}-model`}
              className='min-w-48 flex-1'
              disabled={props.disabled}
              {...modelForm.register('model')}
              aria-invalid={!!modelForm.formState.errors.model}
            />
            <Button
              type='submit'
              variant='outline'
              disabled={props.disabled || !modelForm.formState.isDirty}
            >
              {t('Save model')}
            </Button>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t('Default model')}: {props.role.default_model}
          </p>
          {modelForm.formState.errors.model?.message && (
            <p role='alert' className='text-destructive text-sm'>
              {t(modelForm.formState.errors.model.message)}
            </p>
          )}
        </form>
      ) : (
        <p className='text-muted-foreground text-sm'>
          {t('Fixed assistant model')}: {props.role.effective_model}
        </p>
      )}
    </section>
  )
}
