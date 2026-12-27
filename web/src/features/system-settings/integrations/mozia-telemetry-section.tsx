import { zodResolver } from '@hookform/resolvers/zod'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import * as z from 'zod'

import { Button } from '@/components/ui/button'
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
import { Switch } from '@/components/ui/switch'

import {
  getMoziaTelemetryStatus,
  syncMoziaTelemetryPolicy,
} from '../api'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useUpdateOption } from '../hooks/use-update-option'
import type { MoziaTelemetryStatus } from '../types'
import { safeNumberFieldProps } from '../utils/numeric-field'

const telemetrySchema = z.object({
  mozia_telemetry: z.object({
    enabled: z.boolean(),
    ingest_url: z.string(),
    policy_url: z.string(),
    telemetry_secret: z.string(),
    policy_refresh_seconds: z.coerce.number().min(10).max(3600),
    http_timeout_ms: z.coerce.number().min(500).max(120000),
    queue_size: z.coerce.number().min(64).max(65536),
    max_queue_bytes: z.coerce.number().min(1048576).max(268435456),
    max_body_bytes: z.coerce.number().min(4096).max(4194304),
    batch_size: z.coerce.number().min(1).max(200),
    max_batch_bytes: z.coerce.number().min(65536).max(8388608),
    flush_interval_ms: z.coerce.number().min(200).max(30000),
    spool_enabled: z.boolean(),
    spool_dir: z.string(),
    spool_max_bytes: z.coerce.number().min(4194304).max(1073741824),
    alert_webhook_url: z.string(),
  }),
})

type TelemetryFormInput = z.input<typeof telemetrySchema>
type TelemetryFormValues = z.output<typeof telemetrySchema>

type FlatTelemetryDefaults = {
  'mozia_telemetry.enabled': boolean
  'mozia_telemetry.ingest_url': string
  'mozia_telemetry.policy_url': string
  'mozia_telemetry.telemetry_secret': string
  MoziaTelemetrySecretConfigured: boolean
  'mozia_telemetry.policy_refresh_seconds': number
  'mozia_telemetry.http_timeout_ms': number
  'mozia_telemetry.queue_size': number
  'mozia_telemetry.max_queue_bytes': number
  'mozia_telemetry.max_body_bytes': number
  'mozia_telemetry.batch_size': number
  'mozia_telemetry.max_batch_bytes': number
  'mozia_telemetry.flush_interval_ms': number
  'mozia_telemetry.spool_enabled': boolean
  'mozia_telemetry.spool_dir': string
  'mozia_telemetry.spool_max_bytes': number
  'mozia_telemetry.alert_webhook_url': string
}

type MoziaTelemetrySectionProps = {
  defaultValues: FlatTelemetryDefaults
}

const buildFormDefaults = (
  defaults: FlatTelemetryDefaults
): TelemetryFormInput => ({
  mozia_telemetry: {
    enabled: defaults['mozia_telemetry.enabled'],
    ingest_url: defaults['mozia_telemetry.ingest_url'],
    policy_url: defaults['mozia_telemetry.policy_url'],
    telemetry_secret: '',
    policy_refresh_seconds: defaults['mozia_telemetry.policy_refresh_seconds'],
    http_timeout_ms: defaults['mozia_telemetry.http_timeout_ms'],
    queue_size: defaults['mozia_telemetry.queue_size'],
    max_queue_bytes: defaults['mozia_telemetry.max_queue_bytes'],
    max_body_bytes: defaults['mozia_telemetry.max_body_bytes'],
    batch_size: defaults['mozia_telemetry.batch_size'],
    max_batch_bytes: defaults['mozia_telemetry.max_batch_bytes'],
    flush_interval_ms: defaults['mozia_telemetry.flush_interval_ms'],
    spool_enabled: defaults['mozia_telemetry.spool_enabled'],
    spool_dir: defaults['mozia_telemetry.spool_dir'],
    spool_max_bytes: defaults['mozia_telemetry.spool_max_bytes'],
    alert_webhook_url: defaults['mozia_telemetry.alert_webhook_url'],
  },
})

function formatBytes(n?: number) {
  if (!n || n <= 0) return '0 B'
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MiB`
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KiB`
  return `${n} B`
}

function formatEpoch(sec: number) {
  if (!sec) return '尚未同步'
  try {
    return new Date(sec * 1000).toLocaleString()
  } catch {
    return String(sec)
  }
}

export function MoziaTelemetrySection({
  defaultValues,
}: MoziaTelemetrySectionProps) {
  const updateOption = useUpdateOption()
  const [status, setStatus] = useState<MoziaTelemetryStatus | null>(null)
  const [loadingStatus, setLoadingStatus] = useState(false)
  const [syncingPolicy, setSyncingPolicy] = useState(false)

  const baselineRef = useRef(defaultValues)
  const formDefaults = useMemo(
    () => buildFormDefaults(defaultValues),
    [defaultValues]
  )

  const form = useForm<TelemetryFormInput, unknown, TelemetryFormValues>({
    resolver: zodResolver(telemetrySchema),
    defaultValues: formDefaults,
  })

  useResetForm(form, formDefaults)

  useEffect(() => {
    baselineRef.current = defaultValues
  }, [defaultValues])

  const loadStatus = useCallback(async () => {
    setLoadingStatus(true)
    try {
      const res = await getMoziaTelemetryStatus()
      if (res.success && res.data) setStatus(res.data)
    } catch {
      // Ignore transient errors while polling
    } finally {
      setLoadingStatus(false)
    }
  }, [])

  useEffect(() => {
    void loadStatus()
  }, [loadStatus])

  const handleSyncPolicy = async () => {
    setSyncingPolicy(true)
    try {
      const res = await syncMoziaTelemetryPolicy()
      if (res.data) setStatus(res.data)
      if (res.success) {
        toast.success('已同步 ERP 白名单策略')
      } else {
        toast.error(res.message || '白名单同步失败')
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '白名单同步失败')
    } finally {
      setSyncingPolicy(false)
    }
  }

  const onSubmit = async (values: TelemetryFormValues) => {
    const cfg = values.mozia_telemetry
    const updates: Array<{ key: string; value: string | boolean | number }> = []
    const compareFields: Array<
      [keyof Omit<FlatTelemetryDefaults, 'MoziaTelemetrySecretConfigured' | 'mozia_telemetry.telemetry_secret'>, string | boolean | number]
    > = [
      ['mozia_telemetry.enabled', cfg.enabled],
      ['mozia_telemetry.ingest_url', cfg.ingest_url.trim()],
      ['mozia_telemetry.policy_url', cfg.policy_url.trim()],
      ['mozia_telemetry.policy_refresh_seconds', cfg.policy_refresh_seconds],
      ['mozia_telemetry.http_timeout_ms', cfg.http_timeout_ms],
      ['mozia_telemetry.queue_size', cfg.queue_size],
      ['mozia_telemetry.max_queue_bytes', cfg.max_queue_bytes],
      ['mozia_telemetry.max_body_bytes', cfg.max_body_bytes],
      ['mozia_telemetry.batch_size', cfg.batch_size],
      ['mozia_telemetry.max_batch_bytes', cfg.max_batch_bytes],
      ['mozia_telemetry.flush_interval_ms', cfg.flush_interval_ms],
      ['mozia_telemetry.spool_enabled', cfg.spool_enabled],
      ['mozia_telemetry.spool_dir', cfg.spool_dir.trim()],
      ['mozia_telemetry.spool_max_bytes', cfg.spool_max_bytes],
      ['mozia_telemetry.alert_webhook_url', cfg.alert_webhook_url.trim()],
    ]
    for (const [key, val] of compareFields) {
      if (val !== baselineRef.current[key]) {
        updates.push({ key, value: val })
      }
    }
    if (cfg.telemetry_secret.trim()) {
      updates.push({
        key: 'mozia_telemetry.telemetry_secret',
        value: cfg.telemetry_secret.trim(),
      })
    }

    if (updates.length === 0) {
      toast.info('没有需要保存的变更')
      return
    }
    for (const item of updates) {
      await updateOption.mutateAsync(item)
    }
    form.setValue('mozia_telemetry.telemetry_secret', '')
    await loadStatus()
  }

  const enabled = form.watch('mozia_telemetry.enabled')

  return (
    <SettingsSection title='Mozia 遥测网关（Ops）'>
      <div className='mb-6 rounded-lg border p-4'>
        <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
          <div>
            <h4 className='text-sm font-medium'>采集管道运行健康度</h4>
            <p className='text-muted-foreground text-xs'>
              仅展示网关侧队列、投递与白名单同步状态；业务分析与提示词审计统一在 Mozia ERP 查看。
            </p>
          </div>
          <div className='flex gap-2'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={loadingStatus}
              onClick={() => void loadStatus()}
            >
              {loadingStatus ? '刷新中…' : '刷新状态'}
            </Button>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={syncingPolicy}
              onClick={() => void handleSyncPolicy()}
            >
              {syncingPolicy ? '同步中…' : '立即同步白名单'}
            </Button>
          </div>
        </div>
        {status && (
          <div className='grid grid-cols-2 gap-3 text-xs md:grid-cols-4 lg:grid-cols-8'>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>有界队列</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.queue_depth} / {status.queue_capacity}
              </div>
              <div className='text-muted-foreground mt-0.5 font-mono text-[11px]'>
                {formatBytes(status.queue_bytes)} / {formatBytes(status.max_queue_bytes)}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>磁盘 Spool</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.spool_files ?? 0} 文件
              </div>
              <div className='text-muted-foreground mt-0.5 font-mono text-[11px]'>
                {formatBytes(status.spool_bytes)} · 重放 {status.replayed_total ?? 0}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>缓存白名单 Key</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.whitelist_count}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>已投递事件</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.sent_total}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>高水位降级</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.degraded_total ?? 0}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>队列满丢弃</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.dropped_total}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>发送失败</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.failed_total}
              </div>
            </div>
            <div className='rounded-md border px-3 py-2'>
              <div className='text-muted-foreground'>防回环绕过</div>
              <div className='mt-1 font-mono text-sm font-semibold'>
                {status.bypassed_total}
              </div>
            </div>
          </div>
        )}
        {status && (
          <div className='text-muted-foreground mt-3 flex flex-wrap gap-x-6 gap-y-1 text-xs'>
            <span>最近白名单同步：{formatEpoch(status.last_policy_sync_at)}</span>
            <span>最近批量投递：{formatEpoch(status.last_send_at)}</span>
            {status.last_policy_error && (
              <span className='text-destructive'>
                策略错误：{status.last_policy_error}
              </span>
            )}
            {status.last_send_error && (
              <span className='text-destructive'>
                投递错误：{status.last_send_error}
              </span>
            )}
          </div>
        )}
      </div>

      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
          />
          <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
            <FormField
              control={form.control}
              name='mozia_telemetry.enabled'
              render={({ field }) => (
                <SettingsSwitchItem className='md:col-span-2'>
                  <SettingsSwitchContent>
                    <FormLabel>启用 Mozia 研发遥测网关旁路采集</FormLabel>
                    <FormDescription>
                      自动剥离 X-Mozia-* 上下文头防止泄露上游，并仅对 ERP 白名单内的公司密钥异步上报。
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.ingest_url'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>ERP 事件接收地址</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='https://hk.tokenpower.link/_mozia/telemetry/v1/gateway/events,https://erp.mzsjai.com/_mozia/telemetry/v1/gateway/events'
                      disabled={!enabled}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    支持逗号分隔多个地址，按顺序优先尝试并在异常时自动回退（故障节点冷却 60 秒）。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.policy_url'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>ERP 白名单拉取地址</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='https://hk.tokenpower.link/_mozia/telemetry/v1/gateway/policy,https://erp.mzsjai.com/_mozia/telemetry/v1/gateway/policy'
                      disabled={!enabled}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    支持逗号分隔多个地址，按顺序优先拉取并在异常时自动回退。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.telemetry_secret'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>共享鉴权与防回环密钥</FormLabel>
                  <FormControl>
                    <Input
                      type='password'
                      placeholder={
                        defaultValues.MoziaTelemetrySecretConfigured
                          ? '已配置（留空则保持不变）'
                          : '输入与 ERP Telemetry Settings 一致的共享密钥'
                      }
                      disabled={!enabled}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    用于服务端事件投递鉴权及校验分类器 X-Mozia-Internal-Bypass HMAC 签名。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.policy_refresh_seconds'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>白名单缓存刷新周期（秒）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={10}
                      max={3600}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>

          <div className='grid grid-cols-1 gap-4 md:grid-cols-5'>
            <FormField
              control={form.control}
              name='mozia_telemetry.http_timeout_ms'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>HTTP 超时（ms）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={500}
                      max={120000}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.queue_size'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>有界队列上限</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={64}
                      max={65536}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.max_body_bytes'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>单次报文上限（B）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={4096}
                      max={4194304}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.batch_size'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>批量发送条数</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1}
                      max={200}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.flush_interval_ms'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>刷盘周期（ms）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={200}
                      max={30000}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>

          <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
            <FormField
              control={form.control}
              name='mozia_telemetry.max_queue_bytes'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>队列内存上限（B）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1048576}
                      max={268435456}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormDescription>
                    低配机建议 32 MiB（33554432）；超 70% 自动剥离正文仅保留指标防 OOM。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.max_batch_bytes'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>单批字节上限（B）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={65536}
                      max={8388608}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormDescription>
                    默认 512 KiB（524288），达到上限提前刷批；遇跨境超时或 413 时自动拆批重放，避免队头阻塞。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.spool_enabled'
              render={({ field }) => (
                <SettingsSwitchItem className='md:col-span-2'>
                  <SettingsSwitchContent>
                    <FormLabel>启用保序磁盘缓冲（Disk Spool）与冷启动白名单快照</FormLabel>
                    <FormDescription>
                      ERP 宕机重试失败后将已压缩批次落盘并释放内存，ERP 恢复后严格按时间顺序重放去重。
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                      disabled={!enabled}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.spool_dir'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>Spool 磁盘目录</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='telemetry_spool'
                      disabled={!enabled}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.spool_max_bytes'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>Spool 磁盘容量上限（B）</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={4194304}
                      max={1073741824}
                      disabled={!enabled}
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormDescription>
                    默认 80 MiB（83886080），超限按 FIFO 自动删除最老文件保护磁盘。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='mozia_telemetry.alert_webhook_url'
              render={({ field }) => (
                <FormItem className='md:col-span-2'>
                  <FormLabel>飞书机器人告警 Webhook（可选）</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='https://open.feishu.cn/open-apis/bot/v2/hook/...'
                      disabled={!enabled}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    ERP 断连进入 Spool、队列降级/丢弃或白名单同步失败超 5 分钟时触发（同类型 15 分钟去重）。
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
