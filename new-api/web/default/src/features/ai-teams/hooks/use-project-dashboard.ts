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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'

import {
  dashboardPollingEnabled,
  dashboardQueryKey,
} from '../lib/project-dashboard'

export function useDashboardVisibility(
  active: boolean,
  userId: number | undefined
) {
  const [visible, setVisible] = useState(
    () =>
      typeof document === 'undefined' || document.visibilityState === 'visible'
  )
  const [online, setOnline] = useState(
    () => typeof navigator === 'undefined' || navigator.onLine
  )
  useEffect(() => {
    const visibility = () => setVisible(document.visibilityState === 'visible')
    const connectivity = () => setOnline(navigator.onLine)
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('online', connectivity)
    window.addEventListener('offline', connectivity)
    return () => {
      document.removeEventListener('visibilitychange', visibility)
      window.removeEventListener('online', connectivity)
      window.removeEventListener('offline', connectivity)
    }
  }, [])
  return {
    enabled: dashboardPollingEnabled(active, visible, online, userId),
    online,
  }
}

export function useDashboardQuery<T>(props: {
  userId: number | undefined
  projectId?: string
  resource: string
  version?: string
  cursor?: string
  enabled: boolean
  poll?: boolean
  read: (signal: AbortSignal) => Promise<T>
}) {
  const client = useQueryClient()
  const projectId = props.projectId ?? ''
  const version = props.version ?? ''
  const cursor = props.cursor ?? ''
  const key = dashboardQueryKey(
    props.userId,
    projectId,
    props.resource,
    version,
    cursor
  )
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => props.read(signal),
    enabled: props.enabled,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchInterval: props.enabled && props.poll ? 20_000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const resource = props.resource
  const userId = props.userId
  useEffect(() => {
    const exactKey = dashboardQueryKey(
      userId,
      projectId,
      resource,
      version,
      cursor
    )
    if (!props.enabled) {
      void client.cancelQueries({ queryKey: exactKey, exact: true })
    }
    return () => {
      void client.cancelQueries({ queryKey: exactKey, exact: true })
    }
  }, [client, userId, projectId, resource, version, cursor, props.enabled])
  return query
}
