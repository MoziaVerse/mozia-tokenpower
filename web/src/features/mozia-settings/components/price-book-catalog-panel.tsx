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
import {
  Pencil,
  Plus,
  RotateCcw,
  Search,
  SlidersHorizontal,
  Trash2,
  Users,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

import {
  formatOfficialDiscountPercentage,
  formatOfficialDiscountSavingsPercentage,
} from '../lib/price-book-schema'
import type {
  MoziaCatalogModelOption,
  MoziaOfficialPricingEntry,
  MoziaPriceBook,
  MoziaPriceBookItem,
} from '../types'

type CatalogViewScope = 'all_official' | 'overrides_only'
type RuleFilterMode = 'all' | 'official_discount' | 'custom_expr' | 'inherited'

type MergedBookModelRow = {
  model_name: string
  vendor_name?: string
  official?: MoziaOfficialPricingEntry
  rule: MoziaPriceBookItem | null
}

type PriceBookCatalogPanelProps = {
  book: MoziaPriceBook
  canWriteBooks: boolean
  canViewBindings: boolean
  catalogModels: readonly MoziaCatalogModelOption[]
  officialPricingMap: Record<string, MoziaOfficialPricingEntry>
  onEditBook: (book: MoziaPriceBook) => void
  onDeleteBook: (book: MoziaPriceBook) => void
  onAddRule: (prefillModelName?: string) => void
  onEditRule: (rule: MoziaPriceBookItem) => void
  onDeleteRule: (rule: MoziaPriceBookItem) => void
  onJumpToBindings: (priceBookId: number) => void
}

export function PriceBookCatalogPanel(props: PriceBookCatalogPanelProps) {
  const { t } = useTranslation()
  const hasOfficialCatalog = Object.keys(props.officialPricingMap).length > 0
  const [viewScope, setViewScope] = useState<CatalogViewScope>(
    hasOfficialCatalog ? 'all_official' : 'overrides_only'
  )
  const [searchQuery, setSearchQuery] = useState('')
  const [modeFilter, setModeFilter] = useState<RuleFilterMode>('all')

  const activeViewScope: CatalogViewScope = hasOfficialCatalog
    ? viewScope
    : 'overrides_only'

  const mergedRows = useMemo<MergedBookModelRow[]>(() => {
    const ruleByModel = new Map<string, MoziaPriceBookItem>()
    for (const item of props.book.items) {
      ruleByModel.set(item.model_name, item)
    }

    const vendorByModel = new Map<string, string>()
    for (const model of props.catalogModels) {
      if (model.vendor_name) {
        vendorByModel.set(model.model_name, model.vendor_name)
      }
    }

    if (activeViewScope === 'overrides_only') {
      return props.book.items.map((rule) => ({
        model_name: rule.model_name,
        vendor_name: vendorByModel.get(rule.model_name),
        official: props.officialPricingMap[rule.model_name],
        rule,
      }))
    }

    const allModelNames = new Set<string>([
      ...Object.keys(props.officialPricingMap),
      ...props.book.items.map((item) => item.model_name),
    ])

    return [...allModelNames]
      .sort((a, b) => {
        const hasRuleA = ruleByModel.has(a) ? 1 : 0
        const hasRuleB = ruleByModel.has(b) ? 1 : 0
        if (hasRuleA !== hasRuleB) return hasRuleB - hasRuleA
        return a.localeCompare(b)
      })
      .map((modelName) => ({
        model_name: modelName,
        vendor_name: vendorByModel.get(modelName),
        official: props.officialPricingMap[modelName],
        rule: ruleByModel.get(modelName) ?? null,
      }))
  }, [
    activeViewScope,
    props.book.items,
    props.catalogModels,
    props.officialPricingMap,
  ])

  const filteredRows = useMemo(() => {
    const term = searchQuery.trim().toLowerCase()
    return mergedRows.filter((row) => {
      if (modeFilter === 'inherited' && row.rule !== null) return false
      if (
        modeFilter === 'official_discount' &&
        row.rule?.mode !== 'official_discount'
      ) {
        return false
      }
      if (modeFilter === 'custom_expr' && row.rule?.mode !== 'custom_expr') {
        return false
      }
      if (!term) return true
      return (
        row.model_name.toLowerCase().includes(term) ||
        (row.vendor_name?.toLowerCase().includes(term) ?? false) ||
        (row.rule?.note.toLowerCase().includes(term) ?? false) ||
        (row.rule?.custom_expr.toLowerCase().includes(term) ?? false) ||
        (row.official?.billing_expr.toLowerCase().includes(term) ?? false)
      )
    })
  }, [mergedRows, modeFilter, searchQuery])

  const defaultPct = formatOfficialDiscountPercentage(
    props.book.default_official_discount
  )
  const officialCount = Object.keys(props.officialPricingMap).length

  const renderEffectivePricingCell = (row: MergedBookModelRow) => {
    if (!row.rule) {
      return (
        <div className='flex flex-wrap items-center gap-1.5'>
          <span className='text-muted-foreground font-mono text-xs'>
            {defaultPct}
          </span>
          <span className='text-muted-foreground text-xs'>
            ({props.book.default_official_discount}x {t('book default')})
          </span>
        </div>
      )
    }

    if (row.rule.mode === 'custom_expr') {
      return (
        <div className='flex flex-wrap items-center gap-1.5'>
          <Badge variant='outline' className='font-mono text-[11px]'>
            {row.rule.currency}
          </Badge>
          <code className='bg-muted/50 max-w-[280px] truncate rounded px-1.5 py-0.5 font-mono text-xs'>
            {row.rule.custom_expr}
          </code>
        </div>
      )
    }

    const pct = formatOfficialDiscountPercentage(row.rule.official_discount)
    const savings = formatOfficialDiscountSavingsPercentage(
      row.rule.official_discount
    )
    return (
      <div className='flex flex-wrap items-center gap-1.5'>
        <span className='font-mono text-xs font-semibold'>{pct}</span>
        <span className='text-muted-foreground font-mono text-xs'>
          ({row.rule.official_discount}x)
        </span>
        {savings ? (
          <Badge variant='secondary' className='text-[11px]'>
            -{savings}
          </Badge>
        ) : null}
      </div>
    )
  }

  const renderRuleModeBadge = (rule: MoziaPriceBookItem | null) => {
    if (!rule) {
      return (
        <Badge variant='outline' className='text-muted-foreground font-normal'>
          {t('Inherited default')}
        </Badge>
      )
    }
    if (rule.mode === 'custom_expr') {
      return <Badge variant='secondary'>{t('Custom Billing Expression')}</Badge>
    }
    return <Badge variant='default'>{t('Official Discount Factor')}</Badge>
  }

  const renderRowActions = (row: MergedBookModelRow) => {
    if (!props.canWriteBooks) return null
    const currentRule = row.rule
    if (!currentRule) {
      return (
        <Button
          type='button'
          variant='outline'
          size='xs'
          onClick={() => props.onAddRule(row.model_name)}
        >
          <Plus className='mr-1 size-3' />
          {t('Set rule')}
        </Button>
      )
    }
    return (
      <div className='flex justify-end gap-1.5'>
        <Button
          type='button'
          variant='outline'
          size='xs'
          onClick={() => props.onEditRule(currentRule)}
        >
          <Pencil className='mr-1 size-3' />
          {t('Edit')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='xs'
          className='text-destructive hover:text-destructive'
          title={t('Remove custom rule and revert to book default discount')}
          onClick={() => props.onDeleteRule(currentRule)}
        >
          <RotateCcw className='mr-1 size-3' />
          {t('Reset')}
        </Button>
      </div>
    )
  }

  return (
    <Card className='min-w-0 flex-1'>
      <CardHeader className='gap-4 border-b pb-4'>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <div className='min-w-0 space-y-1'>
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='text-base font-semibold'>{props.book.name}</h3>
              <code className='bg-muted rounded px-1.5 py-0.5 font-mono text-xs'>
                {props.book.code}
              </code>
              {props.book.is_default ? (
                <Badge variant='secondary'>{t('Platform Default')}</Badge>
              ) : null}
              <Badge variant={props.book.enabled ? 'default' : 'outline'}>
                {props.book.enabled ? t('Enabled') : t('Disabled')}
              </Badge>
            </div>
            <p className='text-muted-foreground text-xs'>
              {props.book.description ||
                t(
                  'Models without an explicit override automatically inherit the default official discount factor of this price book.'
                )}
            </p>
          </div>

          {props.canWriteBooks ? (
            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => props.onEditBook(props.book)}
              >
                <Pencil className='mr-1.5 size-3.5' />
                {t('Edit book')}
              </Button>
              {!props.book.is_default ? (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='text-destructive hover:text-destructive'
                  onClick={() => props.onDeleteBook(props.book)}
                >
                  <Trash2 className='mr-1.5 size-3.5' />
                  {t('Delete')}
                </Button>
              ) : null}
              <Button type='button' size='sm' onClick={() => props.onAddRule()}>
                <Plus className='mr-1.5 size-3.5' />
                {t('Add model price rule')}
              </Button>
            </div>
          ) : null}
        </div>

        <div className='grid gap-2.5 sm:grid-cols-3'>
          <div className='bg-muted/30 rounded-lg border px-3 py-2'>
            <div className='text-muted-foreground text-xs'>
              {t('Default Official Discount')}
            </div>
            <div className='mt-0.5 flex items-baseline gap-1.5'>
              <span className='font-mono text-base font-semibold'>
                {defaultPct}
              </span>
              <span className='text-muted-foreground font-mono text-xs'>
                ({props.book.default_official_discount}x)
              </span>
            </div>
          </div>

          <div className='bg-muted/30 rounded-lg border px-3 py-2'>
            <div className='text-muted-foreground text-xs'>
              {t('Dedicated Model Overrides')}
            </div>
            <div className='mt-0.5 flex items-baseline gap-1.5'>
              <span className='font-mono text-base font-semibold'>
                {props.book.items.length}
              </span>
              {officialCount > 0 ? (
                <span className='text-muted-foreground text-xs'>
                  / {officialCount} {t('official models')}
                </span>
              ) : null}
            </div>
          </div>

          <div className='bg-muted/30 flex items-center justify-between rounded-lg border px-3 py-2'>
            <div>
              <div className='text-muted-foreground text-xs'>
                {t('Customer Coverage')}
              </div>
              <div className='mt-0.5 text-sm font-semibold'>
                {props.book.is_default
                  ? t('All unbound direct users')
                  : t('{{count}} bound customers', {
                      count: props.book.bound_users,
                    })}
              </div>
            </div>
            {!props.book.is_default && props.canViewBindings ? (
              <Button
                type='button'
                variant='ghost'
                size='xs'
                onClick={() => props.onJumpToBindings(props.book.id)}
              >
                <Users className='mr-1 size-3.5' />
                {t('View')}
              </Button>
            ) : null}
          </div>
        </div>
      </CardHeader>

      <CardContent className='space-y-4 pt-4'>
        <div
          role='search'
          className='flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between'
        >
          <div className='flex flex-wrap items-center gap-2'>
            {hasOfficialCatalog ? (
              <div className='bg-muted inline-flex rounded-lg p-0.5'>
                <button
                  type='button'
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                    activeViewScope === 'all_official'
                      ? 'bg-background text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                  onClick={() => setViewScope('all_official')}
                >
                  {t('All Official Models')} ({officialCount})
                </button>
                <button
                  type='button'
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                    activeViewScope === 'overrides_only'
                      ? 'bg-background text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                  onClick={() => setViewScope('overrides_only')}
                >
                  {t('Configured Overrides')} ({props.book.items.length})
                </button>
              </div>
            ) : null}

            <div className='flex flex-wrap items-center gap-1'>
              {(
                [
                  { value: 'all', label: t('All') },
                  { value: 'official_discount', label: t('Discount Factor') },
                  { value: 'custom_expr', label: t('Custom Expression') },
                  ...(activeViewScope === 'all_official'
                    ? [
                        {
                          value: 'inherited' as const,
                          label: t('Inherited Default'),
                        },
                      ]
                    : []),
                ] as const
              ).map((chip) => (
                <Button
                  key={chip.value}
                  type='button'
                  size='xs'
                  variant={modeFilter === chip.value ? 'secondary' : 'ghost'}
                  onClick={() => setModeFilter(chip.value)}
                >
                  {chip.label}
                </Button>
              ))}
            </div>
          </div>

          <div className='relative w-full lg:w-72'>
            <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
            <Input
              type='search'
              value={searchQuery}
              autoCorrect='off'
              autoCapitalize='none'
              spellCheck={false}
              className='h-8 pl-8 text-xs'
              placeholder={t('Filter models, expressions, or notes...')}
              aria-label={t('Filter models, expressions, or notes...')}
              onChange={(event) => setSearchQuery(event.target.value)}
            />
          </div>
        </div>

        {filteredRows.length === 0 ? (
          <EmptyState
            icon={SlidersHorizontal}
            className='min-h-[220px]'
            bordered
            title={
              searchQuery || modeFilter !== 'all'
                ? t('No matching model rules')
                : t('No per-model overrides configured in this price book.')
            }
            description={
              searchQuery || modeFilter !== 'all'
                ? t('Try clearing the search keyword or mode filter.')
                : t(
                    'All models currently inherit {{pct}} of 1.0x official pricing. Add a rule when a model needs a dedicated discount or custom contract formula.',
                    { pct: defaultPct }
                  )
            }
            action={
              props.canWriteBooks ? (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  onClick={() => props.onAddRule()}
                >
                  <Plus className='mr-1.5 size-3.5' />
                  {t('Add model price rule')}
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div
            role='region'
            aria-label={t('Model pricing rules')}
            className='overflow-x-auto rounded-lg border'
          >
            <Table>
              <TableHeader>
                <TableRow className='bg-muted/40 hover:bg-muted/40'>
                  <TableHead>{t('Model')}</TableHead>
                  <TableHead>{t('1.0x Official Baseline')}</TableHead>
                  <TableHead>{t('Pricing Mode')}</TableHead>
                  <TableHead>{t('Effective Rule')}</TableHead>
                  <TableHead>{t('Note')}</TableHead>
                  <TableHead className='text-right'>{t('Actions')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredRows.map((row) => (
                  <TableRow key={row.model_name}>
                    <TableCell>
                      <div className='flex flex-col gap-0.5'>
                        <span className='font-mono text-xs font-medium'>
                          {row.model_name}
                        </span>
                        {row.vendor_name ? (
                          <span className='text-muted-foreground text-[11px]'>
                            {row.vendor_name}
                          </span>
                        ) : null}
                      </div>
                    </TableCell>
                    <TableCell>
                      {row.official ? (
                        <div className='flex items-center gap-1.5'>
                          <Badge
                            variant='outline'
                            className='shrink-0 font-mono text-[11px]'
                          >
                            {row.official.currency}
                          </Badge>
                          <code
                            title={row.official.billing_expr}
                            className='text-muted-foreground max-w-[220px] truncate font-mono text-xs'
                          >
                            {row.official.billing_expr}
                          </code>
                        </div>
                      ) : (
                        <span className='text-muted-foreground text-xs'>—</span>
                      )}
                    </TableCell>
                    <TableCell>{renderRuleModeBadge(row.rule)}</TableCell>
                    <TableCell>{renderEffectivePricingCell(row)}</TableCell>
                    <TableCell className='text-muted-foreground max-w-[180px] truncate text-xs'>
                      {row.rule?.note || '—'}
                    </TableCell>
                    <TableCell className='text-right'>
                      {renderRowActions(row)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
