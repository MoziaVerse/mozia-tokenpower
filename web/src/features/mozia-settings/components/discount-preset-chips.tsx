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
import { Button } from '@/components/ui/button'

import {
  OFFICIAL_DISCOUNT_PRESETS,
  formatOfficialDiscountPercentage,
  formatOfficialDiscountSavingsPercentage,
} from '../lib/price-book-schema'

type DiscountPresetChipsProps = {
  value: number
  disabled?: boolean
  onSelect: (factor: number) => void
}

export function DiscountPresetChips(props: DiscountPresetChipsProps) {
  const { t } = useTranslation()
  const isValidFactor = Number.isFinite(props.value) && props.value > 0
  const savings = isValidFactor
    ? formatOfficialDiscountSavingsPercentage(props.value)
    : null

  let summaryText = t(
    'Enter a positive multiplier anchored to 1.0x official price'
  )
  if (isValidFactor) {
    const pct = formatOfficialDiscountPercentage(props.value)
    if (Math.abs(props.value - 1) < 0.000001) {
      summaryText = t('100% of vendor official price (no discount)')
    } else if (savings) {
      summaryText = t('{{pct}} of official price ({{savings}} off)', {
        pct,
        savings,
      })
    } else {
      summaryText = t('{{pct}} of vendor official price', { pct })
    }
  }

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center gap-1.5'>
        <span className='text-muted-foreground mr-1 text-xs'>
          {t('Quick presets')}:
        </span>
        {OFFICIAL_DISCOUNT_PRESETS.map((preset) => {
          const active =
            isValidFactor && Math.abs(props.value - preset) < 0.000001
          return (
            <Button
              key={preset}
              type='button'
              size='xs'
              variant={active ? 'default' : 'outline'}
              disabled={props.disabled}
              className='font-mono tabular-nums'
              onClick={() => props.onSelect(preset)}
            >
              {formatOfficialDiscountPercentage(preset)}
            </Button>
          )
        })}
      </div>
      <div className='flex flex-wrap items-center gap-2 text-xs'>
        <Badge variant='secondary' className='font-normal'>
          {summaryText}
        </Badge>
      </div>
    </div>
  )
}
