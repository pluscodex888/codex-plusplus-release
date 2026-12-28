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
import { z } from 'zod'

export const roleActivitySchema = z.object({
  project_id: z.string(), run_id: z.string(), role_key: z.string(),
  kind: z.enum(['results', 'problems', 'dispatches', 'dispatch_history']),
  source: z.literal('live_task_ledger'), observed_at: z.number().int().nonnegative(),
  next_cursor: z.string().nullable(), coverage_gaps: z.array(z.string()),
  items: z.array(z.object({
    id: z.string(), task_id: z.string(), state: z.string(), summary: z.string(),
    next_action: z.string(), recipient: z.string(),
    created_at: z.number().int().nonnegative(), updated_at: z.number().int().nonnegative(),
    files: z.array(z.object({artifact_ref: z.string(), digest: z.string(), status: z.string(), acceptance_ids: z.array(z.string()).nullable()})),
  })),
})
export type RoleActivityKind = z.infer<typeof roleActivitySchema>['kind']
export type RoleActivityItem = z.infer<typeof roleActivitySchema>['items'][number]
