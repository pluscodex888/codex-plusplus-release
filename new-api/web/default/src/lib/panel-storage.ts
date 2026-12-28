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
import { PANEL_BASE_PATH, panelStorageKey } from './panel-path'

// Enumerate and clear only this application's namespace on Answer's origin.
// Never sweep Answer's login, drafts, preferences, or other applications' keys.
export const panelLocalStorage: Storage = {
  get length() {
    if (!PANEL_BASE_PATH) return window.localStorage.length
    return Object.keys(window.localStorage).filter((key) =>
      key.startsWith(panelStorageKey(''))
    ).length
  },
  key(index: number) {
    if (!PANEL_BASE_PATH) return window.localStorage.key(index)
    const prefix = panelStorageKey('')
    return (
      Object.keys(window.localStorage)
        .filter((key) => key.startsWith(prefix))
        .map((key) => key.slice(prefix.length))[index] ?? null
    )
  },
  getItem(key: string) {
    return window.localStorage.getItem(panelStorageKey(key))
  },
  setItem(key: string, value: string) {
    window.localStorage.setItem(panelStorageKey(key), value)
  },
  removeItem(key: string) {
    window.localStorage.removeItem(panelStorageKey(key))
  },
  clear() {
    const keys = Array.from({ length: this.length }, (_, index) =>
      this.key(index)
    )
    keys.forEach((key) => {
      if (key !== null) this.removeItem(key)
    })
  },
}
