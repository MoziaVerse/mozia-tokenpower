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
export type MoziaPriceBookItemMode = 'official_discount' | 'custom_expr'

export type MoziaPriceBookItem = {
  id: number
  price_book_id: number
  group_name: string
  model_name: string
  mode: MoziaPriceBookItemMode
  official_discount: number
  currency: string
  custom_expr: string
  note: string
  created_at: number
  updated_at: number
}

export type MoziaPriceBook = {
  id: number
  code: string
  name: string
  kind: string
  reseller_id: number
  is_default: boolean
  default_official_discount: number
  description: string
  enabled: boolean
  created_at: number
  updated_at: number
  items: MoziaPriceBookItem[]
  bound_users: number
}

export type MoziaPriceBookPayload = {
  code: string
  name: string
  default_official_discount: number
  description: string
  enabled: boolean
}

export type MoziaPriceBookItemPayload = {
  group_name: string
  model_name: string
  mode: MoziaPriceBookItemMode
  official_discount: number
  currency: 'CNY' | 'USD' | ''
  custom_expr: string
  note: string
}

export type MoziaUserPriceBookBinding = {
  id: number
  user_id: number
  price_book_id: number
  note: string
  created_at: number
  updated_at: number
  username: string
  price_book_code: string
  price_book_name: string
}

export type MoziaUserPriceBookBindingPayload = {
  user_id: number
  price_book_id: number
  note: string
}

export type MoziaUserPriceOverride = {
  id: number
  user_id: number
  group_name: string
  model_name: string
  source: string
  official_discount: number
  expires_at: number
  note: string
  created_at: number
  updated_at: number
  username: string
}

export type MoziaUserPriceOverridePayload = {
  user_id: number
  group_name: string
  model_name: string
  source: string
  official_discount: number
  expires_at: number
  note: string
}

export type MoziaOfficialPricingEntry = {
  currency: string
  billing_expr: string
  source_url?: string
  verified_at?: string
  note_markdown?: string
}

export type MoziaOfficialPricingSnapshot = {
  entries: Record<string, MoziaOfficialPricingEntry>
  usdRate: number
}

export type MoziaPricingDisplayItem = {
  key: string
  item: string
  unit: string
  condition?: string
  note?: string
  free_count?: number
  our_amount_usd?: number
  official_amount_usd?: number
}

export type MoziaBillingExprDiscountSummary = {
  matched: boolean
  complete: boolean
  uniform: boolean
  min_discount?: string
  max_discount?: string
  method?: string
}

export type MoziaBillingExprPreviewResult = {
  valid: boolean
  error?: string
  currency: string
  usd_exchange_rate: number
  items: MoziaPricingDisplayItem[]
  is_dynamic_fallback: boolean
  comparison?: MoziaBillingExprDiscountSummary
  comparison_items?: MoziaPricingDisplayItem[]
}

export type MoziaCatalogModelOption = {
  model_name: string
  vendor_name?: string
  official?: MoziaOfficialPricingEntry
}

export type MoziaUserSearchItem = {
  id: number
  username: string
  display_name: string
  email?: string
  group?: string
  status: number
}

export type ApiEnvelope<T> = {
  success: boolean
  message?: string
  data: T
}
