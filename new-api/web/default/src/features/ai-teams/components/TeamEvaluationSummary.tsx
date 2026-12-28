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

import type { EvaluationSummary } from '../evaluation-summary-api'
import { evaluationNamespace } from '../evaluation-summary-i18n'

export function TeamEvaluationSummary(props: { summary: EvaluationSummary }) {
  const { t } = useTranslation(evaluationNamespace)
  const summary = props.summary
  return (
    <section className='space-y-4' aria-label={t('Evaluation summary')}>
      <p className='font-medium'>{t(summary.state)}</p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Scores and complete evidence do not constitute business acceptance.'
        )}
      </p>
      <dl className='grid grid-cols-2 gap-3 text-sm'>
        <dt>{t('Composite score')}</dt>
        <dd>
          {summary.composite_score == null
            ? t('Unavailable')
            : summary.composite_score.toLocaleString(undefined, {
                maximumFractionDigits: 2,
              })}
        </dd>
        <dt>{t('Quality score')}</dt>
        <dd>{summary.quality_score ?? t('Not assessed')}</dd>
        <dt>{t('Frozen weights (quality / cost / time)')}</dt>
        <dd>
          {summary.weights.quality}% / {summary.weights.cost}% /{' '}
          {summary.weights.time}%
        </dd>
        <dt>{t('Recorded quota')}</dt>
        <dd>{summary.totals.recorded_quota.toLocaleString()}</dd>
        <dt>{t('Recorded relay duration (ms)')}</dt>
        <dd>{summary.relay_duration_ms.toLocaleString()}</dd>
        <dt>{t('Steps with duration / total')}</dt>
        <dd>
          {summary.known_duration_steps} / {summary.totals.steps}
        </dd>
        <dt>{t('Frozen cost target (quota)')}</dt>
        <dd>
          {summary.scoring_scale?.cost_target_quota.toLocaleString() ??
            t('Not frozen')}
        </dd>
        <dt>{t('Frozen relay duration target (ms)')}</dt>
        <dd>
          {summary.scoring_scale?.relay_time_target_ms.toLocaleString() ??
            t('Not frozen')}
        </dd>
      </dl>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Duration sums recorded relay requests; it is not elapsed wall time. Missing durations are excluded.'
        )}
      </p>
      {summary.gaps.length > 0 && (
        <section className='space-y-2'>
          <h3 className='font-semibold'>{t('Missing evidence')}</h3>
          <ul className='list-inside list-disc break-words'>
            {summary.gaps.map((gap) => {
              const separator = gap.indexOf(':')
              const code = separator < 0 ? gap : gap.slice(0, separator)
              const detail = separator < 0 ? '' : gap.slice(separator + 1)
              return (
                <li key={gap}>
                  {t(code)}
                  {detail && `: ${detail}`}
                </li>
              )
            })}
          </ul>
        </section>
      )}
      <section className='space-y-2'>
        <h3 className='font-semibold'>{t('Role assessments')}</h3>
        {summary.roles.map((role) => (
          <article
            key={role.role_key}
            className='space-y-1 rounded-md border p-3 break-words'
          >
            <h4 className='font-medium'>
              {role.role_key} · {role.model}
            </h4>
            <p>
              {t('Score')}: {role.assessment?.score ?? t('Not assessed')}
            </p>
            {role.assessment && (
              <>
                <p>{role.assessment.reason}</p>
                <p className='text-muted-foreground text-xs'>
                  {t('Evidence references')}:{' '}
                  {role.assessment.evidence_refs.join(', ')}
                </p>
              </>
            )}
          </article>
        ))}
      </section>
      <details className='text-sm break-all'>
        <summary className='cursor-pointer'>
          {t('Frozen document evidence')}
        </summary>
        {summary.evidence.map((evidence) => (
          <dl
            key={evidence.id}
            className='my-3 grid gap-1 rounded-md border p-3'
          >
            <dt>{t('Document')}</dt>
            <dd>{evidence.id}</dd>
            <dt>SHA256</dt>
            <dd>{evidence.sha256}</dd>
            <dt>{t('Document version')}</dt>
            <dd>{evidence.document_version_id}</dd>
            <dt>{t('Archive state')}</dt>
            <dd>{evidence.archive_state}</dd>
            <dt>{t('Git commit')}</dt>
            <dd>{evidence.archive_git_commit || t('Not archived')}</dd>
          </dl>
        ))}
      </details>
    </section>
  )
}
