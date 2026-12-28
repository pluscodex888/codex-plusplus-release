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
import type { Team, TeamRole, TeamTemplate, TeamTemplateRole } from '../api'

export const templateDefaultFields = [
  'name',
  'description',
  'default_model',
  'default_reasoning_effort',
  'base_role',
  'model_changeable',
  'sort_order',
] as const

export type TemplateDefaultField = (typeof templateDefaultFields)[number]
export type TeamTemplateUpgradePreview = {
  template: TeamTemplate
  newRoles: TeamTemplateRole[]
  changedRoles: {
    current: TeamRole
    target: TeamTemplateRole
    fields: TemplateDefaultField[]
  }[]
  defaultNameChanged: boolean
}

// Match the server's explicitly supported target and compare defaults only.
// User overrides and custom team identity are never replaced by this upgrade.
export function previewTeamTemplateUpgrade(
  team: Team,
  template: TeamTemplate | undefined
): TeamTemplateUpgradePreview | null {
  if (
    !template ||
    team.template_key !== 'heavy' ||
    template.id !== team.template_id ||
    template.template_key !== team.template_key ||
    template.contract_version !== 'team-heavy/lead-art-v1' ||
    !template.enabled ||
    !Number.isSafeInteger(team.template_revision) ||
    !Number.isSafeInteger(team.execution_config_revision) ||
    !Number.isSafeInteger(team.catalog_revision) ||
    team.template_revision < 0 ||
    team.execution_config_revision < 0 ||
    team.catalog_revision < 0 ||
    !Number.isSafeInteger(template.revision) ||
    template.revision <= team.template_revision
  ) {
    return null
  }
  const currentRoles = new Map(team.roles.map((role) => [role.role_key, role]))
  const preview: TeamTemplateUpgradePreview = {
    template,
    newRoles: [],
    changedRoles: [],
    defaultNameChanged: team.default_name !== template.name,
  }
  for (const target of template.roles) {
    const current = currentRoles.get(target.role_key)
    if (!current) {
      preview.newRoles.push(target)
      continue
    }
    const fields = templateDefaultFields.filter(
      (field) => current[field] !== target[field]
    )
    if (fields.length) preview.changedRoles.push({ current, target, fields })
  }
  return preview
}
