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
import { createHash } from 'node:crypto'
import { test } from 'node:test'

import {
  AxiosError,
  CanceledError,
  isAxiosError,
  type InternalAxiosRequestConfig,
} from 'axios'
import { createInstance } from 'i18next'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'

import { api } from '@/lib/api'

import {
  DashboardFields,
  DashboardEvidenceRows,
} from '../components/DashboardFields'
import { ProjectRestorationStatus } from '../components/ProjectRecordStatus'
import {
  DashboardReadError,
  getDashboardDocumentBody,
  getDashboardDocuments,
  getDashboardEvidence,
  getDashboardProgress,
  getDashboardProjects,
  getDashboardRecordStatus,
  getDashboardTask,
  getDashboardRepositoryChoices,
  bindDashboardRepository,
  downloadDashboardDocument,
  prepareDashboardDocumentDownload,
  restoreDashboardDocument,
} from '../project-dashboard-api'
import {
  previousDashboardPage,
  dashboardDuration,
  dashboardPollingEnabled,
  dashboardQueryKey,
  dashboardReviewLabel,
  dashboardTaskDepth,
  safeRepositoryUrl,
} from './project-dashboard'
import {
  dashboardTaskDetailsSchema,
  dashboardProgressSchema,
  dashboardRecordStatusSchema,
  dashboardUnifiedRecordStatusSchema,
  dashboardRestorationStatusSchema,
  type DashboardDocument,
} from './project-dashboard-contract'

test('restoration review survives an archived root and rejects false indexed completion', async () => {
  const value = {
    pending_versions: 1,
    review_versions: 1,
    current: null,
    more_reviews: false,
    review_items: [
      {
        capture_id: 'old-cut',
        publication_id: 'old-publication',
        revision: 4,
        stage: 'needs_review',
        completed_steps: 0,
        total_steps: 17,
        failure_count: 3,
        failure_code: 'team_record_git_receipt_pending',
        next_retry_at: 120,
      },
    ],
  }
  assert.equal(
    dashboardRestorationStatusSchema.parse(value).review_items[0].failure_count,
    3
  )
  assert.equal(
    dashboardRestorationStatusSchema.safeParse({
      ...value,
      current: {
        ...value.review_items[0],
        stage: 'indexed',
        completed_steps: 16,
      },
    }).success,
    false
  )
  assert.equal(
    dashboardRestorationStatusSchema.safeParse({
      ...value,
      review_items: Array.from({ length: 11 }, () => value.review_items[0]),
    }).success,
    false
  )
  const instance = createInstance()
  await instance.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { 'team-dashboard': {} } },
  })
  const html = renderToStaticMarkup(
    createElement(
      I18nextProvider,
      { i18n: instance },
      createElement(ProjectRestorationStatus, {
        value: dashboardRestorationStatusSchema.parse({
          ...value,
          more_reviews: true,
        }),
      })
    )
  )
  for (const visible of [
    'old-cut',
    'old-publication',
    'team_record_git_receipt_pending',
    'Restoration index requires review',
    'More unresolved versions remain.',
    'A verified archive or ready index does not mean document bytes have been restored.',
  ]) {
    assert.ok(
      html.includes(visible),
      `missing visible restoration evidence: ${visible}`
    )
  }
})

test('restoration keeps the fixed version, has no implicit retry and rejects false completion', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  const doc: DashboardDocument = {
    document_id: 'doc/1',
    version_id: 'v1',
    logical_path: 'docs/one.md',
    kind: 'project',
    revision: 1,
    content_sha256: 'a'.repeat(64),
    bytes: 10,
    received_at: 100,
    source_git_commit: null,
    archive_git_commit: null,
    availability: 'received',
    adopted_task_ids: [],
  }
  const version = 'fact-documents-v1:cut-1'
  let data = {
    state: 'restoring',
    version_id: 'v1',
    data_version: version,
    received_bytes: 4,
    bytes: 10,
  }
  api.defaults.adapter = async (config) => {
    calls.push(config)
    return {
      data: { success: true, data },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  const signal = new AbortController().signal
  try {
    await assert.rejects(
      restoreDashboardDocument('project-1', doc, 'documents-current', signal),
      DashboardReadError
    )
    assert.equal(calls.length, 0)
    const pending = await restoreDashboardDocument(
      'project-1',
      doc,
      version,
      signal
    )
    assert.equal(pending.state, 'restoring')
    assert.equal(
      calls.length,
      1,
      'one explicit action performs one bounded POST'
    )
    assert.equal(calls[0].method, 'post')
    assert.equal(calls[0].params.data_version, version)
    assert.match(calls[0].url ?? '', /doc%2F1\/versions\/v1\/restore$/)
    data = { ...data, state: 'ready' }
    await assert.rejects(
      restoreDashboardDocument('project-1', doc, version, signal),
      DashboardReadError
    )
    data = {
      ...data,
      received_bytes: 10,
      data_version: 'fact-documents-v1:other',
    }
    await assert.rejects(
      restoreDashboardDocument('project-1', doc, version, signal),
      DashboardReadError
    )
    data = { ...data, data_version: version }
    assert.equal(
      (await restoreDashboardDocument('project-1', doc, version, signal)).state,
      'ready'
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('captured records require their own verified receipt and preserve review gaps', () => {
  const value = {
    scope: 'captured_project_records',
    capture_id: 'saved-project-version',
    stage: 'needs_review',
    pending_captures: 2,
    review_captures: 1,
    published_steps: 5,
    audited_steps: 0,
    failure_count: 3,
    failure_code: 'team_record_git_missing_original',
    next_retry_at: null,
    git_commit: null,
    verified_at: null,
    previous_verified_capture_id: 'old-version',
    previous_verified_commit: 'a'.repeat(40),
    previous_failure_code: null,
  }
  const review = dashboardUnifiedRecordStatusSchema.parse(value)
  assert.equal(review.stage, 'needs_review')
  assert.equal(review.git_commit, null)
  assert.equal(review.previous_verified_commit, 'a'.repeat(40))
  assert.equal(
    dashboardUnifiedRecordStatusSchema.safeParse({
      ...value,
      stage: 'verified',
    }).success,
    false
  )
  assert.equal(
    dashboardUnifiedRecordStatusSchema.safeParse({
      ...value,
      scope: 'all_project_documents',
    }).success,
    false
  )
  const complete = dashboardUnifiedRecordStatusSchema.parse({
    ...value,
    stage: 'verified',
    git_commit: 'b'.repeat(40),
    verified_at: 100,
  })
  assert.equal(complete.git_commit, 'b'.repeat(40))
  assert.equal(
    dashboardUnifiedRecordStatusSchema.safeParse({
      ...value,
      pending_captures: -1,
    }).success,
    false
  )
})

test('archive status keeps unknown counts, reads only, and rejects another project', async () => {
  const value = {
    schema_version: 'team-project-record-status/v1',
    project_id: 'project/1',
    scope: 'execution_evidence',
    available: true,
    unavailable_reason: null,
    stage: 'waiting',
    capture_id: null,
    data_version: null,
    captured_at: null,
    fact_pages: null,
    fact_rows: null,
    execution_pages: null,
    published_steps: null,
    git_commit: null,
    verified_at: null,
    failure_code: null,
    next_retry_at: null,
    last_checked_at: null,
    previous_verified_capture_id: null,
    previous_verified_commit: null,
  }
  assert.equal(dashboardRecordStatusSchema.parse(value).fact_rows, null)
  assert.equal(
    dashboardRecordStatusSchema.safeParse({ ...value, fact_rows: -1 }).success,
    false
  )
  assert.equal(
    dashboardRecordStatusSchema.safeParse({
      ...value,
      scope: 'all_project_documents',
    }).success,
    false
  )
  const previous = api.defaults.adapter
  const signal = new AbortController().signal
  api.defaults.adapter = async (config) => {
    assert.equal(config.method, 'get')
    assert.equal(
      config.url,
      '/api/team/dashboard/projects/project%2F1/record-status'
    )
    assert.deepEqual(config.params, {})
    assert.equal(config.signal, signal)
    return {
      data: { success: true, data: value },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  try {
    assert.equal(
      (await getDashboardRecordStatus('project/1', signal)).stage,
      'waiting'
    )
    value.project_id = 'other-project'
    await assert.rejects(
      getDashboardRecordStatus('project/1', signal),
      (e) => e instanceof DashboardReadError && e.status === 409
    )
  } finally {
    api.defaults.adapter = previous
  }
})

function progress(projectId = 'project-1') {
  return {
    schema_version: 'team-project-progress/v1',
    project_id: projectId,
    project_name: 'Project',
    team_id: 1,
    data_version: 'version-1',
    observed_at: 100,
    source_watermark: { runs: [], document_version_ids: [], digest: 'digest' },
    freshness: 'fresh',
    coverage_gaps: ['no accepted baseline'],
    board_available: true,
    unavailable_reason: null,
    repository: null,
    archive: null,
    progress: {
      accepted: null,
      total: null,
      percent: null,
      basis: 'unknown',
      baseline_version: null,
    },
    roles: [],
    next_cursor: null,
  }
}

test('fixed document version is carried through preview and both download paths', async () => {
  const previous = api.defaults.adapter
  const bytes = new TextEncoder().encode('fixed original')
  const doc: DashboardDocument = {
    document_id: 'fixed-doc',
    version_id: 'fixed-version',
    logical_path: 'docs/design.md',
    kind: 'design',
    revision: 1,
    content_sha256: createHash('sha256').update(bytes).digest('hex'),
    bytes: bytes.length,
    received_at: 100,
    source_git_commit: null,
    archive_git_commit: null,
    availability: 'received',
    adopted_task_ids: [],
  }
  const version = 'fact-documents-v1:fixed-cut'
  const url =
    '/api/team/dashboard/projects/project-1/documents/fixed-doc/versions/fixed-version/download?data_version=fact-documents-v1%3Afixed-cut'
  api.defaults.adapter = async (config) => {
    const preview = config.url?.endsWith('/fixed-version')
    if (preview) assert.equal(config.params.data_version, version)
    else assert.equal(config.url, url)
    return {
      status: 200,
      statusText: 'OK',
      config,
      headers: {
        'x-document-sha256': doc.content_sha256,
        'content-length': String(bytes.length),
        'content-disposition': 'attachment; filename=design.md',
      },
      data: preview
        ? {
            success: true,
            data: {
              document: doc,
              content_type: 'text/plain',
              content: 'fixed original',
            },
          }
        : new Blob([bytes]),
    }
  }
  try {
    const signal = new AbortController().signal
    assert.equal(
      (
        await getDashboardDocumentBody(
          'project-1',
          doc.document_id,
          doc.version_id,
          signal,
          version
        )
      ).content,
      'fixed original'
    )
    assert.match(
      await prepareDashboardDocumentDownload('project-1', doc, signal, version),
      /data_version=fact-documents-v1%3Afixed-cut$/
    )
    assert.equal(
      await (
        await downloadDashboardDocument('project-1', doc, signal, version)
      ).text(),
      'fixed original'
    )
    api.defaults.adapter = async (config) => {
      throw new AxiosError('pending', 'ERR_BAD_REQUEST', config, undefined, {
        status: 409,
        statusText: 'Conflict',
        config,
        headers: {},
        data: { code: 'team_document_capture_pending' },
      })
    }
    await assert.rejects(
      getDashboardDocuments('project-1', 'documents-current', '', signal),
      (e) =>
        e instanceof DashboardReadError &&
        e.code === 'team_document_capture_pending'
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('dashboard unknown counts and durations remain unknown, including rendering', async () => {
  const value = dashboardProgressSchema.parse(progress())
  assert.equal(value.progress.accepted, null)
  assert.equal(value.progress.percent, null)
  assert.equal(dashboardDuration(null), null)
  assert.equal(dashboardDuration(0), '0:00:00')
  assert.equal(dashboardDuration(21_601), '6:00:01')
  const instance = createInstance()
  await instance.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { 'team-dashboard': { Unknown: 'Unknown' } } },
  })
  const html = renderToStaticMarkup(
    createElement(
      I18nextProvider,
      { i18n: instance },
      createElement(DashboardFields, {
        rows: [
          ['Accepted', null],
          ['Required', 0],
        ],
      })
    )
  )
  assert.match(html, />Unknown</)
  assert.match(html, />0</)
})

test('polling eligibility requires visible online active authenticated page', () => {
  assert.equal(dashboardPollingEnabled(true, true, true, 1), true)
  for (const value of [
    [false, true, true, 1],
    [true, false, true, 1],
    [true, true, false, 1],
    [true, true, true, undefined],
  ] as const) {
    assert.equal(
      dashboardPollingEnabled(value[0], value[1], value[2], value[3]),
      false
    )
  }
})

test('cache identity isolates account, project, task scope, snapshot and page', () => {
  const key = dashboardQueryKey(1, 'project-1', 'task:one', 'v1', 'cursor')
  for (const other of [
    dashboardQueryKey(2, 'project-1', 'task:one', 'v1', 'cursor'),
    dashboardQueryKey(1, 'project-2', 'task:one', 'v1', 'cursor'),
    dashboardQueryKey(1, 'project-1', 'task:two', 'v1', 'cursor'),
    dashboardQueryKey(1, 'project-1', 'task:one', 'v2', 'cursor'),
    dashboardQueryKey(1, 'project-1', 'task:one', 'v1', 'other'),
  ]) {
    assert.notDeepEqual(key, other)
  }
})

test('strictly more than six hours is due, never inferred as expert completion', () => {
  assert.equal(dashboardReviewLabel(null, null), 'Unknown')
  assert.equal(dashboardReviewLabel(21_600, null), 'Not due')
  assert.equal(dashboardReviewLabel(21_601, null), 'Review due; no receipt yet')
  assert.equal(
    dashboardReviewLabel(50_000, 'dispatch_deferred'),
    'dispatch_deferred'
  )
  assert.equal(dashboardReviewLabel(50_000, 'pending'), 'pending')
})

test('task hierarchy detects cycles and out-of-page parents without deleting records', () => {
  assert.deepEqual(
    dashboardTaskDepth(
      'child',
      new Map([
        ['child', 'root'],
        ['root', null],
      ])
    ),
    { depth: 1, cycle: false, missingParent: false }
  )
  assert.deepEqual(dashboardTaskDepth('child', new Map([['child', 'root']])), {
    depth: 0,
    cycle: false,
    missingParent: true,
  })
  assert.equal(
    dashboardTaskDepth(
      'child',
      new Map([
        ['child', 'root'],
        ['root', 'child'],
      ])
    ).cycle,
    true
  )
})

test('repository links never expose credentials or execute custom schemes', () => {
  assert.equal(
    safeRepositoryUrl('https://private.example/project.git'),
    'https://private.example/project.git'
  )
  for (const value of [
    'javascript:alert(1)',
    'file:///D:/secret',
    'https://sample:invalid@example.com/repo',
    'https://example.com/repo?token=secret',
    'https://example.com/repo#secret',
  ]) {
    assert.equal(safeRepositoryUrl(value), null)
  }
})

test('API requests are only GET, bounded, abortable and not shared across accounts by URL dedupe', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  api.defaults.adapter = async (config) => {
    calls.push(config)
    return {
      data: {
        success: true,
        data: { items: [], next_cursor: null, observed_at: 100 },
      },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  const first = new AbortController()
  const second = new AbortController()
  try {
    await Promise.all([
      getDashboardProjects('', first.signal),
      getDashboardProjects('', second.signal),
    ])
    assert.equal(calls.length, 2)
    assert.equal(calls[0].signal, first.signal)
    assert.equal(calls[1].signal, second.signal)
    for (const call of calls) {
      assert.equal(call.method, 'get')
      assert.equal(call.url, '/api/team/dashboard/projects')
      assert.equal(call.disableDuplicate, true)
      assert.equal(call.timeout, 15_000)
      assert.equal(call.skipErrorHandler, true)
      assert.equal(call.skipBusinessError, true)
      assert.equal(call.params.limit, 20)
    }
  } finally {
    api.defaults.adapter = previous
  }
})

test('wrong project or snapshot fails instead of displaying late/mixed data', async () => {
  const previous = api.defaults.adapter
  api.defaults.adapter = async (config) => ({
    data: { success: true, data: progress() },
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  })
  try {
    await assert.rejects(
      getDashboardProgress(
        'other-project',
        '',
        '',
        new AbortController().signal
      ),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
    await assert.rejects(
      getDashboardProgress(
        'project-1',
        'other-version',
        'next',
        new AbortController().signal
      ),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
    assert.equal(
      (
        await getDashboardProgress(
          'project-1',
          'version-1',
          'next',
          new AbortController().signal
        )
      ).data_version,
      'version-1'
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('HTTP 500 is a feature error; 401 and cancellation preserve existing handling', async () => {
  const previous = api.defaults.adapter
  try {
    for (const status of [500, 401, 403, 404]) {
      api.defaults.adapter = async (config) => {
        throw new AxiosError(
          'read failed',
          'ERR_BAD_RESPONSE',
          config,
          undefined,
          { data: {}, status, statusText: 'error', headers: {}, config }
        )
      }
      await assert.rejects(
        getDashboardProjects('', new AbortController().signal),
        (error) => {
          if (status === 401) {
            return isAxiosError(error) && error.response?.status === 401
          }
          return (
            error instanceof DashboardReadError &&
            error.status === status &&
            !isAxiosError(error)
          )
        }
      )
    }
    api.defaults.adapter = async (config) => {
      throw new CanceledError('aborted', config)
    }
    await assert.rejects(
      getDashboardProjects('', new AbortController().signal),
      (error) => error instanceof CanceledError
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('business failures and malformed payloads never become empty-success pages', async () => {
  const previous = api.defaults.adapter
  try {
    for (const data of [
      { success: false, message: 'unavailable' },
      { success: true, data: {} },
    ]) {
      api.defaults.adapter = async (config) => ({
        data,
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      })
      await assert.rejects(
        getDashboardProjects('', new AbortController().signal),
        DashboardReadError
      )
    }
  } finally {
    api.defaults.adapter = previous
  }
})

test('document and evidence directories freeze their own version, never the project progress version', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  api.defaults.adapter = async (config) => {
    calls.push(config)
    const data_version = config.url?.endsWith('evidence-versions')
      ? 'evidence-v1'
      : 'documents-v1'
    return {
      data: {
        success: true,
        data: {
          items: [],
          next_cursor: 'next',
          data_version,
          coverage_gaps: [],
        },
      },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  const signal = new AbortController().signal
  try {
    assert.equal(
      (await getDashboardDocuments('p', '', '', signal)).data_version,
      'documents-v1'
    )
    assert.equal(calls[0].params.data_version, undefined)
    await getDashboardDocuments('p', 'documents-v1', 'next', signal, 'doc')
    assert.equal(
      calls[1].url,
      '/api/team/dashboard/projects/p/documents/doc/versions'
    )
    assert.equal(calls[1].params.data_version, 'documents-v1')
    await assert.rejects(
      getDashboardDocuments('p', 'progress-v1', 'next', signal),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
    assert.equal(
      (await getDashboardEvidence('p', '', '', signal)).data_version,
      'evidence-v1'
    )
    await assert.rejects(
      getDashboardEvidence('p', 'other-version', 'next', signal),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('default repository requires explicit consent and binding uses exact project revision', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  api.defaults.adapter = async (config) => {
    calls.push(config)
    const data =
      config.method === 'get'
        ? {
            items: [
              {
                repository_id: 'provided-private',
                provider: 'registered',
                remote_url: 'https://private.example/repo.git',
                branch: 'main',
                default: true,
                authorization_required: true,
                credential_loader_configured: true,
              },
            ],
          }
        : {
            binding_id: 'binding-1',
            repository_id: 'provided-private',
            revision: 8,
            state: 'authorized',
            ai_enabled: true,
          }
    return {
      data: { success: true, data },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  const signal = new AbortController().signal
  const input = {
    repository_id: 'provided-private',
    expected_revision: 7,
    confirm_repository_authorization: false,
    ai_enabled: true,
  }
  try {
    const choices = await getDashboardRepositoryChoices(signal)
    assert.equal(choices.items[0].default, true)
    assert.equal(
      calls.length,
      1,
      'loading a default choice performs no binding'
    )
    await assert.rejects(
      bindDashboardRepository('project-1', input, signal),
      DashboardReadError
    )
    assert.equal(calls.length, 1, 'no POST before explicit user confirmation')
    const result = await bindDashboardRepository(
      'project-1',
      { ...input, confirm_repository_authorization: true },
      signal
    )
    assert.equal(result.state, 'authorized')
    assert.equal(calls[1].method, 'post')
    assert.equal(
      calls[1].url,
      '/api/team/dashboard/projects/project-1/repository'
    )
    assert.deepEqual(JSON.parse(calls[1].data as string), {
      ...input,
      confirm_repository_authorization: true,
    })
    assert.equal(calls[1].signal, signal)
  } finally {
    api.defaults.adapter = previous
  }
})

test('document download keeps authenticated API scope and verifies binary bytes before saving', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  const bytes = new Uint8Array([0, 255, 1, 13, 10])
  const doc: DashboardDocument = {
    document_id: 'doc/1',
    version_id: 'version/1',
    logical_path: 'docs/file.pdf',
    kind: 'design',
    revision: 1,
    content_sha256: createHash('sha256').update(bytes).digest('hex'),
    bytes: bytes.byteLength,
    received_at: 100,
    source_git_commit: null,
    archive_git_commit: null,
    availability: 'available',
    adopted_task_ids: [],
  }
  let response: unknown = new Blob([bytes])
  api.defaults.adapter = async (config) => {
    calls.push(config)
    return {
      data: response,
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  try {
    const signal = new AbortController().signal
    const blob = await downloadDashboardDocument('project/1', doc, signal)
    assert.deepEqual(new Uint8Array(await blob.arrayBuffer()), bytes)
    assert.equal(blob.type, 'application/octet-stream')
    assert.equal(
      calls[0].url,
      '/api/team/dashboard/projects/project%2F1/documents/doc%2F1/versions/version%2F1/download'
    )
    assert.equal(calls[0].withCredentials, true)
    assert.equal(calls[0].responseType, 'blob')
    assert.equal(calls[0].disableDuplicate, true)
    assert.equal(calls[0].timeout, 15_000)
    response = new Blob([new Uint8Array([0, 255, 1, 13, 11])])
    await assert.rejects(
      downloadDashboardDocument('project/1', doc, signal),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
    response = new Blob([bytes.slice(0, 2)])
    await assert.rejects(
      downloadDashboardDocument('project/1', doc, signal),
      DashboardReadError
    )
    response = { success: false, message: 'no original' }
    await assert.rejects(
      downloadDashboardDocument('project/1', doc, signal),
      DashboardReadError
    )
    const before = calls.length
    await assert.rejects(
      downloadDashboardDocument(
        'project/1',
        { ...doc, bytes: 8 * 1024 * 1024 + 1 },
        signal
      ),
      DashboardReadError
    )
    assert.equal(calls.length, before, 'oversize entry is not downloaded')
    const canceled = new AbortController()
    canceled.abort()
    await assert.rejects(
      downloadDashboardDocument('project/1', doc, canceled.signal)
    )
    assert.equal(calls.length, before, 'aborted request does not reach adapter')
  } finally {
    api.defaults.adapter = previous
  }
})

test('large document download checks exact version through HEAD without buffering bytes', async () => {
  const previous = api.defaults.adapter
  const calls: InternalAxiosRequestConfig[] = []
  const doc: DashboardDocument = {
    document_id: 'doc/large',
    version_id: 'version/1',
    logical_path: 'docs/large.pdf',
    kind: 'design',
    revision: 1,
    content_sha256: 'a'.repeat(64),
    bytes: 9 * 1024 * 1024,
    received_at: 100,
    source_git_commit: null,
    archive_git_commit: null,
    availability: 'received',
    adopted_task_ids: [],
  }
  let headers: Record<string, string> = {
    'content-length': String(doc.bytes),
    'x-document-sha256': doc.content_sha256,
    'content-disposition': 'attachment; filename="large.pdf"',
  }
  api.defaults.adapter = async (config) => {
    calls.push(config)
    return { data: '', status: 200, statusText: 'OK', headers, config }
  }
  try {
    const signal = new AbortController().signal
    const url = await prepareDashboardDocumentDownload('project/1', doc, signal)
    assert.equal(
      url,
      '/api/team/dashboard/projects/project%2F1/documents/doc%2Flarge/versions/version%2F1/download'
    )
    assert.equal(calls[0].method, 'head')
    assert.equal(calls[0].withCredentials, true)
    assert.equal(calls[0].responseType, undefined)
    assert.equal(calls[0].signal, signal)
    headers = { ...headers, 'x-document-sha256': 'b'.repeat(64) }
    await assert.rejects(
      prepareDashboardDocumentDownload('project/1', doc, signal),
      DashboardReadError
    )
    headers = {
      ...headers,
      'x-document-sha256': doc.content_sha256,
      'content-length': '1',
    }
    await assert.rejects(
      prepareDashboardDocumentDownload('project/1', doc, signal),
      DashboardReadError
    )
    const before = calls.length
    const canceled = new AbortController()
    canceled.abort()
    await assert.rejects(
      prepareDashboardDocumentDownload('project/1', doc, canceled.signal)
    )
    assert.equal(calls.length, before)
  } finally {
    api.defaults.adapter = previous
  }
})

test('repository binding conflict is returned without automatic retry', async () => {
  const previous = api.defaults.adapter
  let count = 0
  api.defaults.adapter = async (config) => {
    count++
    throw new AxiosError('conflict', 'ERR_BAD_REQUEST', config, undefined, {
      data: {},
      status: 409,
      statusText: 'Conflict',
      headers: {},
      config,
    })
  }
  try {
    await assert.rejects(
      bindDashboardRepository(
        'project',
        {
          repository_id: 'private',
          expected_revision: 8,
          confirm_repository_authorization: true,
          ai_enabled: true,
        },
        new AbortController().signal
      ),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
    assert.equal(count, 1)
  } finally {
    api.defaults.adapter = previous
  }
})

test('document body identity is checked; task endpoint carries snapshot and bounded cursor', async () => {
  const previous = api.defaults.adapter
  let called: InternalAxiosRequestConfig | undefined
  api.defaults.adapter = async (config) => {
    called = config
    return {
      data: { success: false, message: 'no data' },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  try {
    await assert.rejects(
      getDashboardTask(
        'project/1',
        'task/1',
        'v1',
        'next',
        new AbortController().signal
      )
    )
    assert.equal(
      called?.url,
      '/api/team/dashboard/projects/project%2F1/tasks/task%2F1'
    )
    assert.deepEqual(called?.params, {
      data_version: 'v1',
      cursor: 'next',
      limit: 30,
    })
    api.defaults.adapter = async (config) => ({
      data: {
        success: true,
        data: {
          document: {
            document_id: 'other',
            version_id: 'v1',
            logical_path: 'design.md',
            kind: 'design',
            revision: 1,
            content_sha256: 'sha',
            bytes: null,
            received_at: null,
            source_git_commit: null,
            archive_git_commit: null,
            availability: 'missing',
            adopted_task_ids: [],
          },
          content_type: 'text/plain',
          content: '<script>do not execute</script>',
        },
      },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    })
    await assert.rejects(
      getDashboardDocumentBody(
        'project-1',
        'wanted',
        'v1',
        new AbortController().signal
      ),
      (error) => error instanceof DashboardReadError && error.status === 409
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('fixed progress selects current once and document preview keeps the same cut', async () => {
  const previous = api.defaults.adapter
  const requests: InternalAxiosRequestConfig[] = []
  const value = {
    ...progress(),
    data_version: 'fact-progress-v1:cut-1',
    page_scope: 'task_page',
  }
  api.defaults.adapter = async (config) => {
    requests.push(config)
    return {
      data: { success: true, data: value },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  try {
    const page = await getDashboardProgress(
      'project-1',
      'progress-current',
      '',
      new AbortController().signal
    )
    assert.equal(page.page_scope, 'task_page')
    assert.equal(page.data_version, 'fact-progress-v1:cut-1')
    const prior = previousDashboardPage({
      version: page.data_version,
      cursors: ['', 'next-page'],
    })
    await getDashboardProgress(
      'project-1',
      prior.version,
      prior.cursors.at(-1) ?? '',
      new AbortController().signal
    )
    assert.equal(requests.at(-1)?.params.data_version, 'fact-progress-v1:cut-1')
    assert.equal(requests.at(-1)?.params.cursor, undefined)
    assert.equal(previousDashboardPage(prior).version, page.data_version)
    await assert.rejects(
      getDashboardProgress(
        'project-1',
        'fact-progress-v1:other',
        '',
        new AbortController().signal
      )
    )
    await assert.rejects(
      getDashboardDocumentBody(
        'project-1',
        'doc',
        'rev',
        new AbortController().signal,
        page.data_version
      )
    )
    assert.equal(
      requests.at(-1)?.params.data_version,
      'fact-documents-v1:cut-1'
    )
  } finally {
    api.defaults.adapter = previous
  }
})

test('execution evidence shows verified Git ciphertext identity without inventing plaintext proof', async () => {
  const old = {
    evidence_id: 'evidence',
    source_kind: 'task_result',
    source_id: 'task-a',
    source_version: 'cut-1',
    content_sha256: '',
    bytes: 100,
    relative_git_path: '',
    availability: 'indexed_not_git_verified',
  }
  const rows = dashboardTaskDetailsSchema.shape.evidence.parse([
    old,
    {
      ...old,
      evidence_id: 'verified',
      relative_git_path: 'docs/archives/object/manifest.bin',
      availability: 'git_verified_encrypted',
      git_commit: 'a'.repeat(40),
      git_remote_ref: 'refs/heads/main',
      git_sha256: 'b'.repeat(64),
      git_verified_at: 100,
      receipt_ref: 'execution-git:publication:1',
    },
  ])
  assert.equal(rows[0].git_commit, undefined)
  assert.equal(rows[1].content_sha256, '')
  assert.equal(rows[1].git_sha256, 'b'.repeat(64))
  const instance = createInstance()
  await instance.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { 'team-dashboard': { Unknown: 'Unknown' } } },
  })
  const html = renderToStaticMarkup(
    createElement(
      I18nextProvider,
      { i18n: instance },
      createElement(DashboardEvidenceRows, { items: rows })
    )
  )
  assert.match(html, /Git ciphertext SHA256/)
  assert.match(html, /docs\/archives\/object\/manifest.bin/)
  assert.ok(html.includes('a'.repeat(40)))
  assert.ok(html.includes('b'.repeat(64)))
  assert.match(html, /Unknown/)
})
