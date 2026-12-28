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
/** The same frontend supports its original host and Answer's /panel mount. */
export function panelBasePath(pathname: string): string {
  return pathname === '/panel' || pathname.startsWith('/panel/') ? '/panel' : ''
}

export const PANEL_BASE_PATH =
  typeof window === 'undefined' ? '' : panelBasePath(window.location.pathname)

export function panelUrl(value: string): string {
  if (!value.startsWith('/') || value.startsWith('//')) return value
  if (!PANEL_BASE_PATH || /^\/panel(?:[/?#]|$)/.test(value)) {
    return value
  }
  return `${PANEL_BASE_PATH}${value}`
}

export function panelRoute(value: string): string {
  if (PANEL_BASE_PATH && /^\/panel(?:[/?#]|$)/.test(value)) {
    return value.slice(PANEL_BASE_PATH.length) || '/'
  }
  return value
}

export function panelStorageKey(value: string): string {
  return PANEL_BASE_PATH ? `new-api:panel:${value}` : value
}
