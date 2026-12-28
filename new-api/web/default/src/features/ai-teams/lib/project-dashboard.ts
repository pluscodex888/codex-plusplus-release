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
export const dashboardNamespace = 'team-project-dashboard'

export function dashboardQueryKey(
  userId: number | undefined,
  projectId: string,
  resource: string,
  version = '',
  cursor = ''
) {
  return [
    dashboardNamespace,
    userId,
    projectId,
    resource,
    version,
    cursor,
  ] as const
}

export function dashboardPollingEnabled(
  active: boolean,
  visible: boolean,
  online: boolean,
  userId: number | undefined
): boolean {
  return active && visible && online && userId != null
}

export function dashboardTime(
  value: number | null,
  language: string
): string | null {
  if (value == null) return null
  return new Date(value * 1000).toLocaleString(language)
}

export function dashboardDuration(value: number | null): string | null {
  if (value == null) return null
  const seconds = Math.floor(Math.max(0, value))
  return `${Math.floor(seconds / 3600)}:${String(Math.floor((seconds % 3600) / 60)).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`
}

// This is display-only: a clock crossing the threshold never dispatches a review.
export function dashboardReviewLabel(
  noResultSeconds: number | null,
  state: string | null
): string {
  if (state) return state
  if (noResultSeconds == null) return 'Unknown'
  return noResultSeconds > 21_600 ? 'Review due; no receipt yet' : 'Not due'
}

export function dashboardTaskDepth(
  taskId: string,
  parents: ReadonlyMap<string, string | null>
): { depth: number; cycle: boolean; missingParent: boolean } {
  const seen = new Set([taskId])
  let parent = parents.get(taskId)
  let depth = 0
  while (parent) {
    if (seen.has(parent)) return { depth, cycle: true, missingParent: false }
    if (!parents.has(parent)) {
      return { depth, cycle: false, missingParent: true }
    }
    seen.add(parent)
    depth += 1
    parent = parents.get(parent)
  }
  return { depth, cycle: false, missingParent: false }
}

export function safeRepositoryUrl(
  value: string | null | undefined
): string | null {
  if (!value) return null
  try {
    const url = new URL(value)
    if (
      url.protocol !== 'https:' ||
      url.username ||
      url.password ||
      url.search ||
      url.hash
    ) {
      return null
    }
    return url.href
  } catch {
    return null
  }
}

// Returning to page one preserves its cut; only explicit Refresh selects current.
export function previousDashboardPage(page: {
  version: string
  cursors: string[]
}) {
  return {
    version: page.version,
    cursors: page.cursors.length > 1 ? page.cursors.slice(0, -1) : page.cursors,
  }
}
