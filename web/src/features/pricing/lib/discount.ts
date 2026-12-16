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
import type { TFunction } from 'i18next'

import type { PricingModel } from '../types'
import { getDisplayGroupRatio } from './model-helpers'

const DISCOUNT_EPSILON = 1e-9

function formatCleanNumber(value: number): string {
  return Number(value.toFixed(2)).toString()
}

export function isDiscountFactor(factor: number | undefined): factor is number {
  return (
    typeof factor === 'number' &&
    Number.isFinite(factor) &&
    factor > 0 &&
    factor < 1 - DISCOUNT_EPSILON
  )
}

export function hasCustomerDiscount(model: PricingModel): boolean {
  return isDiscountFactor(model.customer_discount_factor)
}

export function getOriginalDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number | null {
  if (!isDiscountFactor(model.customer_discount_factor)) {
    return null
  }
  const effectiveRatio = getDisplayGroupRatio(model, selectedGroup)
  if (!Number.isFinite(effectiveRatio) || effectiveRatio <= 0) {
    return null
  }
  return effectiveRatio / model.customer_discount_factor
}

export function formatDiscountTag(
  factor: number,
  language: string,
  t: TFunction
): string {
  const normalizedLang = language.toLowerCase()
  if (normalizedLang.startsWith('zh')) {
    const fold = formatCleanNumber(factor * 10)
    return t('{{fold}}x discount', { fold })
  }
  const percent = formatCleanNumber((1 - factor) * 100)
  return t('{{percent}}% off', { percent })
}

export function getDiscountSourceLabelKey(
  source: PricingModel['customer_discount_source']
): string | null {
  switch (source) {
    case 'user_override':
      return 'Personal discount'
    case 'price_book':
      return 'Price book'
    case 'custom_expr':
      return 'Contract price'
    default:
      return null
  }
}

export function formatRatioMultiplier(ratio: number): string {
  if (!Number.isFinite(ratio)) return '1'
  return Number(ratio.toFixed(4)).toString()
}
