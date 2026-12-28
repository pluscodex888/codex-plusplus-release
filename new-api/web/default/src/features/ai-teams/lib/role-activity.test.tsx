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
import {test} from 'node:test'
import {createInstance} from 'i18next'
import {I18nextProvider} from 'react-i18next'
import {renderToStaticMarkup} from 'react-dom/server'
import {RoleActivityItems} from '../components/ProjectRoleActivity'
import {roleActivitySchema} from './role-activity-contract'

test('role activity shows submitted result and intended recipient without turning it into acceptance',async()=>{
 const i18n=createInstance();await i18n.init({lng:'en',fallbackLng:'en',resources:{}})
 const value=roleActivitySchema.parse({project_id:'project',run_id:'run',role_key:'main_program',kind:'results',source:'live_task_ledger',observed_at:100,next_cursor:null,coverage_gaps:[],items:[{id:'result',task_id:'task',state:'proposed',summary:'<script>result</script>',next_action:'inspect output',recipient:'assistant',created_at:90,updated_at:95,files:[{artifact_ref:'file:result.md',digest:'hash',status:'delivered',acceptance_ids:null}]}]})
 const html=renderToStaticMarkup(<I18nextProvider i18n={i18n}><RoleActivityItems items={value.items}/></I18nextProvider>)
 assert.match(html,/Result awaiting validation/);assert.match(html,/assistant/);assert.match(html,/file:result.md/);assert.match(html,/inspect output/)
 assert.match(html,/&lt;script&gt;/);assert.doesNotMatch(html,/<script>|accepted|completed/)
 assert.equal(roleActivitySchema.safeParse({...value,source:'historical_snapshot'}).success,false)
 const recorded=renderToStaticMarkup(<I18nextProvider i18n={i18n}><RoleActivityItems items={[{...value.items[0],state:'accepted'}]} kind='results'/></I18nextProvider>)
 assert.match(recorded,/Result recorded/);assert.doesNotMatch(recorded,/· accepted|已验收/)
 const dispatch=renderToStaticMarkup(<I18nextProvider i18n={i18n}><RoleActivityItems items={[{...value.items[0],state:'accepted'}]} kind='dispatches'/></I18nextProvider>)
 assert.match(dispatch,/Dispatch accepted/);assert.doesNotMatch(dispatch,/Result recorded|已验收/)
})
