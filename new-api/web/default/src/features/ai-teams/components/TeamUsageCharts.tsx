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
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Line,
  LineChart,
  Pie,
  PieChart,
  XAxis,
  YAxis,
} from 'recharts'

import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart'
import { formatQuota } from '@/lib/format'

import type { TeamUsageSummary } from '../usage-api'

export function TeamUsageCharts(props: { summary: TeamUsageSummary }) {
  const { t } = useTranslation()
  const roles = props.summary.roles.map((role) => ({
    ...role,
    name: role.display_name || role.role_key,
  }))
  const calls = roles.filter((role) => role.model_attempts > 0)
  const config = {
    recorded_quota: { label: t('Recorded charges'), color: 'var(--chart-1)' },
    model_attempts: {
      label: t('Sent model attempts'),
      color: 'var(--chart-2)',
    },
  }
  const trend = props.summary.trend.map((bucket) => ({
    ...bucket,
    local_time: new Date(bucket.start * 1000).toLocaleString(),
  }))
  if (props.summary.totals.steps === 0) {
    return <p>{t('No team activity in this time range.')}</p>
  }
  return (
    <div className='grid gap-4 lg:grid-cols-2'>
      <figure className='min-w-0 rounded-lg border p-3'>
        <figcaption className='mb-3 font-medium'>
          {t('Charges by role')}
        </figcaption>
        <ChartContainer config={config} className='h-64 w-full'>
          <BarChart accessibilityLayer data={roles}>
            <CartesianGrid vertical={false} />
            <XAxis dataKey='name' tickLine={false} axisLine={false} />
            <YAxis
              tickFormatter={(value: number) => formatQuota(value)}
              width={90}
            />
            <ChartTooltip
              content={
                <ChartTooltipContent
                  formatter={(value) => formatQuota(Number(value))}
                />
              }
            />
            <Bar
              dataKey='recorded_quota'
              fill='var(--color-recorded_quota)'
              radius={4}
            />
          </BarChart>
        </ChartContainer>
      </figure>
      <figure className='min-w-0 rounded-lg border p-3'>
        <figcaption className='mb-3 font-medium'>
          {t('Share of sent model attempts by role')}
        </figcaption>
        {calls.length === 0 ? (
          <p>{t('No confirmed model attempts in this time range.')}</p>
        ) : (
          <ChartContainer config={config} className='h-64 w-full'>
            <PieChart accessibilityLayer>
              <ChartTooltip content={<ChartTooltipContent nameKey='name' />} />
              <Pie
                data={calls}
                dataKey='model_attempts'
                nameKey='name'
                innerRadius={45}
                outerRadius={85}
              >
                {calls.map((role, index) => (
                  <Cell
                    key={role.role_key}
                    fill={`var(--chart-${(index % 5) + 1})`}
                  />
                ))}
              </Pie>
            </PieChart>
          </ChartContainer>
        )}
        <ul className='text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 text-xs'>
          {calls.map((role) => (
            <li key={role.role_key}>
              {role.name}: {role.model_attempts.toLocaleString()} (
              {(
                (role.model_attempts / props.summary.totals.model_attempts) *
                100
              ).toFixed(1)}
              %)
            </li>
          ))}
        </ul>
      </figure>
      <figure className='min-w-0 rounded-lg border p-3 lg:col-span-2'>
        <figcaption className='mb-3 font-medium'>
          {t('Recorded charge trend')}
        </figcaption>
        <p className='text-muted-foreground mb-3 text-xs'>
          {t(
            'Points show only time buckets with activity. Empty intervals are not connected.'
          )}
        </p>
        <ChartContainer config={config} className='h-64 w-full'>
          <LineChart accessibilityLayer data={trend}>
            <CartesianGrid vertical={false} />
            <XAxis
              dataKey='start'
              type='number'
              domain={[props.summary.start, props.summary.end]}
              tickFormatter={(value: number) =>
                new Date(value * 1000).toLocaleString()
              }
              tickLine={false}
              axisLine={false}
              minTickGap={35}
            />
            <YAxis
              tickFormatter={(value: number) => formatQuota(value)}
              width={90}
            />
            <ChartTooltip
              content={
                <ChartTooltipContent
                  labelFormatter={(value) =>
                    new Date(Number(value) * 1000).toLocaleString()
                  }
                  formatter={(value) => formatQuota(Number(value))}
                />
              }
            />
            <Line
              dataKey='recorded_quota'
              stroke='none'
              dot={{ r: 3, fill: 'var(--color-recorded_quota)' }}
              activeDot={{ r: 5 }}
            />
          </LineChart>
        </ChartContainer>
        <details className='mt-2 text-sm'>
          <summary className='cursor-pointer'>
            {t('View exact trend values')}
          </summary>
          <dl className='mt-2 grid gap-1'>
            {trend.map((bucket) => (
              <div key={bucket.start} className='flex justify-between gap-3'>
                <dt>{bucket.local_time}</dt>
                <dd>{formatQuota(bucket.recorded_quota)}</dd>
              </div>
            ))}
          </dl>
        </details>
      </figure>
    </div>
  )
}
