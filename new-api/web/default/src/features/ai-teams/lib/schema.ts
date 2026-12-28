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
import { z } from 'zod'

const utf8Length = (value: string): number =>
  new TextEncoder().encode(value).length
const hasControlCharacter = (value: string): boolean =>
  [...value].some((character) => {
    const code = character.codePointAt(0) ?? 0
    return code <= 31 || (code >= 127 && code <= 159)
  })

const shortText = z
  .string()
  .trim()
  .refine(
    (value) => utf8Length(value) <= 128 && !hasControlCharacter(value),
    'Use at most 128 UTF-8 bytes without control characters.'
  )

export const teamIdentitySchema = z.object({
  name: shortText.refine((value) => value.length > 0, 'Team name is required.'),
  description: z
    .string()
    .trim()
    .refine(
      (value) => utf8Length(value) <= 1000,
      'Description must not exceed 1000 UTF-8 bytes.'
    ),
})

export const roleNameSchema = z.object({ displayName: shortText })
export const roleModelSchema = z.object({
  model: shortText.refine((value) => value.length > 0, 'Model is required.'),
})

export type TeamIdentityValues = z.infer<typeof teamIdentitySchema>
export type RoleNameValues = z.infer<typeof roleNameSchema>
export type RoleModelValues = z.infer<typeof roleModelSchema>
