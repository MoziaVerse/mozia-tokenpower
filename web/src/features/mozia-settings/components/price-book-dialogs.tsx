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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { AlertCircle, CheckCircle2, Copy } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { FieldGroup } from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import { previewMoziaBillingExpression } from '../api'
import {
  OVERRIDE_SOURCE_PRESETS,
  PRICE_BOOK_WILDCARD_MODEL,
  addDaysToLocalDateTimeInput,
  createPriceBookItemSchema,
  createPriceBookSchema,
  createUserPriceBookBindingSchema,
  createUserPriceOverrideSchema,
  type PriceBookFormValues,
  type PriceBookItemFormValues,
  type UserPriceBookBindingFormValues,
  type UserPriceOverrideFormValues,
} from '../lib/price-book-schema'
import type {
  MoziaCatalogModelOption,
  MoziaOfficialPricingEntry,
  MoziaPriceBook,
} from '../types'
import { DiscountPresetChips } from './discount-preset-chips'
import { MoziaModelPicker } from './mozia-model-picker'
import { MoziaUserPicker } from './mozia-user-picker'

const ALL_GROUPS_SENTINEL = '__all__'

function buildSelectableGroups(
  groups: readonly string[],
  currentValue?: string
): string[] {
  const seen = new Set<string>()
  const result: string[] = []
  for (const raw of groups) {
    const trimmed = raw.trim()
    if (!trimmed || seen.has(trimmed)) continue
    seen.add(trimmed)
    result.push(trimmed)
  }
  const current = currentValue?.trim()
  if (current && !seen.has(current)) {
    result.push(current)
  }
  return result
}

type PriceBookDialogProps = {
  open: boolean
  editing: boolean
  cloningFromName?: string
  isDefaultBook: boolean
  pending: boolean
  defaultValues: PriceBookFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: PriceBookFormValues) => Promise<void>
}

export function PriceBookDialog(props: PriceBookDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createPriceBookSchema(t), [t])
  const form = useForm<PriceBookFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  let dialogTitle = t('Create price book')
  if (props.cloningFromName) {
    dialogTitle = t('Clone price book')
  } else if (props.editing) {
    dialogTitle = t('Edit price book')
  }

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{dialogTitle}</DialogTitle>
          <DialogDescription>
            {props.cloningFromName
              ? t(
                  'Create a new price book copying all group and model rules from "{{book}}".',
                  {
                    book: props.cloningFromName,
                    interpolation: { escapeValue: false },
                  }
                )
              : t(
                  'Configure an official-price discount schedule with a mandatory fallback factor for newly onboarded models.'
                )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='code'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Price Book Code')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          autoCorrect='off'
                          autoCapitalize='none'
                          spellCheck={false}
                          disabled={props.isDefaultBook || props.pending}
                          placeholder='ka_enterprise'
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='name'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Price Book Name')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          disabled={props.pending}
                          placeholder={t('KA Enterprise Tier')}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>
              <FormField
                control={form.control}
                name='default_official_discount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Default Official Discount')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={0.000001}
                        max={10}
                        step='any'
                        value={Number.isNaN(field.value) ? '' : field.value}
                        disabled={props.pending}
                        onChange={(event) =>
                          field.onChange(event.target.valueAsNumber)
                        }
                      />
                    </FormControl>
                    <DiscountPresetChips
                      value={field.value}
                      disabled={props.pending}
                      onSelect={(factor) =>
                        form.setValue('default_official_discount', factor, {
                          shouldDirty: true,
                          shouldValidate: true,
                        })
                      }
                    />
                    <FormDescription>
                      {t(
                        'Applied automatically to any model without a dedicated rule in this price book.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='description'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Description')}</FormLabel>
                    <FormControl>
                      <Textarea {...field} rows={2} disabled={props.pending} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {!props.isDefaultBook ? (
                <FormField
                  control={form.control}
                  name='enabled'
                  render={({ field }) => (
                    <FormItem className='flex items-center justify-between rounded-md border p-3'>
                      <FormLabel>{t('Enabled')}</FormLabel>
                      <FormControl>
                        <Switch
                          checked={field.value}
                          disabled={props.pending}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </FormItem>
                  )}
                />
              ) : null}
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type PriceBookItemDialogProps = {
  open: boolean
  editing: boolean
  pending: boolean
  bookName?: string
  groups: readonly string[]
  models: readonly MoziaCatalogModelOption[]
  officialPricingMap: Record<string, MoziaOfficialPricingEntry>
  defaultValues: PriceBookItemFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: PriceBookItemFormValues) => Promise<void>
}

export function PriceBookItemDialog(props: PriceBookItemDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const schema = useMemo(() => createPriceBookItemSchema(t), [t])
  const form = useForm<PriceBookItemFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })
  const mode = useWatch({
    control: form.control,
    name: 'mode',
  })
  const watchedGroupName = useWatch({
    control: form.control,
    name: 'group_name',
  })
  const watchedModelName = useWatch({
    control: form.control,
    name: 'model_name',
  })
  const watchedCurrency = useWatch({
    control: form.control,
    name: 'currency',
  })
  const watchedExpr = useWatch({
    control: form.control,
    name: 'custom_expr',
  })

  const [debouncedExpr, setDebouncedExpr] = useState('')

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedExpr((watchedExpr ?? '').trim())
    }, 300)
    return () => window.clearTimeout(timer)
  }, [watchedExpr])

  const trimmedGroup = (watchedGroupName ?? '').trim()
  const trimmedModel = (watchedModelName ?? '').trim()
  const isWildcardModel = trimmedModel === PRICE_BOOK_WILDCARD_MODEL
  const selectableGroups = useMemo(
    () => buildSelectableGroups(props.groups, trimmedGroup),
    [props.groups, trimmedGroup]
  )
  const officialEntry =
    trimmedModel && !isWildcardModel
      ? props.officialPricingMap[trimmedModel]
      : undefined
  let priorityLabel: string | null = null
  if (trimmedGroup && trimmedModel && !isWildcardModel) {
    priorityLabel = t('Priority 1: Specific group + specific model')
  } else if (trimmedGroup && isWildcardModel) {
    priorityLabel = t('Priority 2: All models in group (*)')
  } else if (!trimmedGroup && trimmedModel && !isWildcardModel) {
    priorityLabel = t('Priority 3: Model across all groups')
  }

  const exprPreviewQuery = useQuery({
    queryKey: [
      'mozia',
      'expr-preview',
      trimmedModel,
      watchedCurrency,
      debouncedExpr,
    ],
    queryFn: () =>
      previewMoziaBillingExpression({
        model_name: trimmedModel || 'preview-model',
        billing_expr: debouncedExpr,
        currency: watchedCurrency,
        compare_target: officialEntry ? 'official' : '',
      }),
    enabled:
      props.open &&
      mode === 'custom_expr' &&
      debouncedExpr.length > 0 &&
      debouncedExpr === watchedExpr?.trim(),
    staleTime: 15_000,
  })

  const formatPreviewAmount = (amount?: number) => {
    if (amount == null || !Number.isFinite(amount)) return '—'
    return formatBillingCurrencyFromUSD(amount, {
      locale,
      digitsLarge: 6,
      digitsSmall: 6,
      abbreviate: false,
    })
  }

  const renderExprPreviewBody = () => {
    const preview = exprPreviewQuery.data
    if (!preview) return null
    if (!preview.valid) {
      return (
        <div className='text-destructive flex items-start gap-1.5'>
          <AlertCircle className='mt-0.5 size-3.5 shrink-0' />
          <span className='break-all'>
            {preview.error || t('Invalid billing expression')}
          </span>
        </div>
      )
    }

    let comparisonText = ''
    if (preview.comparison?.matched && preview.comparison.min_discount) {
      comparisonText = preview.comparison.uniform
        ? `${preview.comparison.min_discount}x ${t('of official')}`
        : `${preview.comparison.min_discount}x ~ ${preview.comparison.max_discount}x ${t('of official')}`
    }

    return (
      <div className='space-y-2'>
        <div className='flex flex-wrap items-center gap-2 text-emerald-600 dark:text-emerald-400'>
          <CheckCircle2 className='size-3.5 shrink-0' />
          <span>{t('Expression syntax is valid')}</span>
          {comparisonText ? (
            <Badge variant='secondary' className='text-xs'>
              {comparisonText}
            </Badge>
          ) : null}
        </div>
        {preview.items.length > 0 ? (
          <div className='grid gap-1 sm:grid-cols-2'>
            {preview.items.slice(0, 6).map((item) => (
              <div
                key={item.key}
                className='bg-background flex items-center justify-between rounded border px-2 py-1'
              >
                <span className='text-muted-foreground truncate'>
                  {item.item}
                </span>
                <span className='ml-2 shrink-0 font-mono'>
                  {formatPreviewAmount(item.our_amount_usd)} / {item.unit}
                </span>
              </div>
            ))}
          </div>
        ) : null}
      </div>
    )
  }

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-xl'>
        <DialogHeader>
          <DialogTitle>
            {props.editing
              ? t('Edit model price rule')
              : t('Add model price rule')}
          </DialogTitle>
          <DialogDescription>
            {props.bookName
              ? t('Configure a model rule inside price book "{{book}}".', {
                  book: props.bookName,
                  interpolation: { escapeValue: false },
                })
              : t(
                  'Override one model inside this price book using an official discount factor or a custom billing expression.'
                )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <FormField
                control={form.control}
                name='group_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Group Scope')}</FormLabel>
                    <FormControl>
                      <Select<string>
                        value={field.value || ALL_GROUPS_SENTINEL}
                        disabled={props.editing || props.pending}
                        onValueChange={(val) => {
                          const nextGroup =
                            !val || val === ALL_GROUPS_SENTINEL ? '' : val
                          field.onChange(nextGroup)
                        }}
                      >
                        <SelectTrigger className='w-full'>
                          <SelectValue
                            placeholder={t('All groups (any group)')}
                          />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value={ALL_GROUPS_SENTINEL}>
                              {t('All groups (any group)')}
                            </SelectItem>
                            {selectableGroups.map((group) => (
                              <SelectItem key={group} value={group}>
                                {group}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Select a channel group to price that upstream tier (supports "*" for all models in the group), or leave as All groups for a model-wide rule.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='model_name'
                render={({ field }) => (
                  <FormItem>
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <FormLabel>{t('Model')}</FormLabel>
                      {priorityLabel ? (
                        <Badge variant='secondary' className='text-[11px]'>
                          {priorityLabel}
                        </Badge>
                      ) : null}
                    </div>
                    <FormControl>
                      <MoziaModelPicker
                        id='mozia-price-book-item-model'
                        value={field.value}
                        disabled={props.editing || props.pending}
                        allowWildcard={Boolean(trimmedGroup)}
                        models={props.models}
                        officialPricingMap={props.officialPricingMap}
                        showOfficialBaseline
                        onChange={(val) => {
                          field.onChange(val)
                          if (val.trim() === PRICE_BOOK_WILDCARD_MODEL) {
                            form.setValue('mode', 'official_discount', {
                              shouldDirty: true,
                              shouldValidate: true,
                            })
                          }
                        }}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='mode'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Pricing Mode')}</FormLabel>
                    <div className='grid gap-2 sm:grid-cols-2'>
                      <button
                        type='button'
                        disabled={props.pending}
                        onClick={() => field.onChange('official_discount')}
                        className={`rounded-lg border p-3 text-left transition-colors ${
                          field.value === 'official_discount'
                            ? 'border-primary bg-primary/5 ring-primary/20 ring-2'
                            : 'hover:bg-muted/50'
                        }`}
                      >
                        <div className='text-sm font-medium'>
                          {t('Official Discount Factor')}
                        </div>
                        <p className='text-muted-foreground mt-0.5 text-xs'>
                          {t(
                            'Auto-tracks 1.0x vendor official pricing by multiplier.'
                          )}
                        </p>
                      </button>
                      <button
                        type='button'
                        disabled={props.pending || isWildcardModel}
                        onClick={() => field.onChange('custom_expr')}
                        className={`rounded-lg border p-3 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                          field.value === 'custom_expr'
                            ? 'border-primary bg-primary/5 ring-primary/20 ring-2'
                            : 'hover:bg-muted/50'
                        }`}
                      >
                        <div className='text-sm font-medium'>
                          {t('Custom Billing Expression')}
                        </div>
                        <p className='text-muted-foreground mt-0.5 text-xs'>
                          {isWildcardModel
                            ? t(
                                'Wildcard "*" only supports Official Discount Factor'
                              )
                            : t(
                                'Fixed contract formula in CNY or USD (e.g. KA negotiated rate).'
                              )}
                        </p>
                      </button>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {mode === 'official_discount' ? (
                <FormField
                  control={form.control}
                  name='official_discount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Official Discount')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={0.000001}
                          max={10}
                          step='any'
                          value={Number.isNaN(field.value) ? '' : field.value}
                          disabled={props.pending}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <DiscountPresetChips
                        value={field.value}
                        disabled={props.pending}
                        onSelect={(factor) =>
                          form.setValue('official_discount', factor, {
                            shouldDirty: true,
                            shouldValidate: true,
                          })
                        }
                      />
                      <FormMessage />
                    </FormItem>
                  )}
                />
              ) : (
                <div className='space-y-4'>
                  <div className='flex flex-wrap items-end justify-between gap-3'>
                    <FormField
                      control={form.control}
                      name='currency'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Currency')}</FormLabel>
                          <div className='flex gap-2'>
                            {(['CNY', 'USD'] as const).map((curr) => (
                              <Button
                                key={curr}
                                type='button'
                                size='sm'
                                variant={
                                  field.value === curr ? 'default' : 'outline'
                                }
                                disabled={props.pending}
                                onClick={() => field.onChange(curr)}
                              >
                                {curr}
                              </Button>
                            ))}
                          </div>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    {officialEntry ? (
                      <Button
                        type='button'
                        size='xs'
                        variant='outline'
                        disabled={props.pending}
                        onClick={() => {
                          const nextCurrency =
                            officialEntry.currency === 'USD' ? 'USD' : 'CNY'
                          form.setValue('currency', nextCurrency, {
                            shouldDirty: true,
                          })
                          form.setValue(
                            'custom_expr',
                            officialEntry.billing_expr,
                            {
                              shouldDirty: true,
                              shouldValidate: true,
                            }
                          )
                        }}
                      >
                        <Copy className='mr-1.5 size-3.5' />
                        {t('Copy official expression as template')}
                      </Button>
                    ) : null}
                  </div>

                  <FormField
                    control={form.control}
                    name='custom_expr'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Custom Billing Expression')}</FormLabel>
                        <FormControl>
                          <Textarea
                            {...field}
                            rows={3}
                            autoCorrect='off'
                            autoCapitalize='none'
                            spellCheck={false}
                            className='font-mono text-xs'
                            disabled={props.pending}
                            placeholder='tier("ka", p * 2 + c * 8)'
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  {debouncedExpr && debouncedExpr === watchedExpr?.trim() ? (
                    <div className='bg-muted/30 rounded-lg border p-3 text-xs'>
                      <div className='mb-1.5 flex items-center justify-between gap-2'>
                        <span className='font-medium'>
                          {t('Live Expression Preview')}
                        </span>
                        {exprPreviewQuery.isFetching ? (
                          <Spinner className='size-3.5' />
                        ) : null}
                      </div>
                      {renderExprPreviewBody()}
                    </div>
                  ) : null}
                </div>
              )}

              <FormField
                control={form.control}
                name='note'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Note')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={props.pending}
                        placeholder={t('Optional contract or operator remark')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type UserBindingDialogProps = {
  open: boolean
  editing?: boolean
  initialUsername?: string
  pending: boolean
  books: Pick<MoziaPriceBook, 'id' | 'name' | 'code'>[]
  defaultValues: UserPriceBookBindingFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: UserPriceBookBindingFormValues) => Promise<void>
}

export function UserPriceBookBindingDialog(props: UserBindingDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createUserPriceBookBindingSchema(t), [t])
  const form = useForm<UserPriceBookBindingFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>
            {props.editing
              ? t('Update customer price book binding')
              : t('Bind User to Price Book')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Assign a direct customer to a dedicated KA price book instead of the platform default.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <FormField
                control={form.control}
                name='user_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Customer')}</FormLabel>
                    <FormControl>
                      <MoziaUserPicker
                        id='mozia-binding-user-picker'
                        userId={field.value}
                        initialUsername={props.initialUsername}
                        disabled={Boolean(props.editing) || props.pending}
                        onChange={(userId) => field.onChange(userId)}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='price_book_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Price Book')}</FormLabel>
                    <FormControl>
                      <Select<string>
                        value={field.value > 0 ? String(field.value) : ''}
                        disabled={props.pending}
                        onValueChange={(val) => {
                          if (val) field.onChange(Number(val))
                        }}
                      >
                        <SelectTrigger className='w-full'>
                          <SelectValue placeholder={t('Select a price book')} />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {props.books.map((book) => (
                              <SelectItem key={book.id} value={String(book.id)}>
                                {book.name} ({book.code})
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='note'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Note')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={props.pending}
                        placeholder={t('Optional KA account or contract note')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type UserPriceOverrideDialogProps = {
  open: boolean
  editing: boolean
  initialUsername?: string
  pending: boolean
  groups: readonly string[]
  models: readonly MoziaCatalogModelOption[]
  officialPricingMap: Record<string, MoziaOfficialPricingEntry>
  defaultValues: UserPriceOverrideFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: UserPriceOverrideFormValues) => Promise<void>
}

export function UserPriceOverrideDialog(props: UserPriceOverrideDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createUserPriceOverrideSchema(t), [t])
  const form = useForm<UserPriceOverrideFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })
  const watchedGroupName = useWatch({
    control: form.control,
    name: 'group_name',
  })
  const selectableGroups = useMemo(
    () => buildSelectableGroups(props.groups, watchedGroupName),
    [props.groups, watchedGroupName]
  )

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-xl'>
        <DialogHeader>
          <DialogTitle>
            {props.editing
              ? t('Edit user price override')
              : t('Add user price override')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Grant a temporary or scenario-pack model discount anchored to official pricing. Billing uses MIN(price book, active override) and never compounds.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <FormField
                control={form.control}
                name='user_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Customer')}</FormLabel>
                    <FormControl>
                      <MoziaUserPicker
                        id='mozia-override-user-picker'
                        userId={field.value}
                        initialUsername={props.initialUsername}
                        disabled={props.editing || props.pending}
                        onChange={(userId) => field.onChange(userId)}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='group_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Group Scope')}</FormLabel>
                    <FormControl>
                      <Select<string>
                        value={field.value || ALL_GROUPS_SENTINEL}
                        disabled={props.editing || props.pending}
                        onValueChange={(val) => {
                          const nextGroup =
                            !val || val === ALL_GROUPS_SENTINEL ? '' : val
                          field.onChange(nextGroup)
                        }}
                      >
                        <SelectTrigger className='w-full'>
                          <SelectValue
                            placeholder={t('All groups (any group)')}
                          />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value={ALL_GROUPS_SENTINEL}>
                              {t('All groups (any group)')}
                            </SelectItem>
                            {selectableGroups.map((group) => (
                              <SelectItem key={group} value={group}>
                                {group}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Limit this personal discount to one group (e.g. AWS Bedrock), or leave as All groups.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='model_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Model')}</FormLabel>
                    <FormControl>
                      <MoziaModelPicker
                        id='mozia-override-model-picker'
                        value={field.value}
                        disabled={props.editing || props.pending}
                        allowWildcard
                        models={props.models}
                        officialPricingMap={props.officialPricingMap}
                        showOfficialBaseline
                        onChange={(val) => field.onChange(val)}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='official_discount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Official Discount')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={0.000001}
                        max={10}
                        step='any'
                        value={Number.isNaN(field.value) ? '' : field.value}
                        disabled={props.pending}
                        onChange={(event) =>
                          field.onChange(event.target.valueAsNumber)
                        }
                      />
                    </FormControl>
                    <DiscountPresetChips
                      value={field.value}
                      disabled={props.pending}
                      onSelect={(factor) =>
                        form.setValue('official_discount', factor, {
                          shouldDirty: true,
                          shouldValidate: true,
                        })
                      }
                    />
                    <FormMessage />
                  </FormItem>
                )}
              />

              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='source'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Source')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          autoCorrect='off'
                          autoCapitalize='none'
                          spellCheck={false}
                          disabled={props.editing || props.pending}
                          placeholder='scenario_pack'
                        />
                      </FormControl>
                      {!props.editing ? (
                        <div className='flex flex-wrap gap-1 pt-1'>
                          {OVERRIDE_SOURCE_PRESETS.map((preset) => (
                            <Button
                              key={preset}
                              type='button'
                              size='xs'
                              variant={
                                field.value === preset ? 'default' : 'outline'
                              }
                              disabled={props.pending}
                              className='font-mono text-[11px]'
                              onClick={() =>
                                form.setValue('source', preset, {
                                  shouldDirty: true,
                                  shouldValidate: true,
                                })
                              }
                            >
                              {preset}
                            </Button>
                          ))}
                        </div>
                      ) : null}
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='expires_at_input'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Expires At (Optional)')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='datetime-local'
                          disabled={props.pending}
                        />
                      </FormControl>
                      <div className='flex flex-wrap gap-1 pt-1'>
                        <Button
                          type='button'
                          size='xs'
                          variant={!field.value ? 'default' : 'outline'}
                          disabled={props.pending}
                          onClick={() =>
                            form.setValue('expires_at_input', '', {
                              shouldDirty: true,
                            })
                          }
                        >
                          {t('Never')}
                        </Button>
                        {([7, 30, 90] as const).map((days) => (
                          <Button
                            key={days}
                            type='button'
                            size='xs'
                            variant='outline'
                            disabled={props.pending}
                            onClick={() =>
                              form.setValue(
                                'expires_at_input',
                                addDaysToLocalDateTimeInput(days),
                                { shouldDirty: true }
                              )
                            }
                          >
                            {t('+{{days}} days', { days })}
                          </Button>
                        ))}
                      </div>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>

              <FormField
                control={form.control}
                name='note'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Note')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={props.pending}
                        placeholder={t('Optional promo or ticket reference')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}
