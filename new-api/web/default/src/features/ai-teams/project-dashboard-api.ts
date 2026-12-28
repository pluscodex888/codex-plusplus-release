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
import { isAxiosError, isCancel } from 'axios'
import { z } from 'zod'

import { api } from '@/lib/api'
import { panelUrl } from '@/lib/panel-path'
import { projectLoopSchema } from './lib/project-loop-contract'
import { roleActivitySchema, type RoleActivityKind } from './lib/role-activity-contract'

import {
  dashboardRecordStatusSchema,
  dashboardDocumentBodySchema,
  dashboardDocumentsSchema,
  dashboardEvidenceSchema,
  dashboardProgressSchema,
  dashboardProjectsSchema,
  dashboardRepositoryChoicesSchema,
  dashboardRepositoryBindingSchema,
  dashboardTaskDetailsSchema,
  type DashboardDocument,
} from './lib/project-dashboard-contract'

const base = '/api/team/dashboard/projects'

export async function getDashboardRoleActivity(projectId: string, runId: string, roleKey: string, kind: RoleActivityKind, cursor: string, signal: AbortSignal) {
  const value = await readDashboard(`${base}/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/roles/${encodeURIComponent(roleKey)}/activities`, roleActivitySchema, {kind, cursor: cursor || undefined, limit: 10}, signal)
  if (value.project_id !== projectId || value.run_id !== runId || value.role_key !== roleKey || value.kind !== kind) throw new DashboardReadError(409, 'Project data changed.')
  return value
}

export async function getDashboardLoopReviews(projectId: string, cursor: string, signal: AbortSignal) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/loop-reviews`,
    projectLoopSchema,
    { cursor: cursor || undefined },
    signal
  )
  if (value.project_id !== projectId) throw new DashboardReadError(409, 'Project data changed.')
  return value
}
const documentRestoreSchema = z
  .object({
    state: z.enum(['indexing', 'restoring', 'ready']),
    version_id: z.string(),
    data_version: z.string(),
    received_bytes: z.number().int().nonnegative(),
    bytes: z.number().int().nonnegative(),
  })
  .refine(
    (value) =>
      value.received_bytes <= value.bytes &&
      (value.state !== 'ready' || value.received_bytes === value.bytes)
  )

export async function restoreDashboardDocument(
  projectId: string,
  document: DashboardDocument,
  dataVersion: string,
  signal: AbortSignal
) {
  if (!dataVersion.startsWith('fact-documents-v1:')) {
    throw new DashboardReadError(
      409,
      'Document restoration requires a saved version.'
    )
  }
  try {
    const response = await api.post(
      `${base}/${encodeURIComponent(projectId)}/documents/${encodeURIComponent(document.document_id)}/versions/${encodeURIComponent(document.version_id)}/restore`,
      null,
      {
        params: { data_version: dataVersion },
        signal,
        timeout: 35_000,
        skipErrorHandler: true,
        skipBusinessError: true,
      }
    )
    const envelope = envelopeSchema.parse(response.data)
    if (!envelope.success) {
      throw new DashboardReadError(
        null,
        'Unable to restore the archived document.'
      )
    }
    const value = documentRestoreSchema.parse(envelope.data)
    if (
      value.version_id !== document.version_id ||
      value.data_version !== dataVersion ||
      value.bytes !== document.bytes
    ) {
      throw new DashboardReadError(
        409,
        'Restored document version does not match.'
      )
    }
    return value
  } catch (error) {
    if (
      isCancel(error) ||
      (isAxiosError(error) && error.response?.status === 401) ||
      error instanceof DashboardReadError
    ) {
      throw error
    }
    throw new DashboardReadError(
      isAxiosError(error) ? (error.response?.status ?? null) : null,
      'Unable to restore the archived document.'
    )
  }
}
const envelopeSchema = z.object({
  success: z.boolean(),
  message: z.string().optional(),
  data: z.unknown().optional(),
})

export class DashboardReadError extends Error {
  constructor(
    public readonly status: number | null,
    message: string,
    public readonly code?: string
  ) {
    super(message)
    this.name = 'DashboardReadError'
  }
}

export function isDashboardAccessError(error: unknown): boolean {
  return (
    error instanceof DashboardReadError &&
    (error.status === 403 || error.status === 404)
  )
}

async function readDashboard<T>(
  path: string,
  schema: z.ZodType<T>,
  params: Record<string, string | number | undefined>,
  signal: AbortSignal
): Promise<T> {
  try {
    const response = await api.get(path, {
      params,
      signal,
      timeout: 15_000,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    })
    const envelope = envelopeSchema.parse(response.data)
    if (!envelope.success) {
      throw new DashboardReadError(
        null,
        envelope.message || 'Unable to read project data.'
      )
    }
    return schema.parse(envelope.data)
  } catch (error) {
    // Preserve cancellation and the existing application's 401 handling.
    if (
      isCancel(error) ||
      (isAxiosError(error) && error.response?.status === 401)
    ) {
      throw error
    }
    if (error instanceof DashboardReadError) throw error
    // A background read failure must not invoke the global Axios 500 redirect.
    if (isAxiosError(error)) {
      const pending = z
        .object({
          code: z.enum([
            'team_document_capture_pending',
            'team_dashboard_capture_pending',
          ]),
        })
        .safeParse(error.response?.data)
      throw new DashboardReadError(
        error.response?.status ?? null,
        'Unable to read project data.',
        pending.success ? pending.data.code : undefined
      )
    }
    throw new DashboardReadError(null, 'Unable to read project data.')
  }
}

export function getDashboardProjects(cursor: string, signal: AbortSignal) {
  return readDashboard(
    base,
    dashboardProjectsSchema,
    { cursor: cursor || undefined, limit: 20 },
    signal
  )
}

export async function registerDashboardProject(input: {
  display_name: string
  template_key: string
  repository_id: string
  confirm_repository_authorization: boolean
}) {
  const response = await api.post(base, input, {
    timeout: 15_000,
    skipErrorHandler: true,
    skipBusinessError: true,
  })
  const envelope = envelopeSchema.parse(response.data)
  if (!envelope.success) throw new Error(envelope.message)
  return z
    .object({
      project_id: z.string(),
      team_id: z.number(),
      created: z.boolean(),
    })
    .parse(envelope.data)
}

export async function getDashboardRecordStatus(
  projectId: string,
  signal: AbortSignal
) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/record-status`,
    dashboardRecordStatusSchema,
    {},
    signal
  )
  if (value.project_id !== projectId) {
    throw new DashboardReadError(409, 'Project data changed.')
  }
  return value
}

export function getDashboardRepositoryChoices(signal: AbortSignal) {
  return readDashboard(
    `${base}/repository-choices`,
    dashboardRepositoryChoicesSchema,
    {},
    signal
  )
}

export async function bindDashboardRepository(
  projectId: string,
  input: {
    repository_id: string
    expected_revision: number
    confirm_repository_authorization: boolean
    ai_enabled: boolean
  },
  signal: AbortSignal
) {
  if (
    input.confirm_repository_authorization !== true ||
    typeof input.ai_enabled !== 'boolean' ||
    !input.repository_id ||
    !Number.isSafeInteger(input.expected_revision) ||
    input.expected_revision < 0
  ) {
    throw new DashboardReadError(
      400,
      'Explicit repository authorization is required.'
    )
  }
  try {
    const response = await api.post(
      `${base}/${encodeURIComponent(projectId)}/repository`,
      {
        repository_id: input.repository_id,
        expected_revision: input.expected_revision,
        confirm_repository_authorization: true,
        ai_enabled: input.ai_enabled,
      },
      {
        signal,
        timeout: 15_000,
        skipErrorHandler: true,
        skipBusinessError: true,
      }
    )
    const envelope = envelopeSchema.parse(response.data)
    if (!envelope.success) {
      throw new DashboardReadError(
        null,
        'Authorization result must be checked by refreshing the project.'
      )
    }
    const value = dashboardRepositoryBindingSchema.parse(envelope.data)
    if (
      value.repository_id !== input.repository_id ||
      value.revision !== input.expected_revision + 1 ||
      value.ai_enabled !== input.ai_enabled
    ) {
      throw new DashboardReadError(
        null,
        'Authorization result must be checked by refreshing the project.'
      )
    }
    return value
  } catch (error) {
    if (
      isCancel(error) ||
      (isAxiosError(error) && error.response?.status === 401)
    ) {
      throw error
    }
    if (error instanceof DashboardReadError) throw error
    throw new DashboardReadError(
      isAxiosError(error) ? (error.response?.status ?? null) : null,
      'Authorization result must be checked by refreshing the project.'
    )
  }
}

export async function getDashboardProgress(
  projectId: string,
  version: string,
  cursor: string,
  signal: AbortSignal
) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/progress`,
    dashboardProgressSchema,
    {
      data_version: version || undefined,
      cursor: cursor || undefined,
      limit: 30,
    },
    signal
  )
  if (
    value.project_id !== projectId ||
    (version &&
      version !== 'progress-current' &&
      value.data_version !== version)
  ) {
    throw new DashboardReadError(409, 'Snapshot changed; refresh this project.')
  }
  return value
}

export async function getDashboardTask(
  projectId: string,
  taskId: string,
  version: string,
  cursor: string,
  signal: AbortSignal
) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}`,
    dashboardTaskDetailsSchema,
    { data_version: version, cursor: cursor || undefined, limit: 30 },
    signal
  )
  if (value.task.task_id !== taskId || value.data_version !== version) {
    throw new DashboardReadError(409, 'Snapshot changed; refresh this project.')
  }
  return value
}

export function getDashboardDocuments(
  projectId: string,
  version: string,
  cursor: string,
  signal: AbortSignal,
  documentId?: string
) {
  return readDashboard(
    `${base}/${encodeURIComponent(projectId)}/documents${documentId ? `/${encodeURIComponent(documentId)}/versions` : ''}`,
    dashboardDocumentsSchema,
    {
      data_version: version || undefined,
      cursor: cursor || undefined,
      limit: 20,
    },
    signal
  ).then((value) => {
    if (version && value.data_version !== version) {
      throw new DashboardReadError(
        409,
        'Snapshot changed; refresh this project.'
      )
    }
    return value
  })
}

export function dashboardDocumentVersion(version: string): string {
  if (version.startsWith('fact-progress-v1:')) {
    return version.replace('fact-progress-v1:', 'fact-documents-v1:')
  }
  if (version.startsWith('fact-documents-v1:')) return version
  return ''
}

export async function getDashboardDocumentBody(
  projectId: string,
  documentId: string,
  versionId: string,
  signal: AbortSignal,
  dataVersion = ''
) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/documents/${encodeURIComponent(documentId)}/versions/${encodeURIComponent(versionId)}`,
    dashboardDocumentBodySchema,
    dashboardDocumentVersion(dataVersion)
      ? { data_version: dashboardDocumentVersion(dataVersion) }
      : {},
    signal
  )
  if (
    value.document.document_id !== documentId ||
    value.document.version_id !== versionId
  ) {
    throw new DashboardReadError(409, 'Snapshot changed; refresh this project.')
  }
  return value
}

export async function getDashboardEvidence(
  projectId: string,
  version: string,
  cursor: string,
  signal: AbortSignal
) {
  const value = await readDashboard(
    `${base}/${encodeURIComponent(projectId)}/evidence-versions`,
    dashboardEvidenceSchema,
    {
      data_version: version || undefined,
      cursor: cursor || undefined,
      limit: 20,
    },
    signal
  )
  if (version && value.data_version !== version) {
    throw new DashboardReadError(409, 'Snapshot changed; refresh this project.')
  }
  return value
}

// Large originals go directly through the authenticated browser download.
// HEAD checks this exact immutable version; it never buffers the file in JS.
export async function prepareDashboardDocumentDownload(
  projectId: string,
  document: DashboardDocument,
  signal: AbortSignal,
  dataVersion = ''
): Promise<string> {
  if (
    !/^[a-f0-9]{64}$/.test(document.content_sha256) ||
    document.bytes === null ||
    !Number.isSafeInteger(document.bytes) ||
    document.bytes < 0
  ) {
    throw new DashboardReadError(409, 'Document original cannot be verified.')
  }
  const url = dashboardDocumentDownloadUrl(projectId, document, dataVersion)
  try {
    const response = await api.head(url, {
      signal,
      timeout: 15_000,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    })
    if (
      response.status !== 200 ||
      response.headers['x-document-sha256'] !== document.content_sha256 ||
      String(response.headers['content-length']) !== String(document.bytes) ||
      !String(response.headers['content-disposition']).startsWith('attachment')
    ) {
      throw new DashboardReadError(409, 'Document original cannot be verified.')
    }
    if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
    return panelUrl(url)
  } catch (error) {
    if (isCancel(error) || error instanceof DashboardReadError) throw error
    throw new DashboardReadError(
      isAxiosError(error) ? (error.response?.status ?? null) : null,
      'Unable to download document original.'
    )
  }
}

export async function downloadDashboardDocument(
  projectId: string,
  document: DashboardDocument,
  signal: AbortSignal,
  dataVersion = ''
): Promise<Blob> {
  const limit = 8 * 1024 * 1024
  if (
    !/^[a-f0-9]{64}$/.test(document.content_sha256) ||
    (document.bytes !== null && document.bytes > limit)
  ) {
    throw new DashboardReadError(409, 'Document original cannot be verified.')
  }
  const controller = new AbortController()
  const abort = () => controller.abort()
  signal.addEventListener('abort', abort, { once: true })
  if (signal.aborted) controller.abort()
  try {
    const response = await api.get(
      dashboardDocumentDownloadUrl(projectId, document, dataVersion),
      {
        signal: controller.signal,
        timeout: 15_000,
        responseType: 'blob',
        disableDuplicate: true,
        skipErrorHandler: true,
        skipBusinessError: true,
        maxContentLength: limit,
        onDownloadProgress: (event) => {
          if (event.loaded > limit) controller.abort()
        },
      }
    )
    const blob: unknown = response.data
    if (
      !(blob instanceof Blob) ||
      blob.size > limit ||
      (document.bytes !== null && blob.size !== document.bytes)
    ) {
      throw new DashboardReadError(409, 'Document original cannot be verified.')
    }
    const bytes = await blob.arrayBuffer()
    const digest = await crypto.subtle.digest('SHA-256', bytes)
    const sha = Array.from(new Uint8Array(digest), (value) =>
      value.toString(16).padStart(2, '0')
    ).join('')
    if (sha !== document.content_sha256) {
      throw new DashboardReadError(409, 'Document original cannot be verified.')
    }
    if (controller.signal.aborted) {
      throw new DOMException('Aborted', 'AbortError')
    }
    return new Blob([bytes], { type: 'application/octet-stream' })
  } catch (error) {
    if (
      isCancel(error) ||
      (isAxiosError(error) && error.response?.status === 401)
    ) {
      throw error
    }
    if (error instanceof DashboardReadError) throw error
    throw new DashboardReadError(
      isAxiosError(error) ? (error.response?.status ?? null) : null,
      'Unable to download document original.'
    )
  } finally {
    signal.removeEventListener('abort', abort)
  }
}

function dashboardDocumentDownloadUrl(
  projectId: string,
  document: DashboardDocument,
  dataVersion: string
): string {
  const url = `${base}/${encodeURIComponent(projectId)}/documents/${encodeURIComponent(document.document_id)}/versions/${encodeURIComponent(document.version_id)}/download`
  const fixedVersion = dashboardDocumentVersion(dataVersion)
  if (fixedVersion) {
    return `${url}?data_version=${encodeURIComponent(fixedVersion)}`
  }
  return url
}
