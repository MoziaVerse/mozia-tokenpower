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
import { useQuery } from '@tanstack/react-query'
import { Search, UserCheck, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'

import { searchMoziaUsers } from '../api'
import type { MoziaUserSearchItem } from '../types'

type MoziaUserPickerProps = {
  id?: string
  userId: number
  initialUsername?: string
  disabled?: boolean
  onChange: (userId: number, username?: string) => void
}

export function MoziaUserPicker(props: MoziaUserPickerProps) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [debouncedQuery, setDebouncedQuery] = useState('')
  const [selection, setSelection] = useState<{ id: number; label: string }>()
  const selectedLabel =
    selection?.id === props.userId ? selection.label : props.initialUsername

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(query.trim())
    }, 220)
    return () => window.clearTimeout(timer)
  }, [query])

  const searchQuery = useQuery({
    queryKey: ['mozia', 'user-search', debouncedQuery],
    queryFn: () => searchMoziaUsers(debouncedQuery),
    enabled: !props.disabled && props.userId <= 0 && debouncedQuery.length > 0,
    staleTime: 30_000,
  })

  const trimmedQuery = query.trim()
  const parsedNumericId = /^\d+$/.test(trimmedQuery)
    ? Number.parseInt(trimmedQuery, 10)
    : 0
  const results =
    debouncedQuery === trimmedQuery && !searchQuery.isError
      ? (searchQuery.data ?? [])
      : []

  const selectUser = (item: MoziaUserSearchItem) => {
    const display =
      item.display_name && item.display_name !== item.username
        ? `${item.username} (${item.display_name})`
        : item.username
    setSelection({ id: item.id, label: display })
    setQuery('')
    props.onChange(item.id, item.username)
  }

  const applyNumericId = (id: number) => {
    if (!Number.isSafeInteger(id) || id <= 0) return
    const matched = results.find((item) => item.id === id)
    if (matched) {
      selectUser(matched)
      return
    }
    setSelection(undefined)
    setQuery('')
    props.onChange(id)
  }

  if (props.userId > 0) {
    return (
      <div className='bg-muted/30 flex items-center justify-between gap-2 rounded-md border px-3 py-2'>
        <div className='flex min-w-0 items-center gap-2'>
          <UserCheck className='text-primary size-4 shrink-0' />
          <span className='truncate text-sm font-medium'>
            {selectedLabel || t('User #{{id}}', { id: props.userId })}
          </span>
          <Badge variant='secondary' className='shrink-0 font-mono text-xs'>
            #{props.userId}
          </Badge>
        </div>
        {!props.disabled ? (
          <Button
            type='button'
            variant='ghost'
            size='xs'
            onClick={() => {
              setSelection(undefined)
              setQuery(String(props.userId))
              props.onChange(0)
            }}
          >
            <X className='mr-1 size-3.5' />
            {t('Change')}
          </Button>
        ) : null}
      </div>
    )
  }

  return (
    <div className='space-y-2'>
      <div className='relative'>
        <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
        <Input
          id={props.id}
          type='text'
          value={query}
          disabled={props.disabled}
          autoCorrect='off'
          autoCapitalize='none'
          spellCheck={false}
          className='pl-8'
          placeholder={t(
            'Search username, display name, or enter numeric User ID...'
          )}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (
              event.key === 'Enter' &&
              !event.nativeEvent.isComposing &&
              parsedNumericId > 0
            ) {
              event.preventDefault()
              applyNumericId(parsedNumericId)
            }
          }}
        />
        {searchQuery.isFetching ? (
          <Spinner className='absolute top-1/2 right-2.5 size-4 -translate-y-1/2' />
        ) : null}
      </div>

      {trimmedQuery.length > 0 ? (
        <div className='bg-popover max-h-48 overflow-y-auto rounded-md border p-1 shadow-xs'>
          {results.map((item) => (
            <button
              key={item.id}
              type='button'
              className='hover:bg-accent hover:text-accent-foreground flex w-full items-center justify-between gap-2 rounded-sm px-2.5 py-1.5 text-left text-sm transition-colors'
              onClick={() => selectUser(item)}
            >
              <div className='min-w-0 flex-1'>
                <div className='flex items-center gap-1.5'>
                  <span className='truncate font-medium'>{item.username}</span>
                  {item.display_name && item.display_name !== item.username ? (
                    <span className='text-muted-foreground truncate text-xs'>
                      ({item.display_name})
                    </span>
                  ) : null}
                </div>
                {item.email ? (
                  <p className='text-muted-foreground truncate text-xs'>
                    {item.email}
                  </p>
                ) : null}
              </div>
              <div className='flex shrink-0 items-center gap-1.5'>
                {item.group ? (
                  <Badge variant='outline' className='text-xs'>
                    {item.group}
                  </Badge>
                ) : null}
                <Badge variant='secondary' className='font-mono text-xs'>
                  #{item.id}
                </Badge>
              </div>
            </button>
          ))}

          {Number.isSafeInteger(parsedNumericId) &&
          parsedNumericId > 0 &&
          !results.some((item) => item.id === parsedNumericId) ? (
            <button
              type='button'
              className='hover:bg-accent hover:text-accent-foreground flex w-full items-center justify-between rounded-sm px-2.5 py-1.5 text-left text-sm'
              onClick={() => applyNumericId(parsedNumericId)}
            >
              <span>
                {t('Use numeric User ID #{{id}}', { id: parsedNumericId })}
              </span>
              <Badge variant='secondary' className='font-mono text-xs'>
                #{parsedNumericId}
              </Badge>
            </button>
          ) : null}

          {searchQuery.isError && debouncedQuery === trimmedQuery ? (
            <p role='alert' className='text-destructive px-2.5 py-2 text-xs'>
              {t('Failed to load users')}
            </p>
          ) : null}
          {searchQuery.isSuccess &&
          debouncedQuery === trimmedQuery &&
          !searchQuery.isFetching &&
          results.length === 0 &&
          parsedNumericId <= 0 ? (
            <p className='text-muted-foreground px-2.5 py-2 text-xs'>
              {t(
                'No matching users found. You can also enter a numeric User ID.'
              )}
            </p>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}
