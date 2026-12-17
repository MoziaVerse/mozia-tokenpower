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
import { QueryClientProvider, type QueryClient } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/http-client'
import { createAppQueryClient } from '@/lib/query-client'
import { useAuthStore } from '@/stores/auth-store'

import { getMoziaPublicModelCatalog, searchMoziaUsers } from '../api'
import { MoziaUserPicker } from '../components/mozia-user-picker'
import { MoziaPriceBooksPage } from '../price-books-section'
import type { MoziaPriceBook } from '../types'

const originalAdapter = api.defaults.adapter

it('allows user pricing managers to bind a book without reading its rates', async () => {
  useAuthStore.getState().auth.setUser({
    id: 9,
    username: 'binder',
    role: 10,
    permissions: {
      admin_permissions: { user_ratio: { read: true, write: true } },
    },
  })
  const paths: string[] = []
  api.defaults.adapter = (config) => {
    paths.push(config.url ?? '')
    const options =
      config.url === '/api/mozia/price-books/bindings' &&
      config.params?.view === 'options'
    return jsonResponse(config, {
      success: true,
      data: options
        ? [{ id: 2, code: 'ka', name: 'KA', is_default: false }]
        : [],
    })
  }
  client = createAppQueryClient()
  render(
    <QueryClientProvider client={client}>
      <MoziaPriceBooksPage />
    </QueryClientProvider>
  )
  const actions = await screen.findAllByRole('button', {
    name: 'Bind User to Price Book',
  })
  const [bind] = actions
  if (!bind) throw new Error('Missing binding action')
  await userEvent.setup().click(bind)
  expect(await screen.findByRole('dialog')).toBeInTheDocument()
  expect(paths).not.toContain('/api/mozia/price-books/')
  expect(paths).not.toContain('/api/mozia/model-pricing/')
})

it('commits a numeric user ID only when the operator confirms it', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  api.defaults.adapter = (config) =>
    jsonResponse(config, { success: true, data: { items: [] } })
  client = createAppQueryClient()
  render(
    <QueryClientProvider client={client}>
      <MoziaUserPicker userId={0} onChange={onChange} />
    </QueryClientProvider>
  )
  const input = screen.getByRole('textbox')
  await user.type(input, '396')
  expect(onChange).not.toHaveBeenCalled()
  await user.keyboard('{Enter}')
  expect(onChange).toHaveBeenCalledExactlyOnceWith(396)
})

it('keeps denied searches distinct from empty catalogs and users', async () => {
  api.defaults.adapter = (config) =>
    jsonResponse(config, { success: false, message: 'Search denied' })
  await expect(searchMoziaUsers('abc')).rejects.toThrow('Search denied')
  await expect(getMoziaPublicModelCatalog()).rejects.toThrow('Search denied')
})
let client: QueryClient | undefined

function jsonResponse(
  config: InternalAxiosRequestConfig,
  data: unknown,
  status = 200
) {
  return Promise.resolve({
    data,
    status,
    statusText: 'OK',
    headers: {},
    config,
  })
}

afterEach(() => {
  client?.clear()
  api.defaults.adapter = originalAdapter
  useAuthStore.getState().auth.setUser(null)
  localStorage.clear()
  vi.restoreAllMocks()
})

describe('MoziaPriceBooksPage', () => {
  it('supports catalog rule creation with discount presets and searchable user binding', async () => {
    const user = userEvent.setup()
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'matrix_admin', role: 100 })

    const booksState: MoziaPriceBook[] = [
      {
        id: 1,
        code: 'platform_default',
        name: 'Platform Default',
        kind: 'platform_direct',
        reseller_id: 0,
        is_default: true,
        default_official_discount: 1,
        description: 'Default direct pricing',
        enabled: true,
        created_at: 1700000000,
        updated_at: 1700000000,
        items: [
          {
            id: 1,
            price_book_id: 1,
            group_name: 'AWS Bedrock',
            model_name: '*',
            mode: 'official_discount',
            official_discount: 0.64,
            currency: '',
            custom_expr: '',
            note: 'AWS group rate',
            created_at: 1700000000,
            updated_at: 1700000000,
          },
        ],
        bound_users: 0,
      },
      {
        id: 2,
        code: 'ka_vip',
        name: 'KA VIP',
        kind: 'platform_direct',
        reseller_id: 0,
        is_default: false,
        default_official_discount: 0.85,
        description: 'Enterprise tier',
        enabled: true,
        created_at: 1700000000,
        updated_at: 1700000000,
        items: [],
        bound_users: 0,
      },
    ]

    const savedRulePayloads: unknown[] = []
    const savedBindingPayloads: unknown[] = []

    const adapter: AxiosAdapter = async (config) => {
      const url = config.url ?? ''
      if (config.method === 'get' && url === '/api/mozia/price-books/') {
        return jsonResponse(config, { success: true, data: booksState })
      }
      if (config.method === 'get' && url === '/api/mozia/model-pricing/') {
        return jsonResponse(config, {
          success: true,
          data: [
            {
              key: 'billing_setting.official_pricing',
              value: JSON.stringify({
                'deepseek/deepseek-v3': {
                  currency: 'CNY',
                  billing_expr: 'tier("base", p * 2 + c * 8)',
                },
              }),
            },
            { key: 'billing_setting.official_usd_rate', value: '7.3' },
          ],
        })
      }
      if (config.method === 'get' && url === '/api/group/') {
        return jsonResponse(config, {
          success: true,
          data: ['default', 'Claude优质', 'AWS Bedrock'],
        })
      }
      if (config.method === 'get' && url === '/api/pricing') {
        return jsonResponse(config, {
          success: true,
          data: [
            {
              id: 1,
              model_name: 'deepseek/deepseek-v3',
              vendor_name: 'DeepSeek',
              quota_type: 0,
              model_ratio: 1,
              completion_ratio: 1,
              enable_groups: ['default'],
            },
          ],
        })
      }
      if (
        config.method === 'get' &&
        url === '/api/mozia/price-books/bindings'
      ) {
        return jsonResponse(config, { success: true, data: [] })
      }
      if (
        config.method === 'get' &&
        url === '/api/mozia/user-price-overrides/'
      ) {
        return jsonResponse(config, { success: true, data: [] })
      }
      if (config.method === 'put' && url === '/api/mozia/price-books/1/items') {
        const body = JSON.parse(String(config.data))
        savedRulePayloads.push(body)
        return jsonResponse(config, {
          success: true,
          data: {
            id: 99,
            price_book_id: 1,
            ...body,
            created_at: 1700000100,
            updated_at: 1700000100,
          },
        })
      }
      if (config.method === 'get' && url === '/api/user/search') {
        return jsonResponse(config, {
          success: true,
          data: {
            items: [
              {
                id: 512,
                username: 'acme_corp',
                display_name: 'ACME Enterprise',
                group: 'vip',
                status: 1,
              },
            ],
            total: 1,
          },
        })
      }
      if (
        config.method === 'put' &&
        url === '/api/mozia/price-books/bindings'
      ) {
        const body = JSON.parse(String(config.data))
        savedBindingPayloads.push(body)
        return jsonResponse(config, {
          success: true,
          data: {
            id: 10,
            ...body,
            username: 'acme_corp',
            price_book_code: 'ka_vip',
            price_book_name: 'KA VIP',
            created_at: 1700000200,
            updated_at: 1700000200,
          },
        })
      }
      return jsonResponse(config, { success: true, data: {} })
    }
    api.defaults.adapter = adapter

    client = createAppQueryClient()
    render(
      <QueryClientProvider client={client}>
        <MoziaPriceBooksPage />
      </QueryClientProvider>
    )

    // Official model and group wildcard rule appear in the matrix
    await waitFor(() => {
      expect(screen.getByText('deepseek/deepseek-v3')).toBeInTheDocument()
      expect(screen.getByText('AWS Bedrock')).toBeInTheDocument()
      expect(screen.getByText('All models in group')).toBeInTheDocument()
    })

    // Open "Add Model Rule" dialog and verify the model dropdown portals outside
    // [role="dialog"] (avoiding transform containing-block offset/clipping) and
    // renders & filters option descriptions while keeping the dialog open on select.
    const addModelRuleBtn = screen.getAllByRole('button', {
      name: /Add model price rule|添加模型规则/i,
    })[0]
    await user.click(addModelRuleBtn)
    const addDialog = await screen.findByRole('dialog')
    const modelInput = within(addDialog).getByPlaceholderText(
      /Search catalog|Search model|搜索/i
    )
    await user.click(modelInput)
    const listbox = await screen.findByRole('listbox')
    expect(addDialog.contains(listbox)).toBe(false)
    expect(within(listbox).getByText(/DeepSeek/)).toBeInTheDocument()
    await user.type(modelInput, 'DeepSeek')
    const option = within(listbox).getByRole('option', {
      name: /deepseek\/deepseek-v3/,
    })
    fireEvent.mouseDown(option)
    expect(modelInput).toHaveValue('deepseek/deepseek-v3')
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await user.click(
      within(addDialog).getByRole('button', { name: /^Cancel$|^取消$/i })
    )
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })

    // 1-click "Set rule" pre-fills the model and allows applying 70% preset chip
    const setRuleBtn = screen.getByRole('button', {
      name: /Set rule|设置专属价/i,
    })
    await user.click(setRuleBtn)

    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: '70%' }))
    await user.click(
      within(dialog).getByRole('button', { name: /^Save$|^保存$/i })
    )

    await waitFor(() => {
      expect(savedRulePayloads).toEqual([
        {
          group_name: '',
          model_name: 'deepseek/deepseek-v3',
          mode: 'official_discount',
          official_discount: 0.7,
          currency: '',
          custom_expr: '',
          note: '',
        },
      ])
    })

    // Switch to KA Customer Bindings tab and bind user via searchable user picker
    const bindingsTab = screen.getByRole('tab', {
      name: /KA Customer Bindings|KA 客户绑定/i,
    })
    await user.click(bindingsTab)

    const bindButtons = await screen.findAllByRole('button', {
      name: /Bind User to Price Book|绑定用户到价目表/i,
    })
    await user.click(bindButtons[0])

    const bindDialog = await screen.findByRole('dialog')
    const userSearchInput = within(bindDialog).getByPlaceholderText(
      /Search username|搜索用户名/i
    )
    await user.type(userSearchInput, 'acme')

    const acmeResult = await within(bindDialog).findByText('acme_corp')
    await user.click(acmeResult)

    await user.click(
      within(bindDialog).getByRole('button', { name: /^Save$|^保存$/i })
    )

    await waitFor(() => {
      expect(savedBindingPayloads).toEqual([
        {
          user_id: 512,
          price_book_id: 2,
          note: '',
        },
      ])
    })
  })
})
