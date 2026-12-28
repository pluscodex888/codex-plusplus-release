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

import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatQuota } from '@/lib/format'

import { teamUsagePurposeLabel, teamUsageStateLabel } from '../lib/usage'
import type { TeamUsageStep, TeamUsageTokenKey } from '../usage-api'

function TeamUsageStepEvidence(props: { step: TeamUsageStep }) {
  const { t } = useTranslation()
  const step = props.step
  const snapshot = step.snapshot
  const usage = step.usage
  let sendEvidence = t('Unknown')
  if (step.model_attempt === true) sendEvidence = t('Sent')
  if (step.model_attempt === false) sendEvidence = t('Not sent')
  const tokenRows: { key: TeamUsageTokenKey; label: string }[] = [
    { key: 'input', label: t('Input tokens') },
    { key: 'output', label: t('Output tokens') },
    { key: 'cache_read', label: t('Cache read tokens') },
    { key: 'cache_write', label: t('Cache write tokens') },
    { key: 'reasoning', label: t('Reasoning tokens') },
  ]
  return (
    <details>
      <summary className='cursor-pointer'>
        {t('Execution snapshot and usage')}
      </summary>
      <dl className='mt-2 grid min-w-64 gap-2 text-xs whitespace-normal'>
        <div>
          <dt className='text-muted-foreground'>
            {t('Role name at execution')}
          </dt>
          <dd>{snapshot?.role_name || t('Unknown')}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>
            {t('Model and reasoning at execution')}
          </dt>
          <dd>
            {snapshot?.model || step.model || t('Unknown')} ·{' '}
            {snapshot?.reasoning_effort ||
              step.reasoning_effort ||
              t('Unknown')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>
            {t('Actual billing price digest')}
          </dt>
          <dd className='font-mono break-all'>
            {usage?.billing_price_digest || t('Unknown')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>
            {t('Reservation price digest')}
          </dt>
          <dd className='font-mono break-all'>
            {snapshot?.price_digest || t('Unknown')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Step identity')}</dt>
          <dd className='font-mono break-all'>{step.id}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Model send evidence')}</dt>
          <dd>{sendEvidence}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Snapshot captured at')}</dt>
          <dd>
            {snapshot
              ? new Date(snapshot.captured_at * 1000).toLocaleString()
              : t('Unknown')}
          </dd>
        </div>
        {tokenRows.map((token) => (
          <div key={token.key} className='flex justify-between gap-3'>
            <dt>{token.label}</dt>
            <dd>
              {usage?.actual && usage.tokens[token.key] !== null
                ? usage.tokens[token.key]?.toLocaleString()
                : t('Unknown')}
            </dd>
          </div>
        ))}
        <div>
          <dt className='text-muted-foreground'>{t('Usage source')}</dt>
          <dd>{usage?.source || t('Unknown')}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>
            {t('Provider usage digest')}
          </dt>
          <dd className='font-mono break-all'>
            {usage?.provider_usage_sha256 || t('Unknown')}
          </dd>
        </div>
        {usage && (
          <div>
            <dt className='text-muted-foreground'>
              {t('Provider usage semantics')}
            </dt>
            <dd>{usage.semantic || t('Unknown')}</dd>
            <dd>
              {usage.input_includes_cache
                ? t('Input includes cache tokens.')
                : t('Input excludes cache tokens.')}
            </dd>
            <dd>
              {usage.reasoning_included_in_output
                ? t('Reasoning is included in output tokens.')
                : t('Reasoning inclusion is not confirmed.')}
            </dd>
          </div>
        )}
      </dl>
    </details>
  )
}

export function TeamUsageDetails(props: { steps: TeamUsageStep[] }) {
  const { t } = useTranslation()
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t('Time')}</TableHead>
          <TableHead>{t('Role')}</TableHead>
          <TableHead>{t('Model')}</TableHead>
          <TableHead>{t('Purpose')}</TableHead>
          <TableHead>{t('Settlement')}</TableHead>
          <TableHead>{t('Recorded charges')}</TableHead>
          <TableHead>{t('Pending reservations')}</TableHead>
          <TableHead>{t('Usage details')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.steps.map((step) => (
          <TableRow key={step.id}>
            <TableCell>
              {new Date(step.created_at * 1000).toLocaleString()}
            </TableCell>
            <TableCell>
              {step.display_name || step.role_key}
              <span className='text-muted-foreground block text-xs'>
                {step.role_key}
              </span>
            </TableCell>
            <TableCell>
              {step.model || t('Unknown')}
              <span className='text-muted-foreground block text-xs'>
                {step.reasoning_effort || t('Unknown')}
              </span>
            </TableCell>
            <TableCell>{t(teamUsagePurposeLabel(step.purpose))}</TableCell>
            <TableCell>
              {t(teamUsageStateLabel(step.settlement))}
              <span className='text-muted-foreground block text-xs'>
                {t(teamUsageStateLabel(step.state))}
              </span>
            </TableCell>
            <TableCell>{formatQuota(step.recorded_quota)}</TableCell>
            <TableCell>{formatQuota(step.reserved_quota)}</TableCell>
            <TableCell>
              <TeamUsageStepEvidence step={step} />
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}
