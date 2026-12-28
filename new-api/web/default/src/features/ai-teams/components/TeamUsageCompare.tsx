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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import { formatQuota } from '@/lib/format'

import {
  distinctTeamUsagePrices,
  parseComparisonModels,
  teamUsageExclusionLabel,
  teamUsagePriceKey,
  type TeamUsageWindow,
} from '../lib/usage'
import {
  compareTeamUsage,
  isTeamUsageRangeError,
  type TeamUsageCompareResult,
} from '../usage-api'

export function TeamUsageComparisonResult(props: {
  result: TeamUsageCompareResult
}) {
  const { t } = useTranslation()
  const amount = (value: number | null): string =>
    value === null ? t('Cannot estimate') : formatQuota(value)
  return (
    <div className='space-y-3'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Estimate only: keeps observed token quantities and reasoning effort, using current target prices and the target model’s only available billing group. Tokenizers, output quality and cache hits may differ. This does not change the ledger.'
        )}
      </p>
      <p className='text-muted-foreground text-xs'>
        {t('Prices observed at {{time}}', {
          time: new Date(props.result.as_of * 1000).toLocaleString(),
        })}
      </p>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('Comparison model')}</TableHead>
            <TableHead>{t('Estimated charge')}</TableHead>
            <TableHead>{t('Actual charge for matched steps')}</TableHead>
            <TableHead>{t('Estimated difference')}</TableHead>
            <TableHead>{t('Comparison coverage')}</TableHead>
            <TableHead>{t('Exclusions and price evidence')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {props.result.comparisons.map((comparison) => (
            <TableRow key={comparison.model}>
              <TableCell>{comparison.model}</TableCell>
              <TableCell>{amount(comparison.estimated_quota)}</TableCell>
              <TableCell>{amount(comparison.source_quota)}</TableCell>
              <TableCell>{amount(comparison.difference_quota)}</TableCell>
              <TableCell>
                {t('{{matched}} matched; {{excluded}} excluded', {
                  matched: comparison.matched_steps,
                  excluded: comparison.excluded_steps,
                })}
              </TableCell>
              <TableCell>
                <details>
                  <summary className='cursor-pointer'>
                    {t('Inspect comparison basis')}
                  </summary>
                  <div className='mt-2 max-w-lg space-y-2 text-xs whitespace-normal'>
                    <p>
                      {t('Per-call portion')}:{' '}
                      {amount(
                        comparison.matched_steps > 0
                          ? (comparison.components.per_call_quota ?? 0)
                          : null
                      )}
                    </p>
                    <p>
                      {t('Token-priced portion')}:{' '}
                      {amount(
                        comparison.matched_steps > 0
                          ? (comparison.components.token_quota ?? 0)
                          : null
                      )}
                    </p>
                    <ul>
                      {Object.entries(comparison.exclusions).map(
                        ([reason, count]) => (
                          <li key={reason}>
                            {t(teamUsageExclusionLabel(reason))}: {count}
                          </li>
                        )
                      )}
                    </ul>
                    {distinctTeamUsagePrices(comparison.prices).map((price) => (
                      <div
                        key={teamUsagePriceKey(price)}
                        className='border-t pt-2'
                      >
                        <p>
                          {price.model} ·{' '}
                          {price.reasoning_effort || t('Unknown')}
                        </p>
                        <p>
                          {t('Billing group')}: {price.group || t('Unknown')}
                        </p>
                        <p className='font-mono break-all'>
                          {price.price_digest}
                        </p>
                      </div>
                    ))}
                  </div>
                </details>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Differences compare only the same matched steps. Excluded steps are not treated as free or included in estimated savings.'
        )}
      </p>
    </div>
  )
}

export function TeamUsageCompare(props: {
  teamId: number
  window: TeamUsageWindow
}) {
  const { t } = useTranslation()
  const [modelText, setModelText] = useState('')
  const [invalid, setInvalid] = useState(false)
  const query = useMutation({
    mutationKey: [
      'ai-team-usage-compare',
      props.teamId,
      props.window.start,
      props.window.end,
    ],
    mutationFn: (models: string[]) =>
      compareTeamUsage(props.teamId, props.window, models),
  })
  return (
    <section
      className='space-y-3 rounded-lg border p-4'
      aria-label={t('Compare model prices')}
    >
      <h3 className='font-semibold'>{t('Compare model prices')}</h3>
      <form
        className='space-y-2'
        onSubmit={(event) => {
          event.preventDefault()
          const models = parseComparisonModels(modelText)
          setInvalid(models === null)
          if (models) query.mutate(models)
        }}
      >
        <Label htmlFor={`usage-compare-models-${props.teamId}`}>
          {t('Up to five model names, separated by commas or new lines')}
        </Label>
        <Textarea
          id={`usage-compare-models-${props.teamId}`}
          value={modelText}
          onChange={(event) => setModelText(event.target.value)}
          disabled={query.isPending}
          aria-invalid={invalid}
        />
        {invalid && (
          <p role='alert' className='text-destructive'>
            {t('Enter one to five distinct model names.')}
          </p>
        )}
        <Button type='submit' disabled={query.isPending}>
          {query.isPending
            ? t('Estimating...')
            : t('Estimate with these prices')}
        </Button>
      </form>
      {query.isError && (
        <p role='alert' className='text-destructive'>
          {isTeamUsageRangeError(query.error)
            ? t(
                'This range contains too much usage. Choose a shorter time range.'
              )
            : t(
                'Unable to estimate this comparison. Check the models and try again.'
              )}
        </p>
      )}
      {query.data && <TeamUsageComparisonResult result={query.data} />}
    </section>
  )
}
