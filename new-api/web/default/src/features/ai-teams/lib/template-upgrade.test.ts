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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createInstance } from 'i18next'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'

import type { Team, TeamRole, TeamTemplate } from '../api'
import { TemplateUpgradePanel } from '../components/TemplateUpgradePanel'
import { previewTeamTemplateUpgrade } from './template-upgrade'

function fixture(): { team: Team; template: TeamTemplate } {
  const art: TeamRole = {
    id: 41,
    role_key: 'art',
    name: '美术',
    description: 'Image generation',
    default_model: 'gpt-image-2',
    default_reasoning_effort: 'high',
    effective_model: 'custom-image',
    model_override: 'custom-image',
    role_name_override: '我的美术',
    display_name: '美术·我的美术',
    base_role: false,
    model_changeable: true,
    sort_order: 5,
    activation_mode: 'on_assignment',
    contract_version: 'team-role/v1',
  }
  return {
    team: {
      id: 12,
      template_id: 3,
      template_key: 'heavy',
      template_revision: 7,
      execution_config_revision: 4,
      catalog_revision: 9,
      name: 'My team',
      description: 'My description',
      default_name: 'Heavy',
      roles: [art],
    },
    template: {
      id: 3,
      template_key: 'heavy',
      name: 'Heavy',
      description: 'New heavy template',
      enabled: true,
      revision: 8,
      contract_version: 'team-heavy/lead-art-v1',
      roles: [
        {
          ...art,
          id: 99,
          role_key: 'lead_art',
          name: '主美',
          description: 'Specs, slices and actual verification',
          default_model: 'gpt-5.6-sol',
          contract_version: 'team-lead-art/v1',
        },
        { ...art, sort_order: 6 },
      ],
    },
  }
}

describe('explicit heavy template upgrade preview', () => {
  test('shows exact additions/default changes and never rewrites custom state', () => {
    const { team, template } = fixture()
    const before = JSON.stringify({ team, template })
    template.roles[1].default_model = 'changed-default-image'
    const expectedUnchanged = JSON.stringify({ team, template })
    const preview = previewTeamTemplateUpgrade(team, template)
    assert.ok(preview)
    assert.deepEqual(
      preview.newRoles.map((role) => role.role_key),
      ['lead_art']
    )
    assert.equal(preview.newRoles[0].default_model, 'gpt-5.6-sol')
    assert.deepEqual(preview.changedRoles[0].fields, [
      'default_model',
      'sort_order',
    ])
    assert.equal(preview.changedRoles[0].current.model_override, 'custom-image')
    assert.equal(preview.changedRoles[0].current.role_name_override, '我的美术')
    assert.equal(JSON.stringify({ team, template }), expectedUnchanged)
    assert.notEqual(before, expectedUnchanged)
  })

  test('does not offer unsupported, foreign, unsafe or missing target versions', () => {
    const { team, template } = fixture()
    assert.equal(previewTeamTemplateUpgrade(team, undefined), null)
    for (const changed of [
      { ...template, id: 4 },
      { ...template, enabled: false },
      { ...template, template_key: 'medium' },
      { ...template, contract_version: 'unknown' },
      { ...template, revision: team.template_revision },
      { ...template, revision: 1 },
      { ...template, revision: Number.MAX_SAFE_INTEGER + 1 },
    ]) {
      assert.equal(previewTeamTemplateUpgrade(team, changed), null)
    }
    for (const changed of [
      { ...team, template_key: 'small_elite' },
      { ...team, template_key: 'medium' },
      { ...team, execution_config_revision: Number.MAX_SAFE_INTEGER + 1 },
      { ...team, catalog_revision: -1 },
    ]) {
      assert.equal(previewTeamTemplateUpgrade(changed, template), null)
    }
  })

  test('model/name overrides do not masquerade as changed defaults', () => {
    const { team, template } = fixture()
    template.roles[1].sort_order = team.roles[0].sort_order
    const preview = previewTeamTemplateUpgrade(team, template)
    assert.ok(preview)
    assert.deepEqual(preview.changedRoles, [])
    assert.equal(preview.defaultNameChanged, false)
  })

  test('shows a previously missing technical expert as an explicit addition', () => {
    const { team, template } = fixture()
    template.roles.push({
      ...template.roles[0],
      id: 101,
      role_key: 'technical_expert',
      name: '技术专家',
      default_model: 'gpt-6-astra',
      default_reasoning_effort: 'xhigh',
      activation_mode: 'on_escalation',
      contract_version: 'team-role/v1',
    })
    const preview = previewTeamTemplateUpgrade(team, template)
    assert.ok(preview)
    assert.deepEqual(
      preview.newRoles.map((role) => role.role_key),
      ['lead_art', 'technical_expert']
    )
  })

  test('actual panel rendering disables upgrade for dirty or pending forms', async () => {
    const { team, template } = fixture()
    const preview = previewTeamTemplateUpgrade(team, template)
    assert.ok(preview)
    const i18n = createInstance()
    await i18n.init({ lng: 'en', fallbackLng: 'en', resources: {} })
    let invocations = 0
    for (const state of [
      { disabled: false, hasUnsavedEdits: true, blocked: true },
      { disabled: true, hasUnsavedEdits: false, blocked: true },
      { disabled: false, hasUnsavedEdits: false, blocked: false },
    ]) {
      const html = renderToStaticMarkup(
        createElement(
          I18nextProvider,
          { i18n },
          createElement(TemplateUpgradePanel, {
            team,
            preview,
            disabled: state.disabled,
            hasUnsavedEdits: state.hasUnsavedEdits,
            onUpgrade: () => {
              invocations++
            },
          })
        )
      )
      const button = html.match(/<button\b[^>]*>/)?.[0]
      assert.ok(button)
      assert.equal(/\sdisabled(?:=|\s|>)/.test(button), state.blocked)
      assert.ok(html.includes('gpt-5.6-sol'))
      assert.ok(html.includes('custom-image'))
      assert.ok(html.includes('Existing runs keep their frozen configuration.'))
      if (state.hasUnsavedEdits) {
        assert.ok(
          html.includes(
            'Save or undo all team and role edits before upgrading.'
          )
        )
      }
    }
    assert.equal(invocations, 0, 'rendering a preview never starts a mutation')
  })
})
