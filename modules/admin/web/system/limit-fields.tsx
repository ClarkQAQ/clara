import { t } from '../../../../web/src/shared/i18n'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { SettingRow } from '../../../../web/src/shared/ui/forms/settings-components'
import { useControlTooltip } from '../../../../web/src/shared/ui/tooltip'
import { LimitMeasurement } from './admin-settings-inputs'
import { byteSizeSetting, durationSetting, millisecondSetting, settingInteger } from './admin-settings-values'

export type Limit = readonly [name: string, label: string, kind: 'int' | 'tokens' | 'bytes' | 'time' | 'file', description: string]

export const timeoutFields = () => ({
  responsesSocketTimeout: ['responses_socket_timeout', t('admin.limits.responsesSocketTimeout'), 'time', t('admin.limits.responsesSocketTimeoutHint')],
  webTimeout: ['web_timeout', t('admin.limits.webTimeout'), 'time', t('admin.limits.webTimeoutHint')],
  ocrTimeout: ['ocr_timeout', t('admin.limits.ocrTimeout'), 'time', t('admin.limits.ocrTimeoutHint')],
  asrTimeout: ['asr_timeout', t('admin.limits.asrTimeout'), 'time', t('admin.limits.asrTimeoutHint')],
  speechTimeout: ['speech_timeout', t('admin.limits.speechTimeout'), 'time', t('admin.limits.speechTimeoutHint')],
  imageTimeout: ['image_timeout', t('admin.limits.imageTimeout'), 'time', t('admin.limits.imageTimeoutHint')],
  mcpTimeout: ['mcp_timeout', t('admin.limits.mcpTimeout'), 'time', t('admin.limits.mcpTimeoutHint')],
} as const satisfies Record<string, Limit>)

export const upstreamTimeoutFields = () => {
  return [
    ['upstream_header_timeout', t('admin.limits.upstreamHeaderTimeout'), 'time', t('admin.limits.upstreamHeaderTimeoutHint')],
    ['upstream_idle_timeout', t('admin.limits.upstreamIdleTimeout'), 'time', t('admin.limits.upstreamIdleTimeoutHint')],
  ] as const satisfies readonly Limit[]
}

export const compactionFields = () => [
  ['reserve_tokens', t('admin.limits.reserveTokens'), 'tokens', t('admin.limits.reserveTokensHint')],
  ['background_tokens', t('admin.limits.backgroundTokens'), 'tokens', t('admin.limits.backgroundTokensHint')],
  ['keep_recent_tokens', t('admin.limits.keepRecentTokens'), 'tokens', t('admin.limits.keepRecentTokensHint')],
] as const satisfies readonly Limit[]

export function readLimit(form: FormData, [name, label, kind]: Limit) {
  const value = field(form, name)
  if (kind === 'tokens') return value ? settingInteger(value, label, 0n) : -1n
  if (!value) return 0n
  if (kind === 'int') return settingInteger(value, label, 1n)
  if (name === 'passkey_timeout') {
    return BigInt(millisecondSetting(form, name, label, 4_294_967_295_000_000n).slice(0, -2))
  }
  if (name === 'http_timeout' || name === 'sqlite_busy_timeout' || name.startsWith('web_') && name !== 'web_timeout' && kind === 'time') {
    return BigInt(millisecondSetting(form, name, label, 2_147_483_647_000_000n).slice(0, -2))
  }
  if (kind === 'time') {
    const minimum = name === 'tick_retention' || name === 'temporary_ttl' ? 1_000_000n : 1n
    return BigInt(durationSetting(form, name, label, minimum).slice(0, -2))
  }
  return byteSizeSetting(form, name, label, 1n)
}

export function readLimits(form: FormData, items: readonly Limit[]) {
  const changes: Record<string, bigint> = {}
  for (const item of items) {
    if (form.has(item[0])) changes[item[0]] = readLimit(form, item)
  }
  return changes
}

export function LimitLabel({label, description}: {label: string; description: string}) {
  const tip = useControlTooltip({tooltip: description, side: 'above'})
  return <span className="runtime-limit-label" tabIndex={0} aria-describedby={tip.open ? tip.id : undefined}
    onPointerEnter={tip.enter} onPointerLeave={tip.leave}
    onFocus={event => tip.show(event.currentTarget)} onBlur={tip.hide}>{label}{tip.popover}</span>
}

export function LimitRow({item, inherited, override, onMeasure}: {item: Limit; inherited: bigint; override?: bigint; onMeasure?: (form: FormData) => void}) {
  const [name, label, kind, description] = item
  const text = kind === 'file' ? t('admin.limits.fileHint', {description}) : description
  return <SettingRow label={<LimitLabel label={label} description={text} />} className="runtime-setting-field">
    {kind === 'int' || kind === 'tokens' ? <input type="number" name={name} aria-label={label} inputMode="numeric" min={kind === 'tokens' ? 0 : 1} step="1"
      defaultValue={override?.toString()} placeholder={kind !== 'tokens' && inherited === 0n ? t('admin.unlimited') : String(inherited)} />
      : <LimitMeasurement name={name} label={label} duration={kind === 'time'}
        override={override} inherited={inherited} onMeasure={onMeasure} />}
  </SettingRow>
}
