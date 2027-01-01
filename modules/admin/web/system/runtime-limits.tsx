import { t } from '../../../../web/src/shared/i18n'
import { useState, type FormEvent } from 'react'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { compactionFields, LimitRow, readLimit, readLimits, timeoutFields, type Limit } from './limit-fields'
import type { RuntimeFieldProps } from './runtime-settings'
import { ByteSizeInput, IntegerSetting } from './admin-settings-inputs'
import { byteSizeSetting } from './admin-settings-values'

const groups = () => {
  const timeouts = timeoutFields()
  return [
    {title: t('admin.limits.requests'), fields: [
      ['http_timeout', t('admin.limits.httpTimeout'), 'time', t('admin.limits.httpTimeoutHint')],
      ['tool_timeout', t('admin.limits.toolTimeout'), 'time', t('admin.limits.toolTimeoutHint')],
      timeouts.responsesSocketTimeout,
    ]},
    {title: t('admin.limits.uploads'), fields: [
      ['upload_idle_timeout', t('admin.limits.uploadIdleTimeout'), 'time', t('admin.limits.uploadIdleTimeoutHint')],
    ]},
    {title: t('admin.limits.concurrent'), fields: [
      ['task_concurrency', t('admin.limits.concurrency'), 'int', t('admin.limits.concurrencyHint')],
      ['parallel_tools', t('admin.limits.parallelTools'), 'int', t('admin.limits.parallelToolsHint')],
    ]},
    {title: t('admin.limits.fileTypes'), fields: [
      ['pdf_bytes', 'PDF', 'file', t('admin.limits.pdfHint')],
      ['image_bytes', t('admin.model.image'), 'file', t('admin.limits.imageHint')],
      ['office_bytes', t('admin.limits.document'), 'file', t('admin.limits.officeHint')],
      ['text_bytes', t('admin.model.text'), 'file', t('admin.limits.textHint')],
      ['audio_bytes', t('admin.model.audio'), 'file', t('admin.limits.audioHint')],
      ['video_bytes', t('admin.model.video'), 'file', t('admin.limits.videoHint')],
    ]},
    {title: t('admin.limits.archiveProcessing'), fields: [
      ['zip_bytes', t('admin.limits.archiveSize'), 'bytes', t('admin.limits.archiveSizeHint')],
      ['tree_bytes', t('admin.limits.expandedSize'), 'bytes', t('admin.limits.expandedSizeHint')],
      ['tree_entries', t('admin.limits.entries'), 'int', t('admin.limits.entriesHint')],
    ]},
    {title: t('admin.limits.chat'), fields: [
      ['message_bytes', t('admin.limits.messages'), 'bytes', t('admin.limits.messagesHint')],
      ['answer_bytes', t('admin.limits.answer'), 'bytes', t('admin.limits.answerHint')],
      ['quote_chars', t('admin.limits.quote'), 'int', t('admin.limits.quoteHint')],
      ['history_bytes', t('admin.limits.history'), 'bytes', t('admin.limits.historyHint')],
      ['search_bytes', t('admin.limits.query'), 'bytes', t('admin.limits.queryHint')],
    ]},
    {title: t('admin.limits.networkTimeouts'), fields: [
      ['sqlite_busy_timeout', t('admin.limits.sqliteBusyTimeout'), 'time', t('admin.limits.sqliteBusyTimeoutHint')],
      ['persist_timeout', t('admin.limits.persistTimeout'), 'time', t('admin.limits.persistTimeoutHint')],
    ]},
    {title: t('admin.limits.modelRequests'), fields: [
      ['model_request_bytes', t('admin.limits.requestSize'), 'bytes', t('admin.limits.requestSizeHint')],
    ]},
    {title: t('admin.limits.compaction'), fields: compactionFields()},
    {title: t('admin.limits.tasks'), fields: [
      ['output_bytes', t('admin.limits.output'), 'bytes', t('admin.limits.outputHint')],
    ]},
    {title: t('admin.limits.messageTimeouts'), fields: [
      ['channel_receipt_timeout', t('admin.limits.channelReceiptTimeout'), 'time', t('admin.limits.channelReceiptTimeoutHint')],
      ['wechat_poll_timeout', t('admin.limits.wechatPollTimeout'), 'time', t('admin.limits.wechatPollTimeoutHint')],
    ]},
    {title: t('admin.limits.mailTimeouts'), fields: [
      ['imap_idle_timeout', t('admin.limits.imapIdleTimeout'), 'time', t('admin.limits.imapIdleTimeoutHint')],
      ['imap_dial_timeout', t('admin.limits.imapDialTimeout'), 'time', t('admin.limits.imapDialTimeoutHint')],
      ['smtp_timeout', t('admin.limits.smtpTimeout'), 'time', t('admin.limits.smtpTimeoutHint')],
      ['passkey_timeout', t('admin.limits.passkeyTimeout'), 'time', t('admin.limits.passkeyTimeoutHint')],
    ]},
    {title: t('admin.limits.browserTimeouts'), fields: [
      ['web_signer_timeout', t('admin.limits.webSignerTimeout'), 'time', t('admin.limits.webSignerTimeoutHint')],
      ['web_signer_auth_timeout', t('admin.limits.webSignerAuthTimeout'), 'time', t('admin.limits.webSignerAuthTimeoutHint')],
    ]},
    {title: t('admin.limits.media'), fields: [
      ['image_pixels', t('admin.limits.decodedPixels'), 'int', t('admin.limits.decodedPixelsHint')],
    ]},
    {title: t('admin.limits.automation'), fields: [
      ['mail_bytes', t('admin.limits.mail'), 'bytes', t('admin.limits.mailHint')],
      ['inbox_bytes', t('admin.limits.inbox'), 'bytes', t('admin.limits.inboxHint')],
      ['tick_timeout', t('admin.limits.tickTimeout'), 'time', t('admin.limits.tickTimeoutHint')],
      ['tick_retention', t('admin.limits.tickRetention'), 'time', t('admin.limits.tickRetentionHint')],
      ['temporary_ttl', t('admin.limits.temporary'), 'time', t('admin.limits.temporaryHint')],
    ]},
  ] as const
}

export function limitPatch(form: FormData) {
  return readLimits(form, groups().flatMap<Limit>(group => group.fields))
}

export function RuntimeLimits({settings, disabled}: RuntimeFieldProps) {
  const [fileLimit, setFileLimit] = useState(settings.storage.maxFileBytes)
  const defaultHTTP = settings.defaultLimits.http_timeout
  const [httpTimeout, setHttpTimeout] = useState(settings.limitOverrides.http_timeout ?? defaultHTTP)

  const uploadDefault = settings.defaultLimits.upload_idle_timeout || httpTimeout

  function updateHTTP(form: FormData, item: Limit) {
    try {
      setHttpTimeout(readLimit(form, item) || defaultHTTP)
    } catch {
      // Keep the last valid duration while editing.
    }
  }

  function updateFileLimit(event: FormEvent<HTMLFieldSetElement>) {
    const input = event.target
    if (!(input instanceof HTMLInputElement || input instanceof HTMLSelectElement) || !input.form ||
        input.name.replace(/Unit$/, '') !== 'maxFileBytes') return
    try {
      setFileLimit(byteSizeSetting(new FormData(input.form), 'maxFileBytes', t('admin.settings.fileLimit'), 1n))
    } catch {
      // Keep the last valid size during editing.
    }
  }

  const sections = groups().map(group => ({
    title: group.title,
    fields: group.fields.filter(([name]) => settings.defaultLimits[name] !== undefined),
  })).filter(group => group.fields.length)
  if (!sections.length) return null
  return <fieldset className="runtime-groups" disabled={disabled} onChange={updateFileLimit}>
    {sections.map(group => <SettingsGroup key={group.fields[0][0]} title={group.title} variant="card">
      {group.fields[0][0] === 'pdf_bytes' && <SettingRow label={t('admin.settings.fileLimit')} className="runtime-setting-field">
        <ByteSizeInput name="maxFileBytes" label={t('admin.settings.fileLimit')} value={settings.storage.maxFileBytes} minimum={1n} />
      </SettingRow>}
      {group.fields[0][0] === 'task_concurrency' && <>
        <IntegerSetting name="maxConcurrentTurns" label={t('admin.settings.concurrentTotal')} value={settings.agent.maxConcurrentTurns} positive />
        <IntegerSetting name="quotaConcurrentTurns" label={t('admin.settings.concurrentAccount')} value={settings.agent.quotaConcurrentTurns} unlimited />
      </>}
      {group.fields.map(item => {
        const [name, , kind] = item
        const inherited = kind === 'file' ? fileLimit : name === 'upload_idle_timeout' ? uploadDefault : settings.defaultLimits[name]
        return <LimitRow key={name} item={item} inherited={inherited} override={settings.limitOverrides[name]}
          onMeasure={name === 'http_timeout' ? form => updateHTTP(form, item) : undefined} />
      })}
    </SettingsGroup>)}
  </fieldset>
}
