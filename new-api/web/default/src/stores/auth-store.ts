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
import { create } from 'zustand'

import type { AdminCapabilities } from '@/lib/admin-permissions'
import { panelLocalStorage } from '@/lib/panel-storage'

export type UserPermissions = {
  sidebar_settings?: boolean
  sidebar_modules?: Record<string, unknown>
  admin_permissions?: AdminCapabilities
}

export type EnterpriseContext = {
  membership_status: 'ACTIVE' | 'NONE' | 'UNKNOWN'
  membership_revision: number
  projection_state: 'KNOWN' | 'UNKNOWN' | 'STALE'
  projection_generation: string
  event_stream: string
  source_high_watermark: number
  projection_as_of: string | null
}

export interface AuthUser {
  id: number
  username: string
  display_name?: string
  email?: string
  role: number
  status?: number
  group?: string
  quota?: number
  used_quota?: number
  request_count?: number
  aff_code?: string
  aff_count?: number
  aff_quota?: number
  aff_history_quota?: number
  inviter_id?: number
  github_id?: string
  oidc_id?: string
  wechat_id?: string
  telegram_id?: string
  linux_do_id?: string
  setting?: Record<string, unknown> | string
  stripe_customer?: string
  sidebar_modules?: string
  permissions?: UserPermissions
  enterprise_context?: EnterpriseContext
  agent_center_visibility_mode?: 'LEGACY_GLOBAL' | 'MEMBER_FILTERED'
  agent_center_visible?: boolean
}

interface AuthState {
  auth: {
    user: AuthUser | null
    sessionRevision: number
    setUser: (user: AuthUser | null) => void
    reset: () => void
  }
}

export const useAuthStore = create<AuthState>()((set) => {
  // Restore user info from localStorage
  const initUser = (() => {
    try {
      if (typeof window !== 'undefined') {
        const saved = panelLocalStorage.getItem('user')
        const user = saved ? JSON.parse(saved) : null
        if (user?.id != null) {
          panelLocalStorage.setItem('uid', String(user.id))
        }
        return user
      }
    } catch {
      // Clear dirty data when parsing fails
      if (typeof window !== 'undefined') {
        panelLocalStorage.removeItem('user')
      }
    }
    return null
  })()

  return {
    auth: {
      user: initUser,
      sessionRevision: 0,
      setUser: (user) =>
        set((state) => {
          // Persist user to localStorage
          if (typeof window !== 'undefined') {
            if (user) {
              panelLocalStorage.setItem('user', JSON.stringify(user))
              panelLocalStorage.setItem('uid', String(user.id))
            } else {
              panelLocalStorage.removeItem('user')
              panelLocalStorage.removeItem('uid')
            }
          }
          return {
            ...state,
            auth: {
              ...state.auth,
              user,
              sessionRevision:
                state.auth.sessionRevision +
                (state.auth.user?.id === user?.id ? 0 : 1),
            },
          }
        }),
      reset: () =>
        set((state) => {
          if (typeof window !== 'undefined') {
            panelLocalStorage.removeItem('user')
            panelLocalStorage.removeItem('uid')
          }
          return {
            ...state,
            auth: {
              ...state.auth,
              user: null,
              sessionRevision: state.auth.sessionRevision + 1,
            },
          }
        }),
    },
  }
})
