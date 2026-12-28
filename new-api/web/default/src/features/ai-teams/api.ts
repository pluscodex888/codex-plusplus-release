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
import { api } from '@/lib/api'

export type TeamRole = {
  id: number
  role_key: string
  name: string
  description: string
  default_model: string
  default_reasoning_effort: string
  effective_model: string
  model_override?: string
  base_role: boolean
  model_changeable: boolean
  role_name_override?: string
  display_name: string
  activation_mode: string
  sort_order: number
  contract_version?: string
}

export type Team = {
  id: number
  template_id: number
  template_key: string
  template_revision: number
  name: string
  default_name: string
  description: string
  execution_config_revision: number
  catalog_revision: number
  roles: TeamRole[]
}

export type TeamTemplateRole = Omit<
  TeamRole,
  'effective_model' | 'model_override' | 'role_name_override' | 'display_name'
>

export type TeamTemplate = {
  id: number
  template_key: string
  name: string
  description: string
  enabled: boolean
  revision: number
  contract_version: string
  roles: TeamTemplateRole[]
}

type Envelope<T> = { success: boolean; message: string; data: T }

export type TeamEdit =
  | { kind: 'identity'; name: string; description: string }
  | { kind: 'role-name'; roleKey: string; displayName: string }
  | { kind: 'role-model'; roleKey: string; model: string }

export async function listTeams(): Promise<Team[]> {
  const response = await api.get<Envelope<Team[]>>('/api/team/instances')
  if (!response.data.success) throw new Error(response.data.message)
  return response.data.data
}

export async function listTeamTemplates(): Promise<TeamTemplate[]> {
  const response = await api.get<Envelope<TeamTemplate[]>>(
    '/api/team/templates'
  )
  if (!response.data.success) throw new Error(response.data.message)
  return response.data.data
}

export async function upgradeTeamTemplate(
  team: Team,
  template: TeamTemplate
): Promise<Team> {
  const response = await api.post<Envelope<Team>>(
    `/api/team/instances/${team.id}/template-upgrade`,
    {
      expected_template_revision: team.template_revision,
      expected_execution_config_revision: team.execution_config_revision,
      expected_catalog_revision: team.catalog_revision,
      target_template_revision: template.revision,
    },
    { skipErrorHandler: true, skipBusinessError: true }
  )
  if (!response.data.success) throw new Error(response.data.message)
  return response.data.data
}

export async function saveTeamEdit(team: Team, edit: TeamEdit): Promise<void> {
  const base = `/api/team/instances/${team.id}`
  const options = { skipErrorHandler: true, skipBusinessError: true }
  let response
  if (edit.kind === 'identity') {
    response = await api.patch<Envelope<Team>>(
      base,
      {
        name: edit.name,
        description: edit.description,
        expected_catalog_revision: team.catalog_revision,
      },
      options
    )
  } else if (edit.kind === 'role-name') {
    response = await api.patch<Envelope<TeamRole>>(
      `${base}/roles/${encodeURIComponent(edit.roleKey)}/display-name`,
      {
        display_name: edit.displayName,
        expected_catalog_revision: team.catalog_revision,
      },
      options
    )
  } else {
    response = await api.patch<Envelope<TeamRole>>(
      `${base}/roles/${encodeURIComponent(edit.roleKey)}/model`,
      {
        model: edit.model,
        expected_execution_config_revision: team.execution_config_revision,
      },
      options
    )
  }
  if (!response.data.success) throw new Error(response.data.message)
}
