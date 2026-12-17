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
import { useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  ComboboxInput,
  type ComboboxInputOption,
} from '@/components/ui/combobox-input'

import { PRICE_BOOK_WILDCARD_MODEL } from '../lib/price-book-schema'
import type {
  MoziaCatalogModelOption,
  MoziaOfficialPricingEntry,
} from '../types'

type MoziaModelPickerProps = {
  id?: string
  value: string
  disabled?: boolean
  placeholder?: string
  allowWildcard?: boolean
  models: readonly MoziaCatalogModelOption[]
  officialPricingMap?: Record<string, MoziaOfficialPricingEntry>
  showOfficialBaseline?: boolean
  onChange: (value: string) => void
}

export function MoziaModelPicker(props: MoziaModelPickerProps) {
  const { t } = useTranslation()

  const options = useMemo<ComboboxInputOption[]>(() => {
    const modelOptions: ComboboxInputOption[] = props.models.map((item) => {
      const parts: string[] = []
      if (item.vendor_name) {
        parts.push(item.vendor_name)
      }
      if (item.official) {
        parts.push(`${item.official.currency} · ${item.official.billing_expr}`)
      }
      return {
        value: item.model_name,
        label: item.model_name,
        description: parts.length > 0 ? parts.join(' — ') : undefined,
      }
    })
    if (props.allowWildcard) {
      return [
        {
          value: PRICE_BOOK_WILDCARD_MODEL,
          label: PRICE_BOOK_WILDCARD_MODEL,
          description: t('All models in scope (wildcard)'),
        },
        ...modelOptions,
      ]
    }
    return modelOptions
  }, [props.allowWildcard, props.models, t])

  const trimmedValue = props.value.trim()
  const isWildcard = trimmedValue === PRICE_BOOK_WILDCARD_MODEL
  const officialEntry =
    trimmedValue && !isWildcard && props.officialPricingMap
      ? props.officialPricingMap[trimmedValue]
      : undefined

  let baselineNotice: ReactNode = null
  if (isWildcard) {
    baselineNotice = (
      <div className='bg-muted/40 flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs'>
        <Badge variant='secondary' className='shrink-0 font-mono'>
          *
        </Badge>
        <span className='text-muted-foreground'>
          {t(
            'Applies to every model in this group using each model official 1.0x pricing as baseline.'
          )}
        </span>
      </div>
    )
  } else if (props.showOfficialBaseline && trimmedValue) {
    if (officialEntry) {
      baselineNotice = (
        <div className='bg-muted/40 flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs'>
          <Badge variant='outline' className='shrink-0 font-mono'>
            1.0x {officialEntry.currency}
          </Badge>
          <span className='text-muted-foreground shrink-0'>
            {t('Official baseline')}:
          </span>
          <code className='text-foreground min-w-0 flex-1 truncate font-mono'>
            {officialEntry.billing_expr}
          </code>
        </div>
      )
    } else {
      baselineNotice = (
        <p className='text-muted-foreground text-xs'>
          {t(
            'No 1.0x OfficialPricing baseline recorded for this model yet; verify official pricing or use a custom expression.'
          )}
        </p>
      )
    }
  }

  return (
    <div className='space-y-2'>
      <ComboboxInput
        id={props.id}
        options={options}
        value={props.value}
        disabled={props.disabled}
        allowCustomValue
        openOnFocus={false}
        placeholder={
          props.placeholder ??
          (props.allowWildcard
            ? t('Search model or select "*" for all models in group...')
            : t('Search catalog or enter a model ID...'))
        }
        emptyText={t(
          'No matching catalog model — custom model ID will be used'
        )}
        onValueChange={props.onChange}
      />
      {props.allowWildcard && !props.disabled ? (
        <div className='flex flex-wrap items-center gap-1.5'>
          <Button
            type='button'
            size='xs'
            variant={isWildcard ? 'default' : 'outline'}
            className='h-6 gap-1 text-xs'
            onClick={() => props.onChange(PRICE_BOOK_WILDCARD_MODEL)}
          >
            <span className='font-mono'>*</span>
            <span>{t('All models (wildcard)')}</span>
          </Button>
        </div>
      ) : null}
      {baselineNotice}
    </div>
  )
}
