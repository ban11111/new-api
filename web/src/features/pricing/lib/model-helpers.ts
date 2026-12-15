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
 * Resolve the group used by model square summary prices.
 *
 * When no specific group is selected, the model square shows the best price
 * available to the viewer. When a group filter is active, it shows that
 * group's price instead.
 */
export function getDisplayGroup(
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

  let displayGroup = modelEnableGroups[0]
  let minRatio = Number.POSITIVE_INFINITY

  for (const group of modelEnableGroups) {
    const ratio = groupRatio[group]
    if (
      typeof ratio === 'number' &&
      Number.isFinite(ratio) &&
      ratio < minRatio
    ) {
      minRatio = ratio
      displayGroup = group
    }
  }

  return displayGroup
}

export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  const group = getDisplayGroup(model, selectedGroup)
  return group == null
    ? 1
    : getConfiguredGroupRatio(model.group_ratio ?? {}, group)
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

export function lineModel(
  model: PricingModel,
  selected?: string
): PricingModel {
  if (!model.line_prices) return model
  const line =
    selected && model.enable_groups.includes(selected)
      ? selected
      : (model.enable_groups.find(
          (g) => !Object.hasOwn(model.line_prices ?? {}, g)
        ) ?? model.enable_groups[0])
  if (!line || !Object.hasOwn(model.line_prices, line)) {
    return {
      ...model,
      enable_groups: model.enable_groups.filter(
        (g) => !Object.hasOwn(model.line_prices ?? {}, g)
      ),
    }
  }
  return {
    ...model,
    enable_groups: [line],
    source: undefined,
    billing_mode: 'tiered_expr',
    billing_expr: model.line_prices[line],
    billing_plugin_variants: undefined,
    ordinary_pricing: true,
    model_price: undefined,
    model_ratio: 0,
    completion_ratio: 0,
    quota_type: 0,
    cache_ratio: null,
    create_cache_ratio: null,
    image_ratio: null,
    audio_ratio: null,
    audio_completion_ratio: null,
  }
}
