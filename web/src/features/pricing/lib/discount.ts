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

import type { CustomerDiscountSource, PricingModel } from '../types'
import {
  getConfiguredGroupRatio,
  getDisplayGroupRatio,
  getEffectiveDisplayGroup,
} from './model-helpers'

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

export function getEffectiveCustomerDiscountFactor(
  model: PricingModel,
  selectedGroup?: string
): number | undefined {
  const activeGroup = getEffectiveDisplayGroup(model, selectedGroup)
  if (activeGroup && model.group_discount_factors) {
    return model.group_discount_factors[activeGroup]
  }
  if (model.group_discount_factors) {
    return undefined
  }
  return model.customer_discount_factor
}

export function getEffectiveCustomerDiscountSource(
  model: PricingModel,
  selectedGroup?: string
): CustomerDiscountSource | undefined {
  const activeGroup = getEffectiveDisplayGroup(model, selectedGroup)
  if (activeGroup && model.group_discount_sources) {
    return model.group_discount_sources[activeGroup]
  }
  if (model.group_discount_sources) {
    return undefined
  }
  return model.customer_discount_source
}

export function hasVaryingGroupDiscounts(model: PricingModel): boolean {
  const groups = Array.isArray(model.enable_groups) ? model.enable_groups : []
  if (groups.length <= 1) return false
  const groupRatio = model.group_ratio || {}
  const firstRatio = getConfiguredGroupRatio(groupRatio, groups[0])
  for (let i = 1; i < groups.length; i++) {
    const ratio = getConfiguredGroupRatio(groupRatio, groups[i])
    if (Math.abs(ratio - firstRatio) > DISCOUNT_EPSILON) {
      return true
    }
  }
  if (model.group_billing_overrides) {
    const overrideCount = groups.filter((g) =>
      Boolean(model.group_billing_overrides?.[g]?.billing_expr)
    ).length
    if (overrideCount > 0 && overrideCount < groups.length) {
      return true
    }
  }
  return false
}

export function hasCustomerDiscount(
  model: PricingModel,
  selectedGroup?: string
): boolean {
  return isDiscountFactor(
    getEffectiveCustomerDiscountFactor(model, selectedGroup)
  )
}

export function getOriginalDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number | null {
  const factor = getEffectiveCustomerDiscountFactor(model, selectedGroup)
  if (!isDiscountFactor(factor)) {
    return null
  }
  const effectiveRatio = getDisplayGroupRatio(model, selectedGroup)
  if (!Number.isFinite(effectiveRatio) || effectiveRatio <= 0) {
    return null
  }
  return effectiveRatio / factor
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

export function formatRatioMultiplier(ratio: number): string {
  if (!Number.isFinite(ratio)) return '1'
  return Number(ratio.toFixed(4)).toString()
}
