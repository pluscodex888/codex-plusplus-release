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

const time = z.number().int().nonnegative()
export const projectLoopSchema = z.object({
  project_id: z.string(),
  observed_at: time,
  next_cursor: z.string(),
  execution_authority: z.literal(false),
  workflows: z.array(z.object({
    workflow_id: z.string(),
    workflow_key: z.string(),
    status: z.enum(['awaiting_first_check', 'checked_bounded_scope', 'overdue', 'observation_failed', 'project_disabled']),
    last_checked_at: time,
    next_due_at: time,
    last_due_at: time,
    delay_seconds: time,
    last_error: z.string().optional(),
    evidence_status: z.literal('reported_git_references_not_independently_verified'),
    more_findings: z.boolean(),
    findings: z.array(z.object({
      id: z.string(), parent_stage: z.string(), node: z.string(), code: z.string(), state: z.string(),
      first_detected_at: time, last_detected_at: time, evidence_refs: z.array(z.string()),
    })).max(50),
  })).max(20),
})

export type ProjectLoopDashboard = z.infer<typeof projectLoopSchema>
