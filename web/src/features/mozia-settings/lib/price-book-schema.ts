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

type Translate = (key: string) => string

export const PRICE_BOOK_CODE_PATTERN = /^[a-z0-9][a-z0-9_-]{1,126}$/
export const PRICE_BOOK_WILDCARD_MODEL = '*'

export const OFFICIAL_DISCOUNT_PRESETS = [
  1, 0.95, 0.9, 0.85, 0.8, 0.75, 0.7, 0.5,
] as const

export const OVERRIDE_SOURCE_PRESETS = [
  'manual',
  'scenario_pack',
  'promo_campaign',
  'vip_trial',
] as const

export function formatOfficialDiscountPercentage(factor: number): string {
  return `${Number((factor * 100).toFixed(4))}%`
}

export function formatOfficialDiscountSavingsPercentage(
  factor: number
): string | null {
  if (!Number.isFinite(factor) || factor >= 1 || factor <= 0) return null
  return `${Number(((1 - factor) * 100).toFixed(2))}%`
}

export function addDaysToLocalDateTimeInput(
  days: number,
  nowMs = Date.now()
): string {
  const target = new Date(nowMs + days * 24 * 60 * 60 * 1000)
  const offsetMs = target.getTimezoneOffset() * 60 * 1000
  return new Date(target.getTime() - offsetMs).toISOString().slice(0, 16)
}

export type OverrideExpiryStatus = 'permanent' | 'expiring_soon' | 'active'

export function getOverrideExpiryStatus(
  expiresAtUnixSec: number,
  nowUnixSec = Math.floor(Date.now() / 1000)
): OverrideExpiryStatus {
  if (!expiresAtUnixSec || expiresAtUnixSec <= 0) return 'permanent'
  if (expiresAtUnixSec - nowUnixSec <= 7 * 24 * 3600) return 'expiring_soon'
  return 'active'
}

export function createPriceBookSchema(t: Translate) {
  return z.object({
    code: z
      .string()
      .trim()
      .regex(
        PRICE_BOOK_CODE_PATTERN,
        t('Use 2-127 lowercase letters, digits, underscores, or hyphens')
      ),
    name: z.string().trim().min(1, t('Price book name is required')).max(191),
    default_official_discount: z
      .number(t('Enter a valid official discount factor'))
      .finite(t('Enter a valid official discount factor'))
      .gt(0, t('Official discount factor must be greater than zero'))
      .lte(10, t('Official discount factor must not exceed 10')),
    description: z.string().trim().max(2000),
    enabled: z.boolean(),
  })
}

export type PriceBookFormValues = z.infer<
  ReturnType<typeof createPriceBookSchema>
>

export function createPriceBookItemSchema(t: Translate) {
  return z
    .object({
      group_name: z
        .string()
        .trim()
        .max(64)
        .refine((v) => v !== PRICE_BOOK_WILDCARD_MODEL, {
          message: t('Leave group empty to match all groups'),
        }),
      model_name: z.string().trim().min(1, t('Model is required')).max(191),
      mode: z.enum(['official_discount', 'custom_expr']),
      official_discount: z
        .number(t('Enter a valid official discount factor'))
        .finite(t('Enter a valid official discount factor'))
        .gt(0, t('Official discount factor must be greater than zero'))
        .lte(10, t('Official discount factor must not exceed 10')),
      currency: z.enum(['CNY', 'USD']),
      custom_expr: z.string().trim(),
      note: z.string().trim().max(2000),
    })
    .superRefine((values, context) => {
      if (values.model_name === PRICE_BOOK_WILDCARD_MODEL) {
        if (!values.group_name) {
          context.addIssue({
            code: 'custom',
            message: t(
              'Wildcard "*" requires selecting a specific group; use Default Official Discount for all groups.'
            ),
            path: ['group_name'],
          })
        }
        if (values.mode === 'custom_expr') {
          context.addIssue({
            code: 'custom',
            message: t('Wildcard "*" only supports Official Discount Factor'),
            path: ['mode'],
          })
        }
      }
      if (values.mode === 'custom_expr' && !values.custom_expr) {
        context.addIssue({
          code: 'custom',
          message: t('Custom billing expression is required'),
          path: ['custom_expr'],
        })
      }
    })
}

export type PriceBookItemFormValues = z.infer<
  ReturnType<typeof createPriceBookItemSchema>
>

export function createUserPriceBookBindingSchema(t: Translate) {
  return z.object({
    user_id: z
      .number(t('Enter a valid user ID'))
      .int(t('User ID must be an integer'))
      .positive(t('User ID must be greater than zero')),
    price_book_id: z
      .number(t('Select a price book'))
      .int(t('Select a price book'))
      .positive(t('Select a price book')),
    note: z.string().trim().max(512),
  })
}

export type UserPriceBookBindingFormValues = z.infer<
  ReturnType<typeof createUserPriceBookBindingSchema>
>

export function createUserPriceOverrideSchema(t: Translate) {
  return z.object({
    user_id: z
      .number(t('Enter a valid user ID'))
      .int(t('User ID must be an integer'))
      .positive(t('User ID must be greater than zero')),
    group_name: z
      .string()
      .trim()
      .max(64)
      .refine((v) => v !== PRICE_BOOK_WILDCARD_MODEL, {
        message: t('Leave group empty to match all groups'),
      }),
    model_name: z.string().trim().min(1, t('Model is required')).max(191),
    official_discount: z
      .number(t('Enter a valid official discount factor'))
      .finite(t('Enter a valid official discount factor'))
      .gt(0, t('Official discount factor must be greater than zero'))
      .lte(10, t('Official discount factor must not exceed 10')),
    source: z
      .string()
      .trim()
      .max(128)
      .refine((v) => !/[#\s]/.test(v), {
        message: t('Source cannot contain spaces or #'),
      }),
    expires_at_input: z.string().trim(),
    note: z.string().trim().max(512),
  })
}

export type UserPriceOverrideFormValues = z.infer<
  ReturnType<typeof createUserPriceOverrideSchema>
>
