import { t } from '../../../shared/i18n'
import { useState, type FormEvent } from 'react'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { LimitRow, readLimit, readLimits, type Limit } from './limit-fields'
import type { RuntimeFieldProps } from './runtime-settings'

const commandTimeout = () => ['command_timeout', t('admin.limits.commandTimeout'), 'time', t('admin.limits.commandTimeoutHint')] as const

const groups = () => [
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
  {title: t('admin.limits.tasks'), fields: [
    ['tool_timeout', t('admin.limits.toolTimeout'), 'time', t('admin.limits.toolTimeoutHint')],
    ['task_wait', t('admin.limits.wait'), 'time', t('admin.limits.waitHint')],
    ['task_concurrency', t('admin.limits.concurrency'), 'int', t('admin.limits.concurrencyHint')],
    ['parallel_tools', t('admin.limits.parallelTools'), 'int', t('admin.limits.parallelToolsHint')],
    ['output_bytes', t('admin.limits.output'), 'bytes', t('admin.limits.outputHint')],
    ['command_count', t('admin.limits.commands'), 'int', t('admin.limits.commandsHint')],
    commandTimeout(),
    ['local_command_timeout', t('admin.limits.localTimeout'), 'command', t('admin.limits.localTimeoutHint')],
    ['ssh_command_timeout', t('admin.limits.sshTimeout'), 'command', t('admin.limits.sshTimeoutHint')],
    ['desktop_command_timeout', t('admin.limits.desktopTimeout'), 'command', t('admin.limits.desktopTimeoutHint')],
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

export function limitPatch(form: FormData) {
  return readLimits(form, groups().flatMap<Limit>(group => group.fields))
}

export function RuntimeLimits({settings, disabled}: RuntimeFieldProps) {
  const [command, setCommand] = useState(settings.effectiveLimits.command_timeout)

  function updateCommand(event: FormEvent<HTMLFieldSetElement>) {
    const input = event.target
    if ((input instanceof HTMLInputElement || input instanceof HTMLSelectElement) &&
      input.name.startsWith(commandTimeout()[0]) && input.form) {
      try {
        setCommand(readLimit(new FormData(input.form), commandTimeout()) || settings.defaultLimits.command_timeout)
      } catch {
        // Keep the last valid timeout while the parent input is incomplete.
      }
    }
  }

  const sections = groups().map(group => ({
    title: group.title,
    fields: group.fields.filter(([name]) => settings.defaultLimits[name] !== undefined),
  })).filter(group => group.fields.length)
  if (!sections.length) return null
  return <fieldset className="runtime-groups" disabled={disabled} onChange={updateCommand}>
    {sections.map(group => <SettingsGroup key={group.fields[0][0]} title={group.title} variant="card">
      {group.fields.map(item => {
        const [name, , kind] = item
        const inherited = kind === 'command' ? command : settings.defaultLimits[name]
        return <LimitRow key={name} item={item} inherited={inherited} override={settings.limitOverrides[name]} />
      })}
    </SettingsGroup>)}
  </fieldset>
}
