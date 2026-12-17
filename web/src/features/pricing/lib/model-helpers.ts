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
import { EXCLUDED_GROUPS, FILTER_ALL, QUOTA_TYPE_VALUES } from '../constants'
import type { PricingModel } from '../types'

// ----------------------------------------------------------------------------
// Model Helper Utilities
// ----------------------------------------------------------------------------

/**
 * Get available groups for a model
 */
export function getAvailableGroups(
  model: PricingModel,
  usableGroup: Record<string, { desc: string; ratio: number }>
): string[] {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []

  return Object.keys(usableGroup)
    .filter((g) => !EXCLUDED_GROUPS.includes(g))
    .filter((g) => modelEnableGroups.includes(g))
}

/**
 * Read a configured group ratio while preserving valid zero ratios.
 */
export function getConfiguredGroupRatio(
  groupRatio: Record<string, number>,
  group: string
): number {
  const ratio = groupRatio[group]
  return typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 1
}

/**
 * Resolve the effective display group for a model summary.
 *
 * When a specific group filter is active and enabled on the model, that group
 * is selected. Otherwise the enabled group with the lowest ratio wins.
 */
export function getEffectiveDisplayGroup(
  model: PricingModel,
  selectedGroup?: string
): string | undefined {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []
  const groupRatio = model.group_ratio || {}

  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    modelEnableGroups.includes(selectedGroup)
  ) {
    return selectedGroup
  }

  if (modelEnableGroups.length === 0) {
    return undefined
  }

  let bestGroup: string | undefined
  let minRatio = Number.POSITIVE_INFINITY

  for (const group of modelEnableGroups) {
    const ratio = groupRatio[group]
    if (
      typeof ratio === 'number' &&
      Number.isFinite(ratio) &&
      ratio < minRatio
    ) {
      minRatio = ratio
      bestGroup = group
    }
  }

  return bestGroup ?? modelEnableGroups[0]
}

/**
 * Resolve the group ratio used by model square summary prices.
 *
 * When no specific group is selected, the model square shows the best price
 * available to the viewer. When a group filter is active, it shows that
 * group's price instead.
 */
export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  const effectiveGroup = getEffectiveDisplayGroup(model, selectedGroup)
  if (!effectiveGroup) {
    return 1
  }
  const groupRatio = model.group_ratio || {}
  return getConfiguredGroupRatio(groupRatio, effectiveGroup)
}

/**
 * Return a view of the model with a specific group's custom billing expression
 * override applied, if one exists.
 */
export function withGroupBillingOverride(
  model: PricingModel,
  group?: string
): PricingModel {
  if (!group || !model.group_billing_overrides) {
    return model
  }
  const override = model.group_billing_overrides[group]
  if (!override?.billing_expr) {
    return model
  }
  return {
    ...model,
    billing_mode: 'tiered_expr',
    billing_expr: override.billing_expr,
    billing_plugin_variants: undefined,
    compare_whole_request: override.compare_whole_request,
  }
}

/**
 * Replace model placeholder in endpoint path
 */
export function replaceModelInPath(path: string, modelName: string): string {
  return path.replaceAll('{model}', modelName)
}

/**
 * Check if model is token-based pricing
 */
export function isTokenBasedModel(model: PricingModel): boolean {
  return model.quota_type === QUOTA_TYPE_VALUES.TOKEN
}
