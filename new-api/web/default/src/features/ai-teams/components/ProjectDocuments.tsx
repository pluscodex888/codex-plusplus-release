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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { useDashboardQuery } from '../hooks/use-project-dashboard'
import { dashboardTime } from '../lib/project-dashboard'
import type { DashboardDocument } from '../lib/project-dashboard-contract'
import {
  dashboardDocumentVersion,
  getDashboardDocumentBody,
  getDashboardDocuments,
  getDashboardEvidence,
  isDashboardAccessError,
  downloadDashboardDocument,
  prepareDashboardDocumentDownload,
  restoreDashboardDocument,
} from '../project-dashboard-api'
import { dashboardTranslationNamespace } from '../project-dashboard-i18n'
import {
  DashboardError,
  DashboardEvidenceRows,
  DashboardFields,
  DashboardPagination,
} from './DashboardFields'

type Scope = {
  userId: number | undefined
  projectId: string
  version: string
  enabled: boolean
}

function DocumentRestore(
  props: Scope & { document: DashboardDocument; onReady: () => void }
) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [progress, setProgress] = useState<Awaited<
    ReturnType<typeof restoreDashboardDocument>
  > | null>(null)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  useEffect(() => {
    if (!props.enabled) active.current?.abort()
  }, [props.enabled])
  if (!props.version.startsWith('fact-documents-v1:')) return null
  return (
    <div className='space-y-2'>
      <Button
        type='button'
        variant='outline'
        disabled={!props.enabled || busy}
        onClick={async () => {
          if (active.current) return
          const controller = new AbortController()
          active.current = controller
          setBusy(true)
          setError(null)
          try {
            const next = await restoreDashboardDocument(
              props.projectId,
              props.document,
              props.version,
              controller.signal
            )
            if (controller.signal.aborted) return
            setProgress(next)
            if (next.state === 'ready') props.onReady()
          } catch (failure) {
            if (!controller.signal.aborted) setError(failure)
          } finally {
            active.current = null
            setBusy(false)
          }
        }}
      >
        {t(
          busy ? 'Restoring archived original...' : 'Restore archived original'
        )}
      </Button>
      {progress && (
        <p role='status'>
          {t(
            progress.state === 'ready'
              ? 'Original restored. Preview or download it.'
              : 'Restoration is saved. Continue with the restore button.'
          )}{' '}
          {progress.received_bytes} / {progress.bytes} {t('Bytes')}
        </p>
      )}
      <DashboardError error={error} />
    </div>
  )
}

function DocumentDownload(props: Scope & { document: DashboardDocument }) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [browserDownloadStarted, setBrowserDownloadStarted] = useState(false)
  const active = useRef<AbortController | null>(null)
  const objectURL = useRef<string | null>(null)
  useEffect(
    () => () => {
      active.current?.abort()
      if (objectURL.current) URL.revokeObjectURL(objectURL.current)
    },
    []
  )
  useEffect(() => {
    if (!props.enabled) active.current?.abort()
  }, [props.enabled])
  return (
    <div className='space-y-2'>
      <Button
        type='button'
        variant='outline'
        disabled={!props.enabled || busy}
        onClick={async () => {
          if (active.current) return
          const controller = new AbortController()
          active.current = controller
          setBusy(true)
          setError(null)
          setBrowserDownloadStarted(false)
          try {
            if ((props.document.bytes ?? 0) > 8 * 1024 * 1024) {
              const url = await prepareDashboardDocumentDownload(
                props.projectId,
                props.document,
                controller.signal,
                props.version
              )
              if (controller.signal.aborted) return
              const link = document.createElement('a')
              link.href = url
              link.download = ''
              link.click()
              setBrowserDownloadStarted(true)
              return
            }
            const blob = await downloadDashboardDocument(
              props.projectId,
              props.document,
              controller.signal,
              props.version
            )
            if (controller.signal.aborted) return
            if (objectURL.current) URL.revokeObjectURL(objectURL.current)
            const url = URL.createObjectURL(blob)
            objectURL.current = url
            const link = document.createElement('a')
            link.href = url
            const filename =
              props.document.logical_path.split(/[\\/]/).at(-1) ||
              'project-document'
            link.download = Array.from(filename, (character) =>
              character.charCodeAt(0) < 32 ||
              character.charCodeAt(0) === 127 ||
              /[<>:"|?*]/.test(character)
                ? '_'
                : character
            ).join('')
            link.click()
          } catch (failure) {
            if (!controller.signal.aborted) setError(failure)
          } finally {
            active.current = null
            setBusy(false)
          }
        }}
      >
        {t(busy ? 'Downloading...' : 'Download original')}
      </Button>
      <DashboardError error={error} />
      {browserDownloadStarted && (
        <p role='status'>
          {t('Download started. Check or cancel it in your browser downloads.')}
        </p>
      )}
    </div>
  )
}

export function DashboardDocumentItem(
  props: Scope & { document: DashboardDocument; history?: boolean }
) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const [open, setOpen] = useState(false)
  const [readBody, setReadBody] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const doc = props.document
  const canPreview =
    doc.bytes !== null &&
    doc.bytes <= 1024 * 1024 &&
    /\.(md|mdx|markdown|txt|rst|adoc|json|ya?ml|csv|tsv)$/i.test(
      doc.logical_path
    )
  const body = useDashboardQuery({
    userId: props.userId,
    projectId: props.projectId,
    resource: `document:${doc.document_id}`,
    version: `${props.version}:${doc.version_id}`,
    enabled: props.enabled && open && readBody,
    read: (signal) =>
      getDashboardDocumentBody(
        props.projectId,
        doc.document_id,
        doc.version_id,
        signal,
        props.version
      ),
  })
  return (
    <details
      className='rounded border p-3'
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className='cursor-pointer break-all'>
        {doc.logical_path} · {t('Revision')} {doc.revision} ·{' '}
        {t(doc.availability)}
      </summary>
      <div className='mt-3 space-y-3'>
        <DashboardFields
          rows={[
            ['Document ID', doc.document_id],
            ['Version ID', doc.version_id],
            ['Kind', doc.kind],
            ['Content SHA256', doc.content_sha256],
            ['Bytes', doc.bytes],
            ['Received at', dashboardTime(doc.received_at, i18n.language)],
            ['Source commit', doc.source_git_commit],
            ['Archive commit', doc.archive_git_commit],
            ['Adopted by tasks', doc.adopted_task_ids.join(', ')],
          ]}
        />
        <p className='text-muted-foreground'>
          {t('Received does not mean adopted or accepted.')}
        </p>
        <DocumentDownload {...props} enabled={props.enabled && open} />
        <DocumentRestore
          key={`${props.userId}:${props.projectId}:${props.version}:${doc.version_id}`}
          {...props}
          enabled={props.enabled && open}
          onReady={() => {
            if (readBody) void body.refetch()
          }}
        />
        {!canPreview && (
          <p className='text-muted-foreground'>
            {t('Use the original download for binary or large documents.')}
          </p>
        )}
        {canPreview && !readBody && (
          <Button
            type='button'
            variant='outline'
            onClick={() => setReadBody(true)}
          >
            {t('Read document body')}
          </Button>
        )}
        <DashboardError error={body.error} />
        {readBody && body.isPending && <p role='status'>{t('Loading...')}</p>}
        {readBody && body.data && !isDashboardAccessError(body.error) && (
          <pre className='bg-muted max-h-96 overflow-auto rounded p-3 break-words whitespace-pre-wrap'>
            {body.data.content}
          </pre>
        )}
        {props.history !== false && (
          <details
            onToggle={(event) => setHistoryOpen(event.currentTarget.open)}
          >
            <summary className='cursor-pointer'>
              {t('Document versions')}
            </summary>
            {historyOpen && (
              <ProjectDocuments
                userId={props.userId}
                projectId={props.projectId}
                version={props.version}
                enabled={props.enabled && open}
                documentId={doc.document_id}
              />
            )}
          </details>
        )}
      </div>
    </details>
  )
}

export function ProjectDocuments(props: Scope & { documentId?: string }) {
  const { t } = useTranslation(dashboardTranslationNamespace)
  const [page, setPage] = useState({
    version: dashboardDocumentVersion(props.version) || 'documents-current',
    cursors: [''],
  })
  const cursor = page.cursors.at(-1) ?? ''
  const query = useDashboardQuery({
    ...props,
    resource: props.documentId
      ? `document-versions:${props.documentId}`
      : 'documents',
    version: page.version,
    cursor,
    read: (signal) =>
      getDashboardDocuments(
        props.projectId,
        page.version,
        cursor,
        signal,
        props.documentId
      ),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return (
    <section className='space-y-3'>
      <h3 className='text-lg font-semibold'>
        {t(props.documentId ? 'Document versions' : 'Project documents')}
      </h3>
      <DashboardError error={query.error} hasData={!!value} />
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      {value && (
        <>
          <DashboardFields rows={[['Data version', value.data_version]]} />
          {value.coverage_gaps.length > 0 && (
            <p className='text-amber-700 dark:text-amber-400'>
              {t('Coverage gaps')}: {value.coverage_gaps.join(', ')}
            </p>
          )}
          {value.items.length === 0 && <p>{t('No records received')}</p>}
          {value.items.map((document) => (
            <DashboardDocumentItem
              key={document.version_id}
              userId={props.userId}
              projectId={props.projectId}
              document={document}
              version={value.data_version}
              history={!props.documentId}
              enabled={props.enabled}
            />
          ))}
          <DashboardPagination
            busy={query.isFetching}
            hasPrevious={page.cursors.length > 1}
            hasNext={!!value.next_cursor}
            previous={() =>
              setPage((current) => ({
                version: current.version,
                cursors: current.cursors.slice(0, -1),
              }))
            }
            next={() => {
              const next = value.next_cursor
              if (next) {
                setPage((current) => ({
                  version: value.data_version,
                  cursors: [...current.cursors, next],
                }))
              }
            }}
          />
        </>
      )}
    </section>
  )
}

export function ProjectEvidenceVersions(props: Scope) {
  const { t, i18n } = useTranslation(dashboardTranslationNamespace)
  const [page, setPage] = useState({ version: '', cursors: [''] })
  const cursor = page.cursors.at(-1) ?? ''
  const query = useDashboardQuery({
    ...props,
    resource: 'evidence-versions',
    version: page.version,
    cursor,
    read: (signal) =>
      getDashboardEvidence(props.projectId, page.version, cursor, signal),
  })
  const value = isDashboardAccessError(query.error) ? undefined : query.data
  return (
    <section className='space-y-3'>
      <h3 className='text-lg font-semibold'>{t('Evidence versions')}</h3>
      <DashboardError error={query.error} hasData={!!value} />
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      {value && (
        <>
          <DashboardFields rows={[['Data version', value.data_version]]} />
          {value.items.length === 0 && <p>{t('No records received')}</p>}
          {value.items.map((item) => (
            <details key={item.data_version} className='rounded border p-3'>
              <summary className='cursor-pointer break-all'>
                {item.data_version} · {t(item.archive?.state ?? 'Unknown')}
              </summary>
              <div className='mt-3 space-y-3'>
                <DashboardFields
                  rows={[
                    [
                      'Observed at',
                      dashboardTime(item.captured_at, i18n.language),
                    ],
                    ['Repository', item.repository?.repository_id],
                    ['Branch', item.repository?.branch],
                    ['Archive commit', item.archive?.git_commit],
                    ['Verified commit', item.verified_remote_commit],
                    ['Verified reference', item.verified_remote_ref],
                    ['Manifest SHA256', item.archive?.manifest_sha256],
                    [
                      'Verified at',
                      dashboardTime(
                        item.archive?.verified_at ?? null,
                        i18n.language
                      ),
                    ],
                  ]}
                />
                {item.coverage_gaps.length > 0 && (
                  <p>
                    {t('Coverage gaps')}: {item.coverage_gaps.join(', ')}
                  </p>
                )}
                <DashboardEvidenceRows items={item.evidence} />
              </div>
            </details>
          ))}
          <DashboardPagination
            busy={query.isFetching}
            hasPrevious={page.cursors.length > 1}
            hasNext={!!value.next_cursor}
            previous={() =>
              setPage((current) => ({
                version: current.version,
                cursors: current.cursors.slice(0, -1),
              }))
            }
            next={() => {
              const next = value.next_cursor
              if (next) {
                setPage((current) => ({
                  version: value.data_version,
                  cursors: [...current.cursors, next],
                }))
              }
            }}
          />
        </>
      )}
    </section>
  )
}
