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
import { useTranslation } from 'react-i18next'

import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatQuota } from '@/lib/format'

import {
  teamUsagePurposeLabel,
  teamUsageStateLabel,
  usageTokenValue,
} from '../lib/usage'
import type {
  TeamUsageSummary as UsageSummary,
  TeamUsageTokenKey,
  TeamUsageTotals,
} from '../usage-api'

export function TeamUsageTokenCounter(props: {
  counter: TeamUsageTotals['tokens'][TeamUsageTokenKey]
  steps: number
}) {
  const { t } = useTranslation()
  const value = usageTokenValue(props.counter)
  return (
    <span>
      {value === null ? t('Unknown') : value.toLocaleString()}
      <span className='text-muted-foreground block text-xs'>
        {t('Usage coverage: {{known}} / {{total}} steps', {
          known: props.counter.known_steps,
          total: props.steps,
        })}
      </span>
    </span>
  )
}

export function TeamUsageSummary(props: { summary: UsageSummary }) {
  const { t } = useTranslation()
  const totals = props.summary.totals
  const metrics = [
    { label: t('Recorded charges'), value: formatQuota(totals.recorded_quota) },
    {
      label: t('Pending reservations'),
      value: formatQuota(totals.reserved_quota),
    },
    {
      label: t('Sent model attempts'),
      value: totals.model_attempts.toLocaleString(),
    },
    { label: t('Logical tasks'), value: totals.logical_tasks.toLocaleString() },
    {
      label: t('Unsettled steps'),
      value: totals.unsettled_steps.toLocaleString(),
    },
    {
      label: t('Historical steps without evidence'),
      value: totals.historical_unknown_steps.toLocaleString(),
    },
  ]
  const tokenColumns: { key: TeamUsageTokenKey; label: string }[] = [
    { key: 'input', label: t('Input tokens') },
    { key: 'output', label: t('Output tokens') },
    { key: 'cache_read', label: t('Cache read tokens') },
    { key: 'cache_write', label: t('Cache write tokens') },
    { key: 'reasoning', label: t('Reasoning tokens') },
  ]
  return (
    <div className='space-y-4'>
      <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
        {metrics.map((metric) => (
          <Card key={metric.label}>
            <CardHeader className='pb-2'>
              <CardTitle className='text-muted-foreground text-sm'>
                {metric.label}
              </CardTitle>
            </CardHeader>
            <CardContent className='text-xl font-semibold tabular-nums'>
              {metric.value}
            </CardContent>
          </Card>
        ))}
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Recorded charges include confirmed charges on unresolved or discarded work. Reservations are pending holds, not spending.'
        )}{' '}
        {t(
          'Execution steps: {{steps}}; attempts without send evidence: {{unknown}}.',
          { steps: totals.steps, unknown: totals.unknown_attempt_steps }
        )}
      </p>
      <div
        className='flex flex-wrap gap-3 text-sm'
        aria-label={t('Step outcomes')}
      >
        <span>
          {t('Settled steps')}: {totals.settled_steps.toLocaleString()}
        </span>
        {Object.entries(totals.states).map(([state, count]) => (
          <span key={state}>
            {t(teamUsageStateLabel(state))}: {count.toLocaleString()}
            {totals.steps > 0 &&
              ` (${((count / totals.steps) * 100).toFixed(1)}%)`}
          </span>
        ))}
      </div>
      <div className='grid gap-3 sm:grid-cols-3 lg:grid-cols-5'>
        {tokenColumns.map((column) => (
          <div key={column.key} className='rounded-lg border p-3'>
            <div className='text-muted-foreground mb-1 text-sm'>
              {column.label}
            </div>
            <TeamUsageTokenCounter
              counter={totals.tokens[column.key]}
              steps={totals.steps}
            />
          </div>
        ))}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Missing usage stays unknown. Input totals include cache reads and writes; output totals include reasoning. These detail counters must not be added again.'
        )}
      </p>
      <h3 className='font-semibold'>{t('Role usage and charges')}</h3>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('Role')}</TableHead>
            <TableHead>{t('Recorded charges')}</TableHead>
            <TableHead>{t('Share of recorded charges')}</TableHead>
            <TableHead>{t('Sent model attempts')}</TableHead>
            <TableHead>{t('Unsettled steps')}</TableHead>
            {tokenColumns.map((column) => (
              <TableHead key={column.key}>{column.label}</TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {props.summary.roles.map((role) => (
            <TableRow key={role.role_key}>
              <TableCell>
                <span>{role.display_name || role.role_key}</span>
                <span className='text-muted-foreground block text-xs'>
                  {role.role_key}
                </span>
              </TableCell>
              <TableCell>{formatQuota(role.recorded_quota)}</TableCell>
              <TableCell>
                {totals.recorded_quota > 0
                  ? `${((role.recorded_quota / totals.recorded_quota) * 100).toFixed(1)}%`
                  : t('No recorded charges')}
              </TableCell>
              <TableCell>{role.model_attempts.toLocaleString()}</TableCell>
              <TableCell>{role.unsettled_steps.toLocaleString()}</TableCell>
              {tokenColumns.map((column) => (
                <TableCell key={column.key}>
                  <TeamUsageTokenCounter
                    counter={role.tokens[column.key]}
                    steps={role.steps}
                  />
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <details className='rounded-lg border p-3'>
        <summary className='cursor-pointer font-medium'>
          {t('Breakdown by purpose')}
        </summary>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('Purpose')}</TableHead>
              <TableHead>{t('Recorded charges')}</TableHead>
              <TableHead>{t('Sent model attempts')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {props.summary.purposes.map((purpose) => (
              <TableRow key={purpose.purpose}>
                <TableCell>
                  {t(teamUsagePurposeLabel(purpose.purpose))}
                </TableCell>
                <TableCell>{formatQuota(purpose.recorded_quota)}</TableCell>
                <TableCell>{purpose.model_attempts.toLocaleString()}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </details>
    </div>
  )
}
