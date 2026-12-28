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

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const timestamp = count.nullable()
const text = z.string().nullable()
const restorationItemSchema = z
  .object({
    capture_id: z.string().min(1),
    publication_id: z.string().min(1),
    revision: count,
    stage: z.enum([
      'pending',
      'retry_pending',
      'retry_wait',
      'needs_review',
      'indexed',
      'integrity_failed',
    ]),
    completed_steps: count.nullable(),
    total_steps: count,
    failure_count: count,
    failure_code: text,
    next_retry_at: timestamp,
  })
  .refine(
    (item) =>
      (item.completed_steps === null ||
        item.completed_steps <= item.total_steps) &&
      (item.stage !== 'indexed' ||
        (item.revision > 0 && item.completed_steps === item.total_steps))
  )
export const dashboardRestorationStatusSchema = z.object({
  pending_versions: count,
  review_versions: count,
  current: restorationItemSchema.nullable(),
  review_items: z.array(restorationItemSchema).max(10),
  more_reviews: z.boolean(),
})
export const dashboardUnifiedRecordStatusSchema = z
  .object({
    restoration: dashboardRestorationStatusSchema.nullish(),
    scope: z.literal('captured_project_records'),
    capture_id: text,
    stage: z.enum([
      'waiting',
      'facts',
      'documents',
      'audit',
      'root',
      'verified',
      'needs_review',
      'retry_wait',
      'integrity_failed',
    ]),
    pending_captures: count,
    review_captures: count,
    published_steps: count.nullable(),
    audited_steps: count.nullable(),
    failure_count: count.nullable(),
    failure_code: text,
    next_retry_at: timestamp,
    git_commit: text,
    verified_at: timestamp,
    previous_verified_capture_id: text,
    previous_verified_commit: text,
    previous_failure_code: text,
  })
  .refine(
    (value) =>
      value.stage !== 'verified' ||
      (value.git_commit !== null &&
        /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value.git_commit) &&
        value.verified_at !== null),
    'Verified project records require a Git receipt'
  )
export const dashboardRecordStatusSchema = z.object({
  schema_version: z.literal('team-project-record-status/v1'),
  project_id: z.string(),
  scope: z.literal('execution_evidence'),
  available: z.boolean(),
  unavailable_reason: text,
  stage: z.enum([
    'waiting',
    'unavailable',
    'capture',
    'paging',
    'execution_index',
    'preparation',
    'publishing',
    'needs_review',
    'verified',
  ]),
  capture_id: text,
  data_version: text,
  captured_at: timestamp,
  fact_pages: count.nullable(),
  fact_rows: count.nullable(),
  execution_pages: count.nullable(),
  published_steps: count.nullable(),
  git_commit: text,
  verified_at: timestamp,
  failure_code: text,
  next_retry_at: timestamp,
  last_checked_at: timestamp,
  previous_verified_capture_id: text,
  previous_verified_commit: text,
  project_records: dashboardUnifiedRecordStatusSchema.nullish(),
})
const repository = z
  .object({
    binding_id: z.string(),
    revision: count,
    state: z.string(),
    repository_id: z.string(),
    remote_url: z.string(),
    branch: z.string(),
    git_object_format: z.string(),
    verified_commit: text,
    verified_at: timestamp,
  })
  .nullable()
const archive = z
  .object({
    state: z.string(),
    git_commit: text,
    git_object_format: z.string(),
    manifest_sha256: text,
    verified_at: timestamp,
    error_code: text,
  })
  .nullable()
export const dashboardProjectSchema = z.object({
  project_id: z.string(),
  project_name: z.string(),
  team_id: count,
  team_name: z.string(),
  team_enabled: z.boolean(),
  board_available: z.boolean(),
  unavailable_reason: text,
  latest_data_version: text,
  last_business_progress_at: timestamp,
  pending_review_count: count,
  repository,
})
export const dashboardProjectsSchema = z.object({
  items: z.array(dashboardProjectSchema),
  next_cursor: text,
  observed_at: count,
})
export const dashboardTaskSchema = z.object({
  task_id: z.string(),
  run_id: z.string(),
  task_key: z.string(),
  title: z.string(),
  role_key: z.string(),
  state: z.string(),
  plan_version: count,
  parent_task_id: text,
  task_lineage_id: text,
  attempt_count: count.nullable(),
  waiting_reason: text,
  next_action: text,
  acceptance_state: z.string(),
  result_digest: text,
  timing: z.object({
    started_at: timestamp,
    ended_at: timestamp,
    current_attempt_started_at: timestamp,
    wall_seconds: count.nullable(),
    active_seconds: count.nullable(),
    current_attempt_seconds: count.nullable(),
    no_result_seconds: count.nullable(),
    status: z.string(),
  }),
  review: z
    .object({
      state: z.string(),
      episode_id: z.string(),
      detected_at: timestamp,
      neighbor_task_ids: z.array(z.string()),
      summary: text,
      disposition: text,
    })
    .nullable(),
  document_version_ids: z.array(z.string()),
})
export const dashboardProgressSchema = z.object({
  page_scope: z.literal('task_page').optional(),
  schema_version: z.string(),
  project_id: z.string(),
  project_name: z.string(),
  team_id: count,
  data_version: z.string(),
  observed_at: count,
  source_watermark: z.object({
    runs: z.array(
      z.object({
        run_id: z.string(),
        version: count,
        worker_epoch: count,
        event_sequence: count,
      })
    ),
    document_version_ids: z.array(z.string()),
    digest: z.string(),
  }),
  freshness: z.string(),
  coverage_gaps: z.array(z.string()),
  board_available: z.boolean(),
  unavailable_reason: text,
  repository,
  archive,
  progress: z.object({
    accepted: count.nullable(),
    total: count.nullable(),
    percent: z.number().min(0).max(100).nullable(),
    basis: z.string(),
    baseline_version: text,
  }),
  roles: z.array(
    z.object({
      run_id: z.string(),
      role_key: z.string(),
      display_name: z.string(),
      state: z.string(),
      counts: z.object({
        tasks: count,
        delivered: count,
        accepted: count,
        waiting: count,
        failed: count,
      }),
      current_tasks_scope: z.literal('page').optional(),
      current_task_ids: z.array(z.string()),
      tasks: z.array(dashboardTaskSchema),
    })
  ),
  next_cursor: text,
})
export const dashboardDocumentSchema = z.object({
  document_id: z.string(),
  version_id: z.string(),
  logical_path: z.string(),
  kind: z.string(),
  revision: count,
  content_sha256: z.string(),
  bytes: count.nullable(),
  received_at: timestamp,
  source_git_commit: text,
  archive_git_commit: text,
  availability: z.string(),
  adopted_task_ids: z.array(z.string()),
})
export const dashboardDocumentsSchema = z.object({
  items: z.array(dashboardDocumentSchema),
  next_cursor: text,
  data_version: z.string(),
  coverage_gaps: z.array(z.string()),
})
const taskLink = z.object({
  task_id: z.string(),
  run_id: z.string(),
  task_key: z.string(),
  state: z.string(),
})
const evidence = z.object({
  git_commit: text.optional(),
  git_remote_ref: text.optional(),
  git_sha256: text.optional(),
  git_verified_at: timestamp.optional(),
  evidence_id: z.string(),
  source_kind: z.string(),
  source_id: z.string(),
  source_version: z.string(),
  content_sha256: z.string(),
  bytes: count.nullable(),
  relative_git_path: z.string(),
  availability: z.string(),
  uploader_script: text.optional(),
  deletion_script: text.optional(),
  receipt_ref: text.optional(),
})
export const dashboardTaskDetailsSchema = z.object({
  coverage_gaps: z.array(z.string()),
  task: dashboardTaskSchema,
  dependencies: z.array(taskLink),
  children: z.array(taskLink),
  replaces: z.array(taskLink),
  events: z.array(
    z.object({
      id: count,
      sequence: count,
      kind: z.string(),
      created_at: timestamp,
    })
  ),
  expert_feedback: z.array(
    z.object({
      id: z.string(),
      kind: z.string(),
      state: z.string(),
      task_id: z.string(),
      summary: text,
      disposition: text,
      result_ref: text,
      created_at: timestamp,
    })
  ),
  evidence: z.array(evidence),
  documents: z.array(dashboardDocumentSchema),
  next_cursor: text,
  data_version: z.string(),
})
export const dashboardDocumentBodySchema = z.object({
  document: dashboardDocumentSchema,
  content_type: z.string(),
  content: z.string(),
})
export const dashboardEvidenceSchema = z.object({
  items: z.array(
    z.object({
      data_version: z.string(),
      captured_at: timestamp,
      repository,
      archive,
      verified_remote_ref: text,
      verified_remote_commit: text,
      evidence: z.array(evidence),
      coverage_gaps: z.array(z.string()),
    })
  ),
  next_cursor: text,
  data_version: z.string(),
})
export type DashboardProject = z.infer<typeof dashboardProjectSchema>
export type DashboardTask = z.infer<typeof dashboardTaskSchema>
export type DashboardProgress = z.infer<typeof dashboardProgressSchema>
export type DashboardDocument = z.infer<typeof dashboardDocumentSchema>
export type DashboardEvidence = z.infer<typeof evidence>
export type DashboardTaskDetails = z.infer<typeof dashboardTaskDetailsSchema>

export const dashboardRepositoryChoicesSchema = z.object({
  items: z.array(
    z.object({
      repository_id: z.string(),
      provider: z.string(),
      remote_url: z.string(),
      branch: z.string(),
      default: z.boolean(),
      authorization_required: z.literal(true),
      credential_loader_configured: z.boolean(),
    })
  ),
})
export const dashboardRepositoryBindingSchema = z.object({
  binding_id: z.string(),
  repository_id: z.string(),
  revision: count,
  state: z.string(),
  ai_enabled: z.boolean(),
})
export type DashboardRepositoryChoice = z.infer<
  typeof dashboardRepositoryChoicesSchema
>['items'][number]
