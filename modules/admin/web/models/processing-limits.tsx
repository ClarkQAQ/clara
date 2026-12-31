import { t } from '../../../../web/src/shared/i18n'
import { useState, type ReactNode, type Ref } from 'react'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import type { ToolKind } from '@clara/billing/web/tool-rights'
import { compactionFields, LimitRow, readLimit, readLimits, timeoutFields, upstreamTimeoutFields, type Limit } from '../system/limit-fields'
import { ModelSection } from './model-section'

type Scope = ToolKind | 'breeze' | 'model' | 'channel' | 'codex' | 'mcp'

const fields = () => {
  const timeouts = timeoutFields()
  const speech = [
    timeouts.speechTimeout,
    ['speech_bytes', t('admin.limits.speechBytes'), 'bytes', t('admin.limits.speechBytesHint')],
  ] as const
  return {
    channel: upstreamTimeoutFields(),
    codex: upstreamTimeoutFields(),
    mcp: [timeouts.mcpTimeout],
    image: [timeouts.imageTimeout],
    search: [
      timeouts.webTimeout,
      ['web_query_runes', t('admin.limits.webChars'), 'int', t('admin.limits.webCharsHint')],
      ['web_results', t('admin.limits.webResults'), 'int', t('admin.limits.webResultsHint')],
    ],
    speech,
    breeze: speech,
    asr: [
      timeouts.asrTimeout,
      ['asr_bytes', t('admin.limits.asrBytes'), 'bytes', t('admin.limits.asrBytesHint')],
      ['asr_seconds', t('admin.limits.asrSeconds'), 'int', t('admin.limits.asrSecondsHint')],
    ],
    document: [
      ['ocr_pages', t('admin.limits.ocrPages'), 'int', t('admin.limits.ocrPagesHint')],
      timeouts.ocrTimeout,
    ],
    model: [
      ...upstreamTimeoutFields(),
      ...compactionFields(),
      ['input_images', t('admin.limits.images'), 'int', t('admin.limits.imagesHint')],
      ['image_output_pixels', t('admin.limits.pixels'), 'int', t('admin.limits.pixelsHint')],
      ['image_edge', t('admin.limits.edge'), 'int', t('admin.limits.edgeHint')],
    ],
  } as const satisfies Record<Scope, readonly Limit[]>
}

export function scopeOverrides(form: FormData, scope: Scope) {
  return readLimits(form, fields()[scope])
}

export function ProcessingLimits({scope, defaults, overrides, children, ref}: {
  scope: Scope; defaults: Record<string, bigint>; overrides?: Record<string, bigint>; children?: ReactNode; ref?: Ref<HTMLDivElement>
}) {
  const items = fields()[scope]
  const [wait, setWait] = useState(overrides?.upstream_header_timeout)
  function updateWait(form: FormData) {
    try {
      setWait(readLimit(form, upstreamTimeoutFields()[0]))
    } catch {
      // Preserve the last valid placeholder during editing.
    }
  }
  const content = <>
    {items.map(item => {
      const [name] = item
      const inherited = name === 'upstream_idle_timeout' && wait ? wait : defaults[name]
      return inherited !== undefined && <LimitRow key={name} item={item} inherited={inherited} override={overrides?.[name]}
        onMeasure={name === 'upstream_header_timeout' ? updateWait : undefined} />
    })}
    {children}
  </>
  if (scope === 'model') return <ModelSection title={t('admin.nav.limits')} ref={ref}>{content}</ModelSection>
  return <SettingsGroup className="config-section admin-form-group" title={t('admin.nav.limits')} headingLevel="h3">{content}</SettingsGroup>
}
