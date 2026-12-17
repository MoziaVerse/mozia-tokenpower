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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  BookOpen,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Tag,
  Trash2,
  Users,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { GroupBadge } from '@/components/group-badge'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SettingsPageActionsPortal,
  SettingsPageProvider,
  SettingsPageTitleStatusPortal,
} from '@/features/system-settings/components/settings-page-context'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  cloneMoziaPriceBook,
  createMoziaPriceBook,
  deleteMoziaPriceBook,
  deleteMoziaPriceBookItem,
  deleteMoziaUserPriceBookBinding,
  deleteMoziaUserPriceOverride,
  getMoziaGroups,
  getMoziaOfficialPricingSnapshot,
  getMoziaBindingOptions,
  getMoziaPriceBooks,
  getMoziaPublicModelCatalog,
  getMoziaUserPriceBookBindings,
  getMoziaUserPriceOverrides,
  saveMoziaPriceBookItem,
  saveMoziaUserPriceBookBinding,
  saveMoziaUserPriceOverride,
  updateMoziaPriceBook,
} from './api'
import { PriceBookCatalogPanel } from './components/price-book-catalog-panel'
import {
  PriceBookDialog,
  PriceBookItemDialog,
  UserPriceBookBindingDialog,
  UserPriceOverrideDialog,
} from './components/price-book-dialogs'
import {
  PRICE_BOOK_WILDCARD_MODEL,
  formatOfficialDiscountPercentage,
  formatOfficialDiscountSavingsPercentage,
  getOverrideExpiryStatus,
  type PriceBookFormValues,
  type PriceBookItemFormValues,
  type UserPriceBookBindingFormValues,
  type UserPriceOverrideFormValues,
} from './lib/price-book-schema'
import type {
  MoziaCatalogModelOption,
  MoziaPriceBook,
  MoziaPriceBookItem,
  MoziaUserPriceBookBinding,
  MoziaUserPriceOverride,
} from './types'

type PriceWorkspaceTab = 'books' | 'bindings' | 'overrides'
type OverrideExpiryFilter = 'all' | 'permanent' | 'expiring_soon' | 'active'

const priceBooksQueryKey = ['mozia', 'price-books'] as const
const priceBindingsQueryKey = ['mozia', 'price-book-bindings'] as const
const priceOverridesQueryKey = ['mozia', 'user-price-overrides'] as const
const officialPricingQueryKey = ['mozia', 'official-pricing-snapshot'] as const
const publicCatalogQueryKey = ['mozia', 'public-model-catalog'] as const
const groupsQueryKey = ['mozia', 'groups'] as const

function toLocalDateTimeInput(unixSeconds: number): string {
  if (!unixSeconds || unixSeconds <= 0) return ''
  const date = new Date(unixSeconds * 1000)
  const offsetMs = date.getTimezoneOffset() * 60 * 1000
  return new Date(date.getTime() - offsetMs).toISOString().slice(0, 16)
}

function fromLocalDateTimeInput(raw: string): number {
  if (!raw.trim()) return 0
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed) && parsed > 0 ? Math.floor(parsed / 1000) : 0
}

export function MoziaPriceBooksSection() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const user = useAuthStore((s) => s.auth.user)

  const canReadBooks =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.MODEL_PRICING,
      ADMIN_PERMISSION_ACTIONS.READ
    )
  const canWriteBooks =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.MODEL_PRICING,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )
  const canReadUserPricing =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.USER_RATIO,
      ADMIN_PERMISSION_ACTIONS.READ
    )
  const canWriteUserPricing =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.USER_RATIO,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )

  const defaultTab: PriceWorkspaceTab = canReadBooks ? 'books' : 'bindings'
  const [activeTab, setActiveTab] = useState<PriceWorkspaceTab>(defaultTab)
  const [selectedBookId, setSelectedBookId] = useState<number | null>(null)
  const [bookRailSearch, setBookRailSearch] = useState('')

  const [bookDialogOpen, setBookDialogOpen] = useState(false)
  const [editingBook, setEditingBook] = useState<MoziaPriceBook | null>(null)
  const [cloningBook, setCloningBook] = useState<MoziaPriceBook | null>(null)
  const [deletingBook, setDeletingBook] = useState<MoziaPriceBook | null>(null)

  const [itemDialogOpen, setItemDialogOpen] = useState(false)
  const [editingItem, setEditingItem] = useState<MoziaPriceBookItem | null>(
    null
  )
  const [prefillItemModel, setPrefillItemModel] = useState('')
  const [deletingItem, setDeletingItem] = useState<MoziaPriceBookItem | null>(
    null
  )

  const [bindingSearch, setBindingSearch] = useState('')
  const [bindingBookFilter, setBindingBookFilter] = useState<string>('all')
  const [bindingDialogOpen, setBindingDialogOpen] = useState(false)
  const [editingBinding, setEditingBinding] =
    useState<MoziaUserPriceBookBinding | null>(null)
  const [deletingBinding, setDeletingBinding] =
    useState<MoziaUserPriceBookBinding | null>(null)

  const [overrideSearch, setOverrideSearch] = useState('')
  const [overrideSourceFilter, setOverrideSourceFilter] =
    useState<string>('all')
  const [overrideExpiryFilter, setOverrideExpiryFilter] =
    useState<OverrideExpiryFilter>('all')
  const [overrideDialogOpen, setOverrideDialogOpen] = useState(false)
  const [editingOverride, setEditingOverride] =
    useState<MoziaUserPriceOverride | null>(null)
  const [deletingOverride, setDeletingOverride] =
    useState<MoziaUserPriceOverride | null>(null)

  const booksQuery = useQuery({
    queryKey: priceBooksQueryKey,
    queryFn: getMoziaPriceBooks,
    enabled: canReadBooks,
  })
  const officialPricingQuery = useQuery({
    queryKey: officialPricingQueryKey,
    queryFn: getMoziaOfficialPricingSnapshot,
    enabled: canReadBooks,
    staleTime: 60_000,
  })
  const publicCatalogQuery = useQuery({
    queryKey: publicCatalogQueryKey,
    queryFn: getMoziaPublicModelCatalog,
    staleTime: 60_000,
  })
  const groupsQuery = useQuery({
    queryKey: groupsQueryKey,
    queryFn: getMoziaGroups,
    staleTime: 60_000,
  })
  const optionsQuery = useQuery({
    queryKey: [...priceBindingsQueryKey, 'options'],
    queryFn: getMoziaBindingOptions,
    enabled: canReadUserPricing && !canReadBooks,
  })
  const bindingsQuery = useQuery({
    queryKey: priceBindingsQueryKey,
    queryFn: getMoziaUserPriceBookBindings,
    enabled: canReadUserPricing,
  })
  const overridesQuery = useQuery({
    queryKey: priceOverridesQueryKey,
    queryFn: getMoziaUserPriceOverrides,
    enabled: canReadUserPricing,
  })

  const officialPricingMap = useMemo(
    () => officialPricingQuery.data?.entries ?? {},
    [officialPricingQuery.data?.entries]
  )

  const catalogModels = useMemo<MoziaCatalogModelOption[]>(() => {
    const map = new Map<string, MoziaCatalogModelOption>()
    for (const [modelName, official] of Object.entries(officialPricingMap)) {
      map.set(modelName, {
        model_name: modelName,
        official,
      })
    }
    for (const item of publicCatalogQuery.data ?? []) {
      const existing = map.get(item.model_name)
      map.set(item.model_name, {
        model_name: item.model_name,
        vendor_name: item.vendor_name,
        official: existing?.official ?? officialPricingMap[item.model_name],
      })
    }
    return [...map.values()].sort((a, b) =>
      a.model_name.localeCompare(b.model_name)
    )
  }, [officialPricingMap, publicCatalogQuery.data])

  const books = useMemo(() => {
    const raw = booksQuery.data ?? []
    return [...raw].sort((a, b) => {
      if (a.is_default !== b.is_default) return a.is_default ? -1 : 1
      return a.id - b.id
    })
  }, [booksQuery.data])

  const availableGroups = useMemo(() => {
    const set = new Set<string>()
    for (const g of groupsQuery.data ?? []) {
      const trimmed = g.trim()
      if (trimmed) set.add(trimmed)
    }
    for (const model of publicCatalogQuery.data ?? []) {
      for (const g of model.enable_groups ?? []) {
        const trimmed = g.trim()
        if (trimmed && trimmed !== 'all') set.add(trimmed)
      }
    }
    for (const book of books) {
      for (const item of book.items) {
        if (item.group_name) set.add(item.group_name)
      }
    }
    for (const ov of overridesQuery.data ?? []) {
      if (ov.group_name) set.add(ov.group_name)
    }
    return [...set].sort((a, b) => a.localeCompare(b))
  }, [books, groupsQuery.data, overridesQuery.data, publicCatalogQuery.data])

  const bindingBooks = canReadBooks
    ? books.filter((book) => book.enabled)
    : (optionsQuery.data ?? [])
  const filteredRailBooks = useMemo(() => {
    const term = bookRailSearch.trim().toLowerCase()
    if (!term) return books
    return books.filter(
      (book) =>
        book.name.toLowerCase().includes(term) ||
        book.code.toLowerCase().includes(term)
    )
  }, [bookRailSearch, books])

  const selectedBook = useMemo(() => {
    if (books.length === 0) return null
    if (selectedBookId !== null) {
      const found = books.find((b) => b.id === selectedBookId)
      if (found) return found
    }
    return books[0] ?? null
  }, [books, selectedBookId])

  const bindings = useMemo(() => bindingsQuery.data ?? [], [bindingsQuery.data])
  const filteredBindings = useMemo(() => {
    const term = bindingSearch.trim().toLowerCase()
    return bindings.filter((item) => {
      if (
        bindingBookFilter !== 'all' &&
        String(item.price_book_id) !== bindingBookFilter
      ) {
        return false
      }
      if (!term) return true
      return (
        String(item.user_id).includes(term) ||
        item.username.toLowerCase().includes(term) ||
        item.price_book_name.toLowerCase().includes(term) ||
        item.price_book_code.toLowerCase().includes(term) ||
        item.note.toLowerCase().includes(term)
      )
    })
  }, [bindingBookFilter, bindingSearch, bindings])

  const overrides = useMemo(
    () => overridesQuery.data ?? [],
    [overridesQuery.data]
  )
  const overrideSources = useMemo(() => {
    const set = new Set<string>()
    for (const item of overrides) {
      set.add(item.source || 'manual')
    }
    return [...set].sort()
  }, [overrides])

  const filteredOverrides = useMemo(() => {
    const term = overrideSearch.trim().toLowerCase()
    const nowSec = Math.floor(overridesQuery.dataUpdatedAt / 1000)
    return overrides.filter((item) => {
      const normalizedSource = item.source || 'manual'
      if (
        overrideSourceFilter !== 'all' &&
        normalizedSource !== overrideSourceFilter
      ) {
        return false
      }
      if (overrideExpiryFilter !== 'all') {
        const status = getOverrideExpiryStatus(item.expires_at, nowSec)
        if (status !== overrideExpiryFilter) return false
      }
      if (!term) return true
      return (
        String(item.user_id).includes(term) ||
        item.username.toLowerCase().includes(term) ||
        (item.group_name || '').toLowerCase().includes(term) ||
        item.model_name.toLowerCase().includes(term) ||
        normalizedSource.toLowerCase().includes(term) ||
        item.note.toLowerCase().includes(term)
      )
    })
  }, [
    overrideExpiryFilter,
    overrideSearch,
    overrideSourceFilter,
    overrides,
    overridesQuery.dataUpdatedAt,
  ])

  const saveBookMutation = useMutation({
    mutationFn: async (values: PriceBookFormValues) => {
      if (cloningBook) {
        return cloneMoziaPriceBook(cloningBook.id, values)
      }
      if (editingBook) {
        return updateMoziaPriceBook(editingBook.id, values)
      }
      return createMoziaPriceBook(values)
    },
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setSelectedBookId(saved.id)
      setBookDialogOpen(false)
      setEditingBook(null)
      setCloningBook(null)
      toast.success(
        cloningBook ? t('Price book cloned') : t('Price book saved')
      )
    },
    onError: (err) => handleServerError(err),
  })

  const deleteBookMutation = useMutation({
    mutationFn: (id: number) => deleteMoziaPriceBook(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      setDeletingBook(null)
      toast.success(t('Price book deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveItemMutation = useMutation({
    mutationFn: async (values: PriceBookItemFormValues) => {
      if (!selectedBook) throw new Error('No price book selected')
      return saveMoziaPriceBookItem(selectedBook.id, {
        group_name: values.group_name,
        model_name: values.model_name,
        mode: values.mode,
        official_discount: values.official_discount,
        currency: values.mode === 'custom_expr' ? values.currency : '',
        custom_expr: values.mode === 'custom_expr' ? values.custom_expr : '',
        note: values.note,
      })
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setItemDialogOpen(false)
      setEditingItem(null)
      setPrefillItemModel('')
      toast.success(t('Model price rule saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteItemMutation = useMutation({
    mutationFn: async (item: MoziaPriceBookItem) =>
      deleteMoziaPriceBookItem(
        item.price_book_id,
        item.model_name,
        item.group_name ?? ''
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setDeletingItem(null)
      toast.success(t('Model price rule deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveBindingMutation = useMutation({
    mutationFn: (values: UserPriceBookBindingFormValues) =>
      saveMoziaUserPriceBookBinding(values),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setBindingDialogOpen(false)
      setEditingBinding(null)
      toast.success(t('User price book binding saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteBindingMutation = useMutation({
    mutationFn: (userId: number) => deleteMoziaUserPriceBookBinding(userId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setDeletingBinding(null)
      toast.success(t('User price book binding removed'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveOverrideMutation = useMutation({
    mutationFn: (values: UserPriceOverrideFormValues) =>
      saveMoziaUserPriceOverride({
        user_id: values.user_id,
        group_name: values.group_name,
        model_name: values.model_name,
        official_discount: values.official_discount,
        source: values.source,
        expires_at: fromLocalDateTimeInput(values.expires_at_input),
        note: values.note,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceOverridesQueryKey })
      setOverrideDialogOpen(false)
      setEditingOverride(null)
      toast.success(t('User price override saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteOverrideMutation = useMutation({
    mutationFn: (item: MoziaUserPriceOverride) =>
      deleteMoziaUserPriceOverride(item),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceOverridesQueryKey })
      setDeletingOverride(null)
      toast.success(t('User price override deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const refreshWorkspace = () => {
    if (canReadBooks) {
      void booksQuery.refetch()
      void officialPricingQuery.refetch()
    }
    if (canReadUserPricing) {
      if (!canReadBooks) void optionsQuery.refetch()
      void bindingsQuery.refetch()
      void overridesQuery.refetch()
    }
  }

  const isRefreshing =
    optionsQuery.isFetching ||
    booksQuery.isFetching ||
    bindingsQuery.isFetching ||
    overridesQuery.isFetching

  let bookDefaults: PriceBookFormValues = {
    code: '',
    name: '',
    default_official_discount: 0.9,
    description: '',
    enabled: true,
  }
  if (cloningBook) {
    bookDefaults = {
      code: `${cloningBook.code}_copy`,
      name: `${cloningBook.name} (${t('Copy')})`,
      default_official_discount: cloningBook.default_official_discount,
      description: cloningBook.description,
      enabled: true,
    }
  } else if (editingBook) {
    bookDefaults = {
      code: editingBook.code,
      name: editingBook.name,
      default_official_discount: editingBook.default_official_discount,
      description: editingBook.description,
      enabled: editingBook.enabled,
    }
  }

  const itemDefaults: PriceBookItemFormValues = editingItem
    ? {
        group_name: editingItem.group_name ?? '',
        model_name: editingItem.model_name,
        mode: editingItem.mode,
        official_discount:
          editingItem.mode === 'official_discount'
            ? editingItem.official_discount
            : 1,
        currency: editingItem.currency === 'USD' ? 'USD' : 'CNY',
        custom_expr: editingItem.custom_expr,
        note: editingItem.note,
      }
    : {
        group_name: '',
        model_name: prefillItemModel,
        mode: 'official_discount',
        official_discount: selectedBook?.default_official_discount ?? 0.85,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }

  const bindingDefaults: UserPriceBookBindingFormValues = editingBinding
    ? {
        user_id: editingBinding.user_id,
        price_book_id: editingBinding.price_book_id,
        note: editingBinding.note,
      }
    : {
        user_id: 0,
        price_book_id:
          bindingBooks.find((book) => !book.is_default)?.id ??
          bindingBooks[0]?.id ??
          0,
        note: '',
      }

  const overrideDefaults: UserPriceOverrideFormValues = editingOverride
    ? {
        user_id: editingOverride.user_id,
        group_name: editingOverride.group_name ?? '',
        model_name: editingOverride.model_name,
        official_discount: editingOverride.official_discount,
        source: editingOverride.source,
        expires_at_input: toLocalDateTimeInput(editingOverride.expires_at),
        note: editingOverride.note,
      }
    : {
        user_id: 0,
        group_name: '',
        model_name: '',
        official_discount: 0.8,
        source: 'manual',
        expires_at_input: '',
        note: '',
      }

  const formatDateTime = (unixSeconds: number) => {
    if (!unixSeconds || unixSeconds <= 0) return '—'
    return new Intl.DateTimeFormat(locale, {
      dateStyle: 'medium',
      timeStyle: 'short',
    }).format(new Date(unixSeconds * 1000))
  }

  const renderPrimaryAction = () => {
    if (activeTab === 'books' && canWriteBooks) {
      return (
        <Button
          type='button'
          size='sm'
          onClick={() => {
            setEditingBook(null)
            setCloningBook(null)
            setBookDialogOpen(true)
          }}
        >
          <Plus className='mr-1.5 size-4' />
          {t('Create price book')}
        </Button>
      )
    }
    if (
      activeTab === 'bindings' &&
      canWriteUserPricing &&
      bindingBooks.length > 0
    ) {
      return (
        <Button
          type='button'
          size='sm'
          onClick={() => {
            setEditingBinding(null)
            setBindingDialogOpen(true)
          }}
        >
          <Plus className='mr-1.5 size-4' />
          {t('Bind User to Price Book')}
        </Button>
      )
    }
    if (activeTab === 'overrides' && canWriteUserPricing) {
      return (
        <Button
          type='button'
          size='sm'
          onClick={() => {
            setEditingOverride(null)
            setOverrideDialogOpen(true)
          }}
        >
          <Plus className='mr-1.5 size-4' />
          {t('Add user price override')}
        </Button>
      )
    }
    return null
  }

  const renderOverrideExpiryCell = (ov: MoziaUserPriceOverride) => {
    if (!ov.expires_at || ov.expires_at <= 0) {
      return (
        <span className='text-muted-foreground text-xs'>
          {t('Never expires')}
        </span>
      )
    }
    const status = getOverrideExpiryStatus(ov.expires_at)
    return (
      <div className='flex flex-wrap items-center gap-1.5'>
        <span className='text-xs'>{formatDateTime(ov.expires_at)}</span>
        {status === 'expiring_soon' ? (
          <Badge variant='outline' className='text-[11px] text-amber-600'>
            {t('Expiring soon')}
          </Badge>
        ) : null}
      </div>
    )
  }

  const renderBindingsBody = () => {
    if (bindingsQuery.isLoading) {
      return (
        <div className='flex justify-center py-8'>
          <Spinner className='size-6' />
        </div>
      )
    }
    if (filteredBindings.length === 0) {
      const hasFilter = Boolean(bindingSearch) || bindingBookFilter !== 'all'
      return (
        <EmptyState
          icon={Users}
          className='min-h-[220px]'
          bordered
          title={
            hasFilter
              ? t('No matching customer bindings')
              : t('No custom user price book bindings configured.')
          }
          description={
            hasFilter
              ? t('Try clearing the search query or book filter.')
              : t(
                  'All direct users currently use the platform default price book.'
                )
          }
          action={
            canWriteUserPricing && bindingBooks.length > 0 ? (
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => {
                  setEditingBinding(null)
                  setBindingDialogOpen(true)
                }}
              >
                <Plus className='mr-1.5 size-3.5' />
                {t('Bind User to Price Book')}
              </Button>
            ) : undefined
          }
        />
      )
    }
    return (
      <div
        role='region'
        aria-label={t('KA Customer Price Book Bindings')}
        className='overflow-x-auto rounded-lg border'
      >
        <Table>
          <TableHeader>
            <TableRow className='bg-muted/40 hover:bg-muted/40'>
              <TableHead>{t('Customer')}</TableHead>
              <TableHead>{t('Price Book')}</TableHead>
              <TableHead>{t('Note')}</TableHead>
              <TableHead>{t('Updated At')}</TableHead>
              <TableHead className='text-right'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {filteredBindings.map((b) => (
              <TableRow key={b.id}>
                <TableCell>
                  <div className='flex items-center gap-2'>
                    <span className='font-medium'>{b.username || '—'}</span>
                    <Badge variant='secondary' className='font-mono text-xs'>
                      #{b.user_id}
                    </Badge>
                  </div>
                </TableCell>
                <TableCell>
                  {canReadBooks ? (
                    <button
                      type='button'
                      className='hover:text-primary inline-flex items-center gap-1.5 text-left transition-colors'
                      onClick={() => {
                        setSelectedBookId(b.price_book_id)
                        setActiveTab('books')
                      }}
                    >
                      <Tag className='size-3.5 shrink-0' />
                      <span className='font-medium underline-offset-4 hover:underline'>
                        {b.price_book_name}
                      </span>
                      <code className='text-muted-foreground font-mono text-xs'>
                        ({b.price_book_code})
                      </code>
                    </button>
                  ) : (
                    <span>
                      {b.price_book_name} ({b.price_book_code})
                    </span>
                  )}
                </TableCell>
                <TableCell className='text-muted-foreground max-w-[240px] truncate text-xs'>
                  {b.note || '—'}
                </TableCell>
                <TableCell className='text-muted-foreground text-xs'>
                  {formatDateTime(b.updated_at)}
                </TableCell>
                <TableCell className='text-right'>
                  {canWriteUserPricing ? (
                    <div className='flex justify-end gap-1.5'>
                      <Button
                        type='button'
                        variant='outline'
                        size='xs'
                        onClick={() => {
                          setEditingBinding(b)
                          setBindingDialogOpen(true)
                        }}
                      >
                        <Pencil className='mr-1 size-3' />
                        {t('Edit')}
                      </Button>
                      <Button
                        type='button'
                        variant='ghost'
                        size='xs'
                        className='text-destructive hover:text-destructive'
                        onClick={() => setDeletingBinding(b)}
                      >
                        <Trash2 className='mr-1 size-3' />
                        {t('Unbind')}
                      </Button>
                    </div>
                  ) : null}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    )
  }

  const renderOverridesBody = () => {
    if (overridesQuery.isLoading) {
      return (
        <div className='flex justify-center py-8'>
          <Spinner className='size-6' />
        </div>
      )
    }
    if (filteredOverrides.length === 0) {
      const hasFilter =
        Boolean(overrideSearch) ||
        overrideSourceFilter !== 'all' ||
        overrideExpiryFilter !== 'all'
      return (
        <EmptyState
          icon={Sparkles}
          className='min-h-[220px]'
          bordered
          title={
            hasFilter
              ? t('No matching user price overrides')
              : t('No active user price overrides.')
          }
          description={
            hasFilter
              ? t('Try clearing the search query or expiry filter.')
              : t(
                  'Create a per-user model discount override for promotional trials or scenario packs.'
                )
          }
          action={
            canWriteUserPricing ? (
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => {
                  setEditingOverride(null)
                  setOverrideDialogOpen(true)
                }}
              >
                <Plus className='mr-1.5 size-3.5' />
                {t('Add user price override')}
              </Button>
            ) : undefined
          }
        />
      )
    }
    return (
      <div
        role='region'
        aria-label={t('User Promotional & Scenario Pack Overrides')}
        className='overflow-x-auto rounded-lg border'
      >
        <Table>
          <TableHeader>
            <TableRow className='bg-muted/40 hover:bg-muted/40'>
              <TableHead>{t('Customer')}</TableHead>
              <TableHead>{t('Group')}</TableHead>
              <TableHead>{t('Model')}</TableHead>
              <TableHead>{t('Official Discount')}</TableHead>
              <TableHead>{t('Source')}</TableHead>
              <TableHead>{t('Expires At')}</TableHead>
              <TableHead>{t('Note')}</TableHead>
              <TableHead className='text-right'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {filteredOverrides.map((ov) => {
              const savings = formatOfficialDiscountSavingsPercentage(
                ov.official_discount
              )
              return (
                <TableRow key={ov.id}>
                  <TableCell>
                    <div className='flex items-center gap-2'>
                      <span className='font-medium'>{ov.username || '—'}</span>
                      <Badge variant='secondary' className='font-mono text-xs'>
                        #{ov.user_id}
                      </Badge>
                    </div>
                  </TableCell>
                  <TableCell>
                    {ov.group_name ? (
                      <GroupBadge group={ov.group_name} size='sm' />
                    ) : (
                      <Badge
                        variant='outline'
                        className='text-muted-foreground text-[11px] font-normal'
                      >
                        {t('All groups')}
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell className='font-mono text-xs font-medium'>
                    {ov.model_name === PRICE_BOOK_WILDCARD_MODEL ? (
                      <div className='flex items-center gap-1.5 font-sans'>
                        <Badge
                          variant='secondary'
                          className='font-mono text-xs'
                        >
                          *
                        </Badge>
                        <span>{t('All models in scope')}</span>
                      </div>
                    ) : (
                      ov.model_name
                    )}
                  </TableCell>
                  <TableCell>
                    <div className='flex flex-wrap items-center gap-1.5'>
                      <span className='font-mono text-xs font-semibold'>
                        {formatOfficialDiscountPercentage(ov.official_discount)}
                      </span>
                      <span className='text-muted-foreground font-mono text-xs'>
                        ({ov.official_discount}x)
                      </span>
                      {savings ? (
                        <Badge variant='secondary' className='text-[11px]'>
                          -{savings}
                        </Badge>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell>
                    <Badge variant='outline' className='font-mono text-xs'>
                      {ov.source || 'manual'}
                    </Badge>
                  </TableCell>
                  <TableCell>{renderOverrideExpiryCell(ov)}</TableCell>
                  <TableCell className='text-muted-foreground max-w-[180px] truncate text-xs'>
                    {ov.note || '—'}
                  </TableCell>
                  <TableCell className='text-right'>
                    {canWriteUserPricing ? (
                      <div className='flex justify-end gap-1.5'>
                        <Button
                          type='button'
                          variant='outline'
                          size='xs'
                          onClick={() => {
                            setEditingOverride(ov)
                            setOverrideDialogOpen(true)
                          }}
                        >
                          <Pencil className='mr-1 size-3' />
                          {t('Edit')}
                        </Button>
                        <Button
                          type='button'
                          variant='ghost'
                          size='xs'
                          className='text-destructive hover:text-destructive'
                          onClick={() => setDeletingOverride(ov)}
                        >
                          <Trash2 className='mr-1 size-3' />
                          {t('Delete')}
                        </Button>
                      </div>
                    ) : null}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
    )
  }

  return (
    <div className='flex flex-col gap-4'>
      <SettingsPageTitleStatusPortal>
        <Badge variant='outline' className='font-normal'>
          {t('1.0x Official Price Anchor')}
        </Badge>
      </SettingsPageTitleStatusPortal>

      <SettingsPageActionsPortal>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={isRefreshing}
          onClick={refreshWorkspace}
        >
          {isRefreshing ? (
            <Spinner className='mr-1.5 size-3.5' />
          ) : (
            <RefreshCw className='mr-1.5 size-3.5' />
          )}
          {t('Refresh')}
        </Button>
        {renderPrimaryAction()}
      </SettingsPageActionsPortal>

      <p className='text-muted-foreground text-sm'>
        {t('The group multiplier applies after the lower price is selected.')}
      </p>

      <Tabs
        value={activeTab}
        onValueChange={(next) => setActiveTab(next as PriceWorkspaceTab)}
      >
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <TabsList className='max-w-full overflow-x-auto'>
            {canReadBooks ? (
              <TabsTrigger value='books' className='px-3'>
                <BookOpen className='size-3.5' />
                <span>{t('Price Books & Model Rules')}</span>
                <Badge variant='secondary' className='ml-1 px-1.5 text-[11px]'>
                  {books.length}
                </Badge>
              </TabsTrigger>
            ) : null}
            {canReadUserPricing ? (
              <TabsTrigger value='bindings' className='px-3'>
                <Users className='size-3.5' />
                <span>{t('KA Customer Bindings')}</span>
                <Badge variant='secondary' className='ml-1 px-1.5 text-[11px]'>
                  {bindings.length}
                </Badge>
              </TabsTrigger>
            ) : null}
            {canReadUserPricing ? (
              <TabsTrigger value='overrides' className='px-3'>
                <Sparkles className='size-3.5' />
                <span>{t('User Promotional Overrides')}</span>
                <Badge variant='secondary' className='ml-1 px-1.5 text-[11px]'>
                  {overrides.length}
                </Badge>
              </TabsTrigger>
            ) : null}
          </TabsList>

          <p className='text-muted-foreground hidden text-xs xl:block'>
            {t(
              'Settlement takes MIN(customer price book, active user override) against 1.0x official pricing and never compounds.'
            )}
          </p>
        </div>

        {canReadBooks ? (
          <TabsContent value='books' className='mt-2'>
            {booksQuery.isLoading ? (
              <div className='flex min-h-48 items-center justify-center'>
                <Spinner className='size-6' />
              </div>
            ) : (
              <div className='flex flex-col gap-4 lg:flex-row lg:items-start'>
                <Card className='w-full shrink-0 lg:w-72 xl:w-80'>
                  <CardHeader className='gap-2.5 border-b pb-3'>
                    <div className='flex items-center justify-between'>
                      <CardTitle className='text-sm font-semibold'>
                        {t('Price Books')} ({books.length})
                      </CardTitle>
                      {canWriteBooks ? (
                        <Button
                          type='button'
                          size='xs'
                          variant='outline'
                          onClick={() => {
                            setEditingBook(null)
                            setCloningBook(null)
                            setBookDialogOpen(true)
                          }}
                        >
                          <Plus className='mr-1 size-3' />
                          {t('New')}
                        </Button>
                      ) : null}
                    </div>
                    {books.length > 3 ? (
                      <div className='relative'>
                        <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2' />
                        <Input
                          type='search'
                          value={bookRailSearch}
                          autoCorrect='off'
                          autoCapitalize='none'
                          spellCheck={false}
                          className='h-7 pl-7 text-xs'
                          placeholder={t('Filter price books...')}
                          aria-label={t('Filter price books...')}
                          onChange={(e) => setBookRailSearch(e.target.value)}
                        />
                      </div>
                    ) : null}
                  </CardHeader>
                  <CardContent className='max-h-[65vh] space-y-2 overflow-y-auto p-2.5'>
                    {filteredRailBooks.map((book) => {
                      const isSelected = selectedBook?.id === book.id
                      const pct = formatOfficialDiscountPercentage(
                        book.default_official_discount
                      )
                      return (
                        <button
                          key={book.id}
                          type='button'
                          onClick={() => setSelectedBookId(book.id)}
                          className={`w-full rounded-lg border p-3 text-left transition-colors ${
                            isSelected
                              ? 'border-primary bg-primary/5 ring-primary/20 ring-1'
                              : 'hover:bg-muted/50'
                          }`}
                        >
                          <div className='flex items-start justify-between gap-2'>
                            <div className='min-w-0'>
                              <div className='flex items-center gap-1.5'>
                                <span className='truncate text-sm font-semibold'>
                                  {book.name}
                                </span>
                                {book.is_default ? (
                                  <Badge
                                    variant='secondary'
                                    className='shrink-0 text-[10px]'
                                  >
                                    {t('Default')}
                                  </Badge>
                                ) : null}
                              </div>
                              <code className='text-muted-foreground block truncate font-mono text-[11px]'>
                                {book.code}
                              </code>
                            </div>
                            <Badge
                              variant={book.enabled ? 'default' : 'outline'}
                              className='shrink-0 font-mono text-xs'
                            >
                              {pct}
                            </Badge>
                          </div>

                          <div className='text-muted-foreground mt-2 flex items-center justify-between text-[11px]'>
                            <span>
                              {t('{{count}} model rules', {
                                count: book.items.length,
                              })}
                            </span>
                            <span>
                              {book.is_default
                                ? t('Default fallback')
                                : t('{{count}} bound', {
                                    count: book.bound_users,
                                  })}
                            </span>
                          </div>
                        </button>
                      )
                    })}
                  </CardContent>
                </Card>

                {selectedBook ? (
                  <PriceBookCatalogPanel
                    book={selectedBook}
                    canWriteBooks={canWriteBooks}
                    canViewBindings={canReadUserPricing}
                    catalogModels={catalogModels}
                    officialPricingMap={officialPricingMap}
                    onEditBook={(book) => {
                      setCloningBook(null)
                      setEditingBook(book)
                      setBookDialogOpen(true)
                    }}
                    onCloneBook={(book) => {
                      setEditingBook(null)
                      setCloningBook(book)
                      setBookDialogOpen(true)
                    }}
                    onDeleteBook={(book) => setDeletingBook(book)}
                    onAddRule={(modelName) => {
                      setEditingItem(null)
                      setPrefillItemModel(modelName ?? '')
                      setItemDialogOpen(true)
                    }}
                    onEditRule={(rule) => {
                      setEditingItem(rule)
                      setPrefillItemModel('')
                      setItemDialogOpen(true)
                    }}
                    onDeleteRule={(rule) => setDeletingItem(rule)}
                    onJumpToBindings={(priceBookId) => {
                      setBindingBookFilter(String(priceBookId))
                      setActiveTab('bindings')
                    }}
                  />
                ) : (
                  <EmptyState
                    icon={BookOpen}
                    className='flex-1'
                    bordered
                    title={t('No price books available')}
                    description={t(
                      'Create a price book to configure official discount schedules.'
                    )}
                  />
                )}
              </div>
            )}
          </TabsContent>
        ) : null}

        {canReadUserPricing ? (
          <TabsContent value='bindings' className='mt-2'>
            <Card>
              <CardHeader className='gap-3 border-b pb-4'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div>
                    <CardTitle className='text-base font-semibold'>
                      {t('KA Customer Price Book Bindings')}
                    </CardTitle>
                    <p className='text-muted-foreground mt-0.5 text-xs'>
                      {t(
                        'Bind direct enterprise users to dedicated price books. Removing a binding returns the user to the platform default price book.'
                      )}
                    </p>
                  </div>
                  {canWriteUserPricing && bindingBooks.length > 0 ? (
                    <Button
                      type='button'
                      size='sm'
                      onClick={() => {
                        setEditingBinding(null)
                        setBindingDialogOpen(true)
                      }}
                    >
                      <Plus className='mr-1.5 size-3.5' />
                      {t('Bind User to Price Book')}
                    </Button>
                  ) : null}
                </div>

                <div
                  role='search'
                  className='flex flex-col gap-2.5 sm:flex-row sm:items-center'
                >
                  <div className='relative flex-1'>
                    <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
                    <Input
                      type='search'
                      value={bindingSearch}
                      autoCorrect='off'
                      autoCapitalize='none'
                      spellCheck={false}
                      className='h-8 pl-8 text-xs'
                      placeholder={t(
                        'Search by username, User ID, price book, or note...'
                      )}
                      aria-label={t(
                        'Search by username, User ID, price book, or note...'
                      )}
                      onChange={(e) => setBindingSearch(e.target.value)}
                    />
                  </div>
                  {bindingBooks.length > 0 ? (
                    <Select<string>
                      value={bindingBookFilter}
                      onValueChange={(val) => {
                        if (val) setBindingBookFilter(val)
                      }}
                    >
                      <SelectTrigger className='h-8 w-full text-xs sm:w-56'>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectGroup>
                          <SelectItem value='all'>
                            {t('All Price Books')}
                          </SelectItem>
                          {bindingBooks.map((book) => (
                            <SelectItem key={book.id} value={String(book.id)}>
                              {book.name} ({book.code})
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  ) : null}
                </div>
              </CardHeader>

              <CardContent className='pt-4'>{renderBindingsBody()}</CardContent>
            </Card>
          </TabsContent>
        ) : null}

        {canReadUserPricing ? (
          <TabsContent value='overrides' className='mt-2'>
            <Card>
              <CardHeader className='gap-3 border-b pb-4'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div>
                    <CardTitle className='text-base font-semibold'>
                      {t('User Promotional & Scenario Pack Overrides')}
                    </CardTitle>
                    <p className='text-muted-foreground mt-0.5 text-xs'>
                      {t(
                        'Per-user, per-model official discount entitlements with optional expiration. Billing takes MIN(price book, active override) and never compounds.'
                      )}
                    </p>
                  </div>
                  {canWriteUserPricing ? (
                    <Button
                      type='button'
                      size='sm'
                      onClick={() => {
                        setEditingOverride(null)
                        setOverrideDialogOpen(true)
                      }}
                    >
                      <Plus className='mr-1.5 size-3.5' />
                      {t('Add user price override')}
                    </Button>
                  ) : null}
                </div>

                <div
                  role='search'
                  className='flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between'
                >
                  <div className='relative flex-1 lg:max-w-sm'>
                    <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
                    <Input
                      type='search'
                      value={overrideSearch}
                      autoCorrect='off'
                      autoCapitalize='none'
                      spellCheck={false}
                      className='h-8 pl-8 text-xs'
                      placeholder={t(
                        'Search by user, model, source, or note...'
                      )}
                      aria-label={t(
                        'Search by user, model, source, or note...'
                      )}
                      onChange={(e) => setOverrideSearch(e.target.value)}
                    />
                  </div>

                  <div className='flex flex-wrap items-center gap-2'>
                    <div className='flex flex-wrap items-center gap-1'>
                      {(
                        [
                          { value: 'all', label: t('All') },
                          { value: 'permanent', label: t('Never expires') },
                          {
                            value: 'expiring_soon',
                            label: t('Expiring in 7d'),
                          },
                          { value: 'active', label: t('Time-limited') },
                        ] as const
                      ).map((chip) => (
                        <Button
                          key={chip.value}
                          type='button'
                          size='xs'
                          variant={
                            overrideExpiryFilter === chip.value
                              ? 'secondary'
                              : 'ghost'
                          }
                          onClick={() => setOverrideExpiryFilter(chip.value)}
                        >
                          {chip.label}
                        </Button>
                      ))}
                    </div>

                    {overrideSources.length > 1 ? (
                      <Select<string>
                        value={overrideSourceFilter}
                        onValueChange={(val) => {
                          if (val) setOverrideSourceFilter(val)
                        }}
                      >
                        <SelectTrigger className='h-8 w-40 text-xs'>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value='all'>
                              {t('All Sources')}
                            </SelectItem>
                            {overrideSources.map((src) => (
                              <SelectItem key={src} value={src}>
                                {src}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    ) : null}
                  </div>
                </div>
              </CardHeader>

              <CardContent className='pt-4'>
                {renderOverridesBody()}
              </CardContent>
            </Card>
          </TabsContent>
        ) : null}
      </Tabs>

      <PriceBookDialog
        open={bookDialogOpen}
        editing={editingBook !== null && cloningBook === null}
        cloningFromName={cloningBook?.name}
        isDefaultBook={Boolean(editingBook?.is_default) && cloningBook === null}
        pending={saveBookMutation.isPending}
        defaultValues={bookDefaults}
        onOpenChange={(open) => {
          setBookDialogOpen(open)
          if (!open) {
            setEditingBook(null)
            setCloningBook(null)
          }
        }}
        onSubmit={async (values) => {
          await saveBookMutation.mutateAsync(values)
        }}
      />

      <PriceBookItemDialog
        open={itemDialogOpen}
        editing={editingItem !== null}
        pending={saveItemMutation.isPending}
        bookName={selectedBook?.name}
        groups={availableGroups}
        models={catalogModels}
        officialPricingMap={officialPricingMap}
        defaultValues={itemDefaults}
        onOpenChange={(open) => {
          setItemDialogOpen(open)
          if (!open) setPrefillItemModel('')
        }}
        onSubmit={async (values) => {
          await saveItemMutation.mutateAsync(values)
        }}
      />

      <UserPriceBookBindingDialog
        open={bindingDialogOpen}
        editing={editingBinding !== null}
        initialUsername={editingBinding?.username}
        pending={saveBindingMutation.isPending}
        books={bindingBooks}
        defaultValues={bindingDefaults}
        onOpenChange={(open) => {
          setBindingDialogOpen(open)
          if (!open) setEditingBinding(null)
        }}
        onSubmit={async (values) => {
          await saveBindingMutation.mutateAsync(values)
        }}
      />

      <UserPriceOverrideDialog
        open={overrideDialogOpen}
        editing={editingOverride !== null}
        initialUsername={editingOverride?.username}
        pending={saveOverrideMutation.isPending}
        groups={availableGroups}
        models={catalogModels}
        officialPricingMap={officialPricingMap}
        defaultValues={overrideDefaults}
        onOpenChange={(open) => {
          setOverrideDialogOpen(open)
          if (!open) setEditingOverride(null)
        }}
        onSubmit={async (values) => {
          await saveOverrideMutation.mutateAsync(values)
        }}
      />

      <ConfirmDialog
        open={deletingBook !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingBook(null)
        }}
        destructive
        isLoading={deleteBookMutation.isPending}
        title={t('Delete price book')}
        desc={t(
          'Deleting this price book removes all its model rules and returns bound users to the platform default price book.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingBook) deleteBookMutation.mutate(deletingBook.id)
        }}
      />

      <ConfirmDialog
        open={deletingItem !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingItem(null)
        }}
        destructive
        isLoading={deleteItemMutation.isPending}
        title={t('Reset model price rule')}
        desc={t(
          'This model will fall back to the price book default official discount.'
        )}
        confirmText={t('Reset')}
        handleConfirm={() => {
          if (deletingItem) deleteItemMutation.mutate(deletingItem)
        }}
      />

      <ConfirmDialog
        open={deletingBinding !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingBinding(null)
        }}
        destructive
        isLoading={deleteBindingMutation.isPending}
        title={t('Remove user price book binding')}
        desc={t(
          'This user will immediately revert to the platform default price book.'
        )}
        confirmText={t('Unbind')}
        handleConfirm={() => {
          if (deletingBinding) {
            deleteBindingMutation.mutate(deletingBinding.user_id)
          }
        }}
      />

      <ConfirmDialog
        open={deletingOverride !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingOverride(null)
        }}
        destructive
        isLoading={deleteOverrideMutation.isPending}
        title={t('Delete user price override')}
        desc={t('Remove this user model price override immediately?')}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingOverride) deleteOverrideMutation.mutate(deletingOverride)
        }}
      />
    </div>
  )
}

export function MoziaPriceBooksPage() {
  const { t } = useTranslation()
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const [titleStatusContainer, setTitleStatusContainer] =
    useState<HTMLSpanElement | null>(null)

  return (
    <SettingsPageProvider
      actionsContainer={actionsContainer}
      titleStatusContainer={titleStatusContainer}
    >
      <SectionPageLayout>
        <SectionPageLayout.Title>
          <span className='inline-flex max-w-full min-w-0 items-center gap-2 align-middle'>
            <span className='truncate'>{t('Price Books & Discounts')}</span>
            <span
              ref={setTitleStatusContainer}
              className='inline-flex min-w-0 shrink-0 items-center'
            />
          </span>
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div
            ref={setActionsContainer}
            className='flex flex-wrap items-center justify-end gap-2'
          />
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <MoziaPriceBooksSection />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    </SettingsPageProvider>
  )
}
