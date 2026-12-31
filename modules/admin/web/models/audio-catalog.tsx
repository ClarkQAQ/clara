import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useId, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import type { DiscoverAudioModelsResponse } from '../../../../web/src/rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../../web/src/shared/api/api'
import { errorMessage, reasonMessage } from '../../../../web/src/shared/errors/errors'
import { DropdownItems, FloatingOptions, dropdownKey, filterDropdownOptions, type DropdownOption } from '../../../../web/src/shared/ui/dropdown'
import { DownloadIcon } from '../../../../web/src/shared/ui/openai-icons'
import type { ToolKind } from '@clara/billing/web/tool-rights'

type Target = 'models' | 'voices'

export function useAudioCatalog(kind: ToolKind, initialModel = '') {
  const [model, setModel] = useState(initialModel)
  const [models, setModels] = useState<DropdownOption[]>([])
  const [voices, setVoices] = useState<DiscoverAudioModelsResponse>()
  const [busy, setBusy] = useState<Target>()
  const [notice, setNotice] = useState<{target: Target; message: string}>()
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])

  function invalidate(endpoint = true) {
    pending.current?.abort()
    setBusy(undefined)
    setNotice(undefined)
    if (endpoint) setModels([])
    setVoices(undefined)
  }

  async function pull(target: Target, form: HTMLFormElement) {
    const endpoint = form.elements.namedItem('endpoint') as HTMLInputElement
    if (!endpoint.reportValidity()) return
    const request = new AbortController()
    pending.current = request
    setBusy(target)
    setNotice(undefined)
    try {
      const data = await api.discoverAudioModels({
        endpoint: endpoint.value.trim(), kind, model: target === 'voices' ? model.trim() : '',
      }, {signal: request.signal})
      if (request.signal.aborted) return
      if (target === 'models') {
        setModels(data.models.map(({id, streaming}) => ({value: id, get label() { return id + (streaming ? t('admin.speech.streaming') : t('admin.speech.standard')) }})))
        if (data.models.length) (form.elements.namedItem('model') as HTMLInputElement).focus()
        else setNotice({target, get message() { return t('admin.model.noResults') }})
      } else {
        setVoices(data)
        const sources = form.querySelectorAll<HTMLSelectElement>('select[name="voiceSource"]')
        const first = Array.from(sources).findIndex(source =>
          source.value === 'builtin' ? data.builtinVoices.length : data.voices.length)
        if (first >= 0) form.querySelectorAll<HTMLInputElement>('input[name="voiceId"]')[first]?.focus()
        if (data.warning) setNotice({target, get message() { return reasonMessage(data.warning) ?? t('admin.speech.incompleteVoices') }})
        else if (!data.builtinVoices.length && !data.voices.length) setNotice({target, get message() { return t('admin.speech.noVoices') }})
      }
    } catch (error) {
      if (!request.signal.aborted) setNotice({target, get message() { return errorMessage(error) }})
    } finally {
      if (pending.current === request) pending.current = null
      if (!request.signal.aborted) setBusy(undefined)
    }
  }

  function button(target: Target) {
    return <button type="button" className="chip" disabled={!!busy || (target === 'voices' && !model.trim())}
      onClick={event => void pull(target, event.currentTarget.form!)}>
      <DownloadIcon aria-hidden="true" />{busy === target ? t('admin.channel.fetching') : target === 'models' ? t('admin.channel.fetchModels') : t('admin.channel.fetchVoices')}
    </button>
  }

  function status(target: Target) {
    return notice?.target === target && <p role="status" className="subtle">{notice.message}</p>
  }

  function changeModel(next: string) {
    if (next !== model) invalidate(false)
    setModel(next)
  }

  function voiceOptions(builtin: boolean) {
    const ids = builtin ? voices?.builtinVoices : voices?.voices
    return Array.from(new Set(ids), value => ({value, label: value}))
  }

  return {model, changeModel, models, voiceOptions, invalidate, button, status}
}

export function AudioID({name, label, value, change, options, optional}: {
  name: string; label: string; value: string; change: (next: string) => void; options: DropdownOption[]; optional?: boolean
}) {
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState<string>()
  const [index, setIndex] = useState(0)
  const items = query ? filterDropdownOptions(options, query) : options
  const open = query !== undefined && items.length > 0
  const active = Math.min(index, items.length - 1)
  function close() { setQuery(undefined) }
  function select(item: DropdownOption) {
    change(item.value)
    close()
  }
  return <div className="audio-id">
    <label htmlFor={id}>{label}</label>
    <input ref={input} id={id} name={name} required={!optional} placeholder={optional ? t('admin.channel.serverDefault') : undefined}
      autoComplete="off" spellCheck={false} value={value} role="combobox" aria-autocomplete="list" aria-expanded={open}
      aria-controls={open ? id + '-list' : undefined} aria-activedescendant={open ? id + '-list-' + active : undefined}
      onFocus={() => {setQuery(''); setIndex(0)}} onClick={() => {if (!open) setQuery('')}}
      onChange={event => {change(event.target.value); setQuery(event.target.value); setIndex(0)}}
      onKeyDown={event => {
        if (open) dropdownKey(event, active, items.length, setIndex, i => select(items[i]), close)
        else if (event.key === 'ArrowDown') setQuery('')
      }} onBlur={close} />
    {options.length > 0 && <ChevronDown aria-hidden="true" />}
    {open && <FloatingOptions anchor={input} root={input} close={close} id={id + '-menu'} label={label}>
      <DropdownItems id={id + '-list'} options={items} index={active} selected={value} select={select} />
    </FloatingOptions>}
  </div>
}
