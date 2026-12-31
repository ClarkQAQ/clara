import { toJson } from '@bufbuild/protobuf'
import { useEffect, useRef, useState } from 'react'
import { AppearanceSettingsSchema, type AppearanceSettings } from '../../../../web/src/rpc/cloud/v1/preferences_pb'
import { t } from '../../../../web/src/shared/i18n'
import { parseAppearance } from '../../../../web/src/shared/preferences/appearance'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { CheckIcon, CopyIcon, DownloadIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'

const prefix = 'clara-theme-v1:'

function decode(text: string) {
  const value = text.trim()
  if (value.startsWith(prefix)) return parseAppearance(JSON.parse(value.slice(prefix.length)))
  const file = JSON.parse(value)
  if (file?.version === 1 && Object.keys(file).every(key => key === 'version' || key === 'appearance')) {
    return parseAppearance(file.appearance)
  }
}

export function ThemeTransfer({appearance, apply}: {appearance: AppearanceSettings; apply: (theme: AppearanceSettings) => void}) {
  const input = useRef<HTMLInputElement>(null)
  const [copied, setCopied] = useState(false)
  const [fallback, setFallback] = useState('')
  const [text, setText] = useState<string>()
  const [invalid, setInvalid] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1400)
    return () => window.clearTimeout(timer)
  }, [copied])

  async function copy() {
    const data = toJson(AppearanceSettingsSchema, {...appearance, expandExecution: undefined})
    const value = prefix + JSON.stringify(data)
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
    } catch {
      setFallback(value)
    }
  }

  function close() {
    setText(undefined)
    setInvalid(false)
    setFallback('')
  }

  function submit() {
    let theme
    try { theme = decode(text ?? '') } catch { theme = undefined }
    if (!theme) {
      setInvalid(true)
      input.current?.focus()
      return
    }
    apply(theme)
    close()
  }

  return <>
    <TooltipButton type="button" className="icon" label={t('settings.import')} onClick={() => setText('')}><DownloadIcon /></TooltipButton>
    <TooltipButton type="button" className="icon" label={copied ? t('common.copied') : t('settings.export')} onClick={copy}>
      {copied ? <CheckIcon /> : <CopyIcon />}
    </TooltipButton>
    {(text !== undefined || fallback) && <Dialog title={fallback ? t('settings.export') : t('settings.import')} close={close} initialFocus={input}>
      <form className="work-form panel-edit theme-transfer" onSubmit={event => {event.preventDefault(); if (!fallback) submit()}}>
        <input ref={input} aria-label={t('settings.themeText')} spellCheck={false} autoComplete="off" readOnly={!!fallback}
          value={fallback || text || ''} placeholder={prefix + '{…}'} aria-invalid={invalid}
          onFocus={event => {if (fallback) event.target.select()}}
          onChange={event => {setText(event.target.value); setInvalid(false)}} />
        {invalid && <p className="error" role="alert">{t('settings.profileInvalid')}</p>}
        {fallback ? <p role="alert">{t('settings.copyFailed')}</p> : <div className="dialog-actions">
          <button type="button" className="plain" onClick={close}>{t('common.cancel')}</button>
          <button type="submit" className="primary" disabled={!text?.trim()}>{t('settings.import')}</button>
        </div>}
      </form>
    </Dialog>}
  </>
}
