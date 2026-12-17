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
import type { PricingData, PricingModel } from '@/features/pricing/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  ApiEnvelope,
  MoziaBillingExprPreviewResult,
  MoziaOfficialPricingEntry,
  MoziaOfficialPricingSnapshot,
  MoziaPriceBook,
  MoziaPriceBookItem,
  MoziaPriceBookItemPayload,
  MoziaPriceBookPayload,
  MoziaUserPriceBookBinding,
  MoziaUserPriceBookBindingPayload,
  MoziaUserPriceOverride,
  MoziaUserPriceOverridePayload,
  MoziaUserSearchItem,
} from './types'

const PRICE_BOOKS_ENDPOINT = '/api/mozia/price-books'
const USER_PRICE_OVERRIDES_ENDPOINT = '/api/mozia/user-price-overrides'
const MODEL_PRICING_ENDPOINT = '/api/mozia/model-pricing'

function unwrapResponse<T>(response: ApiEnvelope<T>): T {
  if (!response.success) {
    throw new Error(response.message)
  }
  return response.data
}

export async function getMoziaPriceBooks(): Promise<MoziaPriceBook[]> {
  const response = await api.get<ApiEnvelope<MoziaPriceBook[]>>(
    `${PRICE_BOOKS_ENDPOINT}/`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function createMoziaPriceBook(
  payload: MoziaPriceBookPayload
): Promise<MoziaPriceBook> {
  const response = await api.post<ApiEnvelope<MoziaPriceBook>>(
    `${PRICE_BOOKS_ENDPOINT}/`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function cloneMoziaPriceBook(
  sourceId: number,
  payload: MoziaPriceBookPayload
): Promise<MoziaPriceBook> {
  const response = await api.post<ApiEnvelope<MoziaPriceBook>>(
    `${PRICE_BOOKS_ENDPOINT}/${sourceId}/clone`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function updateMoziaPriceBook(
  id: number,
  payload: MoziaPriceBookPayload
): Promise<MoziaPriceBook> {
  const response = await api.put<ApiEnvelope<MoziaPriceBook>>(
    `${PRICE_BOOKS_ENDPOINT}/${id}`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaPriceBook(id: number): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${PRICE_BOOKS_ENDPOINT}/${id}`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaPriceBookItem(
  priceBookId: number,
  payload: MoziaPriceBookItemPayload
): Promise<MoziaPriceBookItem> {
  const response = await api.put<ApiEnvelope<MoziaPriceBookItem>>(
    `${PRICE_BOOKS_ENDPOINT}/${priceBookId}/items`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaPriceBookItem(
  priceBookId: number,
  modelName: string,
  groupName = ''
): Promise<{ deleted: boolean }> {
  const response = await api.delete<ApiEnvelope<{ deleted: boolean }>>(
    `${PRICE_BOOKS_ENDPOINT}/${priceBookId}/items`,
    {
      params: {
        group_name: groupName,
        model_name: modelName,
      },
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaBindingOptions() {
  const response = await api.get<
    ApiEnvelope<Pick<MoziaPriceBook, 'id' | 'name' | 'code' | 'is_default'>[]>
  >(`${PRICE_BOOKS_ENDPOINT}/bindings`, { params: { view: 'options' } })
  return requireServerSuccess(response.data).data
}

export async function getMoziaUserPriceBookBindings(): Promise<
  MoziaUserPriceBookBinding[]
> {
  const response = await api.get<ApiEnvelope<MoziaUserPriceBookBinding[]>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaUserPriceBookBinding(
  payload: MoziaUserPriceBookBindingPayload
): Promise<MoziaUserPriceBookBinding> {
  const response = await api.put<ApiEnvelope<MoziaUserPriceBookBinding>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaUserPriceBookBinding(
  userId: number
): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings/${userId}`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaUserPriceOverrides(): Promise<
  MoziaUserPriceOverride[]
> {
  const response = await api.get<ApiEnvelope<MoziaUserPriceOverride[]>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaUserPriceOverride(
  payload: MoziaUserPriceOverridePayload
): Promise<MoziaUserPriceOverride> {
  const response = await api.post<ApiEnvelope<MoziaUserPriceOverride>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaUserPriceOverride(
  override: Pick<
    MoziaUserPriceOverride,
    'user_id' | 'group_name' | 'model_name' | 'source'
  >
): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/${override.user_id}`,
    {
      params: {
        group_name: override.group_name ?? '',
        model_name: override.model_name,
        source: override.source,
      },
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaOfficialPricingSnapshot(): Promise<MoziaOfficialPricingSnapshot> {
  const response = await api.get<
    ApiEnvelope<Array<{ key: string; value: string }>>
  >(`${MODEL_PRICING_ENDPOINT}/`, {
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  const rows = unwrapResponse(response.data) ?? []
  let entries: Record<string, MoziaOfficialPricingEntry> = {}
  let usdRate = 7.3

  for (const row of rows) {
    if (row.key === 'billing_setting.official_pricing' && row.value.trim()) {
      try {
        const parsed = JSON.parse(row.value) as Record<
          string,
          MoziaOfficialPricingEntry
        >
        if (parsed && typeof parsed === 'object') {
          entries = parsed
        }
      } catch {
        entries = {}
      }
    } else if (
      row.key === 'billing_setting.official_usd_rate' &&
      row.value.trim()
    ) {
      const parsedRate = Number(row.value)
      if (Number.isFinite(parsedRate) && parsedRate > 0) {
        usdRate = parsedRate
      }
    }
  }

  return { entries, usdRate }
}

export async function previewMoziaBillingExpression(payload: {
  model_name: string
  billing_expr: string
  currency: 'CNY' | 'USD'
  compare_target?: 'official' | 'platform' | ''
}): Promise<MoziaBillingExprPreviewResult> {
  const response = await api.post<ApiEnvelope<MoziaBillingExprPreviewResult>>(
    `${MODEL_PRICING_ENDPOINT}/preview-expr`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaGroups(): Promise<string[]> {
  const response = await api.get<ApiEnvelope<string[]>>('/api/group/', {
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  return unwrapResponse(response.data) ?? []
}

export async function getMoziaPublicModelCatalog(): Promise<PricingModel[]> {
  const response = await api.get<PricingData>('/api/pricing', {
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  return requireServerSuccess(response.data).data ?? []
}

export async function searchMoziaUsers(
  keyword: string
): Promise<MoziaUserSearchItem[]> {
  const trimmed = keyword.trim()
  if (!trimmed) return []
  const response = await api.get<
    ApiEnvelope<{ items?: MoziaUserSearchItem[] }>
  >('/api/user/search', {
    params: { keyword: trimmed, p: 1, page_size: 20 },
    skipBusinessError: true,
    skipErrorHandler: true,
  })
  return requireServerSuccess(response.data).data?.items ?? []
}
