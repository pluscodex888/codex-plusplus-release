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
  defaultTeamUsageWindow,
  parseTeamUsageWindow,
  teamUsageQueryKey,
  usageLocalDateTime,
} from '../lib/usage'
import {
  getTeamUsage,
  getTeamUsageSteps,
  isTeamUsageRangeError,
} from '../usage-api'
import { TeamUsageCharts } from './TeamUsageCharts'
import { TeamUsageCompare } from './TeamUsageCompare'
import { TeamUsageDetails } from './TeamUsageDetails'
import { TeamUsageSummary } from './TeamUsageSummary'

function ScopedTeamUsageDialog(props: {
  team: Team
  onClose: () => void
  userId: number | undefined
}) {
  const { t } = useTranslation()
  const userId = props.userId
  const [window, setWindow] = useState(defaultTeamUsageWindow)
  const [startText, setStartText] = useState(() =>
    usageLocalDateTime(window.start)
  )
  const [endText, setEndText] = useState(() => usageLocalDateTime(window.end))
  const [rangeError, setRangeError] = useState(false)
  const [cursors, setCursors] = useState<string[]>([''])
  const cursor = cursors.at(-1) ?? ''
  const summary = useQuery({
    queryKey: teamUsageQueryKey(userId, props.team.id, window, 'summary'),
    queryFn: ({ signal }) => getTeamUsage(props.team.id, window, signal),
    enabled: userId != null,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const steps = useQuery({
    queryKey: teamUsageQueryKey(userId, props.team.id, window, 'steps', cursor),
    queryFn: ({ signal }) =>
      getTeamUsageSteps(props.team.id, window, cursor, signal),
    enabled: userId != null,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const applyRange = (): void => {
    const next = parseTeamUsageWindow(startText, endText)
    if (!next) {
      setRangeError(true)
      return
    }
    setRangeError(false)
    setCursors([''])
    setWindow(next)
  }
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    >
      <DialogContent className='max-h-[90dvh] grid-cols-[minmax(0,1fr)] overflow-y-auto sm:max-w-[min(95vw,80rem)] [&>*]:min-w-0'>
        <DialogHeader>
          <DialogTitle>
            {t('Team calls and spending')} · {props.team.name}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Inspect recorded charges, real model attempts and available usage evidence for this team.'
            )}
          </DialogDescription>
        </DialogHeader>
        <form
          className='grid gap-3 sm:grid-cols-[1fr_1fr_auto]'
          onSubmit={(event) => {
            event.preventDefault()
            applyRange()
          }}
        >
          <div className='space-y-1'>
            <Label htmlFor={`usage-start-${props.team.id}`}>
              {t('Start time')}
            </Label>
            <Input
              id={`usage-start-${props.team.id}`}
              type='datetime-local'
              step='1'
              value={startText}
              onChange={(event) => setStartText(event.target.value)}
              aria-invalid={rangeError}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor={`usage-end-${props.team.id}`}>
              {t('End time (exclusive)')}
            </Label>
            <Input
              id={`usage-end-${props.team.id}`}
              type='datetime-local'
              step='1'
              value={endText}
              onChange={(event) => setEndText(event.target.value)}
              aria-invalid={rangeError}
            />
          </div>
          <Button className='self-end' type='submit'>
            {t('Apply time range')}
          </Button>
        </form>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Times are shown in {{timezone}}. Start is included, end is excluded; the maximum range is 31 days.',
            { timezone }
          )}
        </p>
        {rangeError && (
          <p role='alert' className='text-destructive'>
            {t('Choose valid start and end times within a 31-day range.')}
          </p>
        )}
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <p className='text-sm'>
            {new Date(window.start * 1000).toLocaleString()} →{' '}
            {new Date(window.end * 1000).toLocaleString()}
            {summary.data && (
              <span className='text-muted-foreground ml-2'>
                {t('As of {{time}}', {
                  time: new Date(summary.data.as_of * 1000).toLocaleString(),
                })}
              </span>
            )}
          </p>
          <Button
            variant='outline'
            disabled={summary.isFetching || steps.isFetching}
            onClick={() => {
              void summary.refetch()
              void steps.refetch()
            }}
          >
            {t('Refresh')}
          </Button>
        </div>
        {summary.isPending && <p role='status'>{t('Loading team usage...')}</p>}
        {summary.isError && (
          <p role='alert' className='text-destructive'>
            {isTeamUsageRangeError(summary.error)
              ? t(
                  'This range contains too much usage. Choose a shorter time range.'
                )
              : t('Unable to load team usage. Refresh to try again.')}
          </p>
        )}
        {summary.data && (
          <>
            <TeamUsageSummary summary={summary.data} />
            <TeamUsageCharts summary={summary.data} />
          </>
        )}
        <section
          className='space-y-3'
          aria-label={t('Paginated execution details')}
        >
          <h3 className='font-semibold'>{t('Paginated execution details')}</h3>
          {steps.isPending && (
            <p role='status'>{t('Loading execution details...')}</p>
          )}
          {steps.isError && (
            <p role='alert' className='text-destructive'>
              {isTeamUsageRangeError(steps.error)
                ? t(
                    'This range contains too much usage. Choose a shorter time range.'
                  )
                : t('Unable to load execution details. Refresh to try again.')}
            </p>
          )}
          {steps.data && <TeamUsageDetails steps={steps.data.steps} />}
          {steps.data?.steps.length === 0 && (
            <p>{t('No execution steps in this time range.')}</p>
          )}
          <div className='flex items-center justify-between gap-3'>
            <Button
              variant='outline'
              disabled={cursors.length === 1 || steps.isFetching}
              onClick={() => setCursors((current) => current.slice(0, -1))}
            >
              {t('Previous page')}
            </Button>
            <span className='text-muted-foreground text-sm'>
              {t('Page {{page}}', { page: cursors.length })}
            </span>
            <Button
              variant='outline'
              disabled={
                !steps.data?.next_cursor ||
                steps.isFetching ||
                cursors.includes(steps.data?.next_cursor || '')
              }
              onClick={() => {
                const next = steps.data?.next_cursor
                if (next && !cursors.includes(next)) {
                  setCursors((current) => [...current, next])
                }
              }}
            >
              {t('Next page')}
            </Button>
          </div>
        </section>
        <TeamUsageCompare
          key={`${userId}-${props.team.id}-${window.start}-${window.end}-${window.timezone_offset_minutes}`}
          teamId={props.team.id}
          window={window}
        />
      </DialogContent>
    </Dialog>
  )
}

export default function TeamUsageDialog(props: {
  team: Team
  onClose: () => void
}) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return (
    <ScopedTeamUsageDialog
      key={`${userId}-${props.team.id}`}
      team={props.team}
      onClose={props.onClose}
      userId={userId}
    />
  )
}
