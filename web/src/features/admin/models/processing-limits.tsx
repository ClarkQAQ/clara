import { t } from '../../../shared/i18n'
import type { ReactNode } from 'react'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import type { ToolKind } from '../../billing/tool-rights'
import { compactionFields, LimitRow, readLimits, type Limit } from '../system/limit-fields'

type Scope = ToolKind | 'model'

const fields = () => ({
  search: [
    ['web_query_runes', t('admin.limits.webChars'), 'int', t('admin.limits.webCharsHint')],
    ['web_results', t('admin.limits.webResults'), 'int', t('admin.limits.webResultsHint')],
  ],
  speech: [
    ['speech_bytes', t('admin.limits.speechBytes'), 'bytes', t('admin.limits.speechBytesHint')],
  ],
  asr: [
    ['asr_bytes', t('admin.limits.asrBytes'), 'bytes', t('admin.limits.asrBytesHint')],
    ['asr_seconds', t('admin.limits.asrSeconds'), 'int', t('admin.limits.asrSecondsHint')],
  ],
  document: [
    ['ocr_pages', t('admin.limits.ocrPages'), 'int', t('admin.limits.ocrPagesHint')],
    ['ocr_timeout', t('admin.limits.ocrTimeout'), 'time', t('admin.limits.ocrTimeoutHint')],
  ],
  model: [
    ...compactionFields(),
    ['input_images', t('admin.limits.images'), 'int', t('admin.limits.imagesHint')],
    ['image_output_pixels', t('admin.limits.pixels'), 'int', t('admin.limits.pixelsHint')],
    ['image_edge', t('admin.limits.edge'), 'int', t('admin.limits.edgeHint')],
  ],
} as const satisfies Record<Scope, readonly Limit[]>)

export function scopeOverrides(form: FormData, scope: Scope) {
  return readLimits(form, fields()[scope])
}

export function ProcessingLimits({scope, defaults, overrides, children}: {
  scope: Scope; defaults: Record<string, bigint>; overrides?: Record<string, bigint>; children?: ReactNode
}) {
  return <SettingsGroup className="config-section admin-form-group" title={t('admin.nav.limits')} headingLevel="h3">
    {fields()[scope].map(item => {
      const [name] = item
      return defaults[name] !== undefined && <LimitRow key={name} item={item} inherited={defaults[name]} override={overrides?.[name]} />
    })}
    {children}
  </SettingsGroup>
}
