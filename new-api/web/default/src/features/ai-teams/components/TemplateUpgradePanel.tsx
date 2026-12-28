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

import type { Team } from '../api'
import type {
  TeamTemplateUpgradePreview,
  TemplateDefaultField,
} from '../lib/template-upgrade'

export function TemplateUpgradePanel(props: {
  team: Team
  preview: TeamTemplateUpgradePreview
  disabled: boolean
  hasUnsavedEdits: boolean
  onUpgrade: () => void
}) {
  const { t } = useTranslation()
  const labels: Record<TemplateDefaultField, string> = {
    name: t('Default role name'),
    description: t('Role description'),
    default_model: t('Default model'),
    default_reasoning_effort: t('Reasoning effort'),
    base_role: t('Base role'),
    model_changeable: t('Model can be changed'),
    sort_order: t('Role order'),
  }
  const valueLabel = (value: string | number | boolean) => {
    if (typeof value === 'boolean') return value ? t('Yes') : t('No')
    return String(value)
  }
  return (
    <details className='rounded-md border p-4'>
      <summary className='cursor-pointer font-medium'>
        {t('Review template upgrade')} · {props.team.template_revision} →{' '}
        {props.preview.template.revision}
      </summary>
      <div className='mt-3 space-y-4'>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Your team name, description, custom role names and model overrides are preserved. Existing runs keep their frozen configuration.'
          )}
        </p>
        {props.preview.defaultNameChanged && (
          <p className='text-sm'>
            {t('Template name')}: {props.team.default_name} →{' '}
            {props.preview.template.name}
          </p>
        )}
        {props.preview.newRoles.length > 0 && (
          <section className='space-y-2' aria-label={t('New roles')}>
            <h3 className='font-medium'>{t('New roles')}</h3>
            {props.preview.newRoles.map((role) => (
              <div key={role.role_key} className='rounded border p-3 text-sm'>
                <p className='font-medium'>{role.name}</p>
                <p>{role.description}</p>
                <p>
                  {t('Default model')}: {role.default_model} ·{' '}
                  {t('Reasoning effort')}: {role.default_reasoning_effort}
                </p>
                <p>
                  {role.activation_mode === 'on_escalation'
                    ? t('Activated on escalation')
                    : t('Activated on assignment')}
                </p>
                <p>
                  {t('Base role')}: {valueLabel(role.base_role)} ·{' '}
                  {t('Model can be changed')}:{' '}
                  {valueLabel(role.model_changeable)}
                  {' · '}
                  {t('Role order')}: {role.sort_order}
                </p>
              </div>
            ))}
          </section>
        )}
        {props.preview.changedRoles.length > 0 && (
          <section
            className='space-y-2'
            aria-label={t('Changed role defaults')}
          >
            <h3 className='font-medium'>{t('Changed role defaults')}</h3>
            {props.preview.changedRoles.map((change) => (
              <div
                key={change.current.role_key}
                className='space-y-1 rounded border p-3 text-sm'
              >
                <p className='font-medium'>{change.current.display_name}</p>
                <ul className='list-inside list-disc'>
                  {change.fields.map((field) => (
                    <li key={field}>
                      {labels[field]}: {valueLabel(change.current[field])} →{' '}
                      {valueLabel(change.target[field])}
                    </li>
                  ))}
                </ul>
                {change.current.model_override && (
                  <p>
                    {t('Preserved model override')}:{' '}
                    {change.current.model_override}
                  </p>
                )}
                {change.current.role_name_override && (
                  <p>
                    {t('Preserved custom role name')}:{' '}
                    {change.current.role_name_override}
                  </p>
                )}
              </div>
            ))}
          </section>
        )}
        {props.hasUnsavedEdits && (
          <p role='status' className='text-muted-foreground text-sm'>
            {t('Save or undo all team and role edits before upgrading.')}
          </p>
        )}
        <Button
          type='button'
          disabled={props.disabled || props.hasUnsavedEdits}
          onClick={props.onUpgrade}
        >
          {t('Apply reviewed template upgrade')}
        </Button>
      </div>
    </details>
  )
}
