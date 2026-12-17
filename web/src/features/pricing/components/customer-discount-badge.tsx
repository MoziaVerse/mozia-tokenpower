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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'

import { FILTER_ALL } from '../constants'
import {
  formatDiscountTag,
  getEffectiveCustomerDiscountFactor,
  getEffectiveCustomerDiscountSource,
  hasVaryingGroupDiscounts,
  isDiscountFactor,
} from '../lib/discount'
import type { PricingModel } from '../types'

interface CustomerDiscountBadgeProps {
  model: PricingModel
  selectedGroup?: string
  group?: string
  className?: string
}

export function CustomerDiscountBadge(props: CustomerDiscountBadgeProps) {
  const { t, i18n } = useTranslation()
  const targetGroup = props.group ?? props.selectedGroup
  const factor = getEffectiveCustomerDiscountFactor(props.model, targetGroup)
  const source = getEffectiveCustomerDiscountSource(props.model, targetGroup)
  const discounted = isDiscountFactor(factor)
  const isCustomPrice = !discounted && source === 'custom_expr'

  if (!discounted && !isCustomPrice) {
    return null
  }

  const language = i18n.resolvedLanguage || i18n.language || 'en'
  const showFromPrefix =
    !props.group &&
    (!props.selectedGroup || props.selectedGroup === FILTER_ALL) &&
    hasVaryingGroupDiscounts(props.model)
  const rawDiscountTag = discounted
    ? formatDiscountTag(factor, language, t)
    : null
  const discountTag =
    rawDiscountTag && showFromPrefix
      ? t('From {{discount}}', { discount: rawDiscountTag })
      : rawDiscountTag

  return (
    <span
      className={cn(
        'inline-flex flex-wrap items-center gap-1',
        props.className
      )}
    >
      {discountTag ? (
        <Badge
          variant='outline'
          className='h-5 border-emerald-500/30 bg-emerald-500/10 px-1.5 text-[11px] font-medium text-emerald-700 tabular-nums dark:text-emerald-400'
        >
          {discountTag}
        </Badge>
      ) : (
        <Badge
          variant='secondary'
          className='h-5 px-1.5 text-[11px] font-medium'
        >
          {t('Contract price')}
        </Badge>
      )}
    </span>
  )
}
