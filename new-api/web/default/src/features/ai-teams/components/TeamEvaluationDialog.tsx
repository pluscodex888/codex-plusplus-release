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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuthStore } from '@/stores/auth-store'

import type { Team } from '../api'
import {
  evaluationSelectionSchema,
  getEvaluationSummary,
  type EvaluationSelection,
} from '../evaluation-summary-api'
import { evaluationNamespace } from '../evaluation-summary-i18n'
import { TeamEvaluationSummary } from './TeamEvaluationSummary'

function ScopedEvaluationDialog(props: {
  team: Team
  userId: number
  onClose: () => void
}) {
  const { t } = useTranslation(evaluationNamespace)
  const [selection, setSelection] = useState<EvaluationSelection | null>(null)
  const [invalid, setInvalid] = useState(false)
  const summary = useQuery({
    queryKey: [
      'ai-team-evaluation-summary',
      props.userId,
      props.team.id,
      selection,
    ],
    queryFn: ({ signal }) => {
      if (!selection) throw new Error('Evaluation selection required')
      return getEvaluationSummary(props.team.id, selection, signal)
    },
    enabled: selection !== null,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    >
      <DialogContent className='max-h-[90dvh] grid-cols-[minmax(0,1fr)] overflow-y-auto sm:max-w-3xl [&>*]:min-w-0'>
        <DialogHeader>
          <DialogTitle>
            {t('Evaluation scores')} · {props.team.name}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Read an existing plan and result. An optional review selects that exact assessment. No execution is started.'
            )}
          </DialogDescription>
        </DialogHeader>
        <form
          className='space-y-3'
          onSubmit={(event) => {
            event.preventDefault()
            const form = new FormData(event.currentTarget)
            const parsed = evaluationSelectionSchema.safeParse(
              Object.fromEntries(form)
            )
            setInvalid(!parsed.success)
            if (parsed.success) setSelection(parsed.data)
          }}
        >
          <Label htmlFor='evaluation-plan'>{t('Plan ID')}</Label>
          <Input id='evaluation-plan' name='planId' required maxLength={64} />
          <Label htmlFor='evaluation-result'>{t('Result ID')}</Label>
          <Input
            id='evaluation-result'
            name='resultId'
            required
            maxLength={64}
          />
          <Label htmlFor='evaluation-review'>{t('Review ID (optional)')}</Label>
          <Input id='evaluation-review' name='reviewId' maxLength={64} />
          {invalid && (
            <p role='alert'>
              {t('Enter valid plan and result IDs (up to 64 characters).')}
            </p>
          )}
          <Button type='submit'>{t('Read evaluation')}</Button>
        </form>
        {selection && (
          <p className='text-sm break-all'>
            {t('Selected documents')}: {selection.planId} / {selection.resultId}{' '}
            / {selection.reviewId || t('No review selected')}
          </p>
        )}
        {selection && summary.isPending && (
          <p role='status'>{t('Loading evaluation...')}</p>
        )}
        {summary.isError && (
          <p role='alert'>
            {t(
              'Unable to read this evaluation. Check the selected documents and account.'
            )}
          </p>
        )}
        {selection && (
          <Button
            variant='outline'
            disabled={summary.isFetching}
            onClick={() => {
              void summary.refetch()
            }}
          >
            {t('Refresh')}
          </Button>
        )}
        {summary.isSuccess && <TeamEvaluationSummary summary={summary.data} />}
      </DialogContent>
    </Dialog>
  )
}

export default function TeamEvaluationDialog(props: {
  team: Team
  onClose: () => void
}) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  if (userId == null) return null
  return (
    <ScopedEvaluationDialog
      key={`${userId}-${props.team.id}`}
      {...props}
      userId={userId}
    />
  )
}
