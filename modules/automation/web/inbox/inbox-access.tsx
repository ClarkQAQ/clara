import { rich, t } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState } from 'react'
import { useLimits } from '../../../../web/src/shared/api/limits'
import { api } from '../../../../web/src/shared/api/api'
import { apiURL } from '../../../../web/src/shared/api/requests'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import type { ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { SettingsDisclosureChevron } from '../../../../web/src/shared/ui/forms/settings-components'
import { CheckIcon, CopyIcon, EyeIcon, EyeOffIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'

function CopyField({ label, value, copyLabel }: { label: string; value: string; copyLabel: string }) {
  const input = useRef<HTMLInputElement>(null)
  const [copiedValue, setCopiedValue] = useState('')

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopiedValue(value)
    } catch {
      input.current?.focus()
      input.current?.select()
    }
  }

  const copied = copiedValue === value
  return <div className="automation-copy-field">
    <input aria-label={label} ref={input} readOnly value={value} onFocus={event => event.currentTarget.select()} />
    <button type="button" className="chip" onClick={() => void copy()}>
      {copied ? <CheckIcon /> : <CopyIcon />}{copied ? t('common.copied') : copyLabel}
    </button>
  </div>
}

export function InboxEndpoint({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const [open, setOpen] = useState(false)
  const {inbox_bytes} = useLimits()
  const address = apiURL('/automations/' + encodeURIComponent(automationId) + '/inbox').href
  const example = [
    "curl '" + address + "' \\",
    "  -H 'Authorization: Bearer YOUR_INBOX_TOKEN' \\",
    "  -H 'Content-Type: application/json' \\",
    "  -H 'Idempotency-Key: build-42' \\",
    '  --data \'' + JSON.stringify({ topic: 'ci.build', subject: t('automations.inbox.exampleSubject'), body: t('automations.inbox.exampleBody') }) + '\'',
  ].join('\n')
  return <><div className="automation-meta-row automation-endpoint">
    <span>{t('automations.inbox.address')}</span>
    <div className="automation-address-actions">
      <CopyField label={t('automations.inbox.address')} value={address} copyLabel={t('automations.inbox.copyAddress')} />
      <button type="button" className="automation-disclosure-button" aria-expanded={open} aria-controls="automation-api-help" onClick={() => setOpen(!open)}>
        {t('automations.inbox.api')}<SettingsDisclosureChevron />
      </button>
    </div>
    <div id="automation-api-help" className="automation-api" hidden={!open}>
      <p>{rich('automations.inbox.example', { limit: inbox_bytes, subject: <code>subject</code>, topic: <code>topic</code>, body: <code>body</code> })}</p>
      <pre><code>{example}</code></pre>
      <p>{rich('automations.inbox.response', { id: <code>id</code>, key: <code>Idempotency-Key</code> })}</p>
    </div>
  </div><InboxCredential automationId={automationId} confirm={confirm} /></>
}

function InboxCredential({ automationId, confirm }: { automationId: string; confirm: (action: ConfirmActionOptions) => void }) {
  const report = useErrorReporter()
  const [credential, setCredential] = useState<{ token: string; error?: string }>()
  const [visible, setVisible] = useState(false)
  const [copied, setCopied] = useState(false)
  const reading = useRef<AbortController>(undefined)
  const copyRevision = useRef(0)

  useEffect(() => {
    const request = new AbortController()
    reading.current = request
    void api.getAutomationInboxToken({ automationId }, { signal: request.signal }).then(result => {
      if (!request.signal.aborted) setCredential(result)
    }).catch(reason => {
      if (request.signal.aborted) return
      const error = ConnectError.from(reason).code === Code.FailedPrecondition
        ? t('automations.inbox.unreadable')
        : t('automations.inbox.refreshError')
      setCredential({ token: '', error })
    })
    return () => request.abort()
  }, [automationId])

  function reset() {
    confirm({
      title: t('automations.inbox.resetTitle'),
      description: t('automations.inbox.resetWarning'),
      label: t('automations.inbox.reset'),
      run: async () => {
        const result = await api.rotateAutomationInboxToken({ automationId })
        reading.current?.abort()
        copyRevision.current++
        setCredential(result)
        setVisible(false)
        setCopied(false)
      },
    })
  }

  async function copy(token: string) {
    const revision = ++copyRevision.current
    try {
      await navigator.clipboard.writeText(token)
      if (revision === copyRevision.current) setCopied(true)
    } catch {
      if (revision === copyRevision.current) report(new DisplayError(() => t('automations.inbox.copyFailed')))
    }
  }

  const token = credential?.token
  const placeholder = credential ? credential.error ?? t('automations.inbox.oldToken') : t('automations.inbox.loadingToken')
  return <div className="automation-meta-row automation-token-row">
    <span>{t('automations.inbox.token')}</span>
    <div className="automation-token-actions">
      <div className="automation-token-field">
        <input aria-label={t('automations.inbox.token')} type={visible ? 'text' : 'password'} readOnly autoComplete="off" spellCheck={false}
          value={token ?? ''} placeholder={token ? undefined : placeholder} />
        <TooltipButton className="icon" label={visible ? t('automations.inbox.hide') : t('automations.inbox.show')} disabled={!token}
          onClick={() => setVisible(!visible)}>
          {visible ? <EyeOffIcon /> : <EyeIcon />}
        </TooltipButton>
      </div>
      <button type="button" className="chip" aria-label={t('automations.inbox.copy')} disabled={!token} onClick={() => { if (token) void copy(token) }}>
        {copied ? <CheckIcon /> : <CopyIcon />}{copied ? t('common.copied') : t('automations.inbox.copy')}
      </button>
      <button type="button" className="chip" onClick={event => {
        event.currentTarget.focus({ preventScroll: true })
        reset()
      }}>{t('automations.inbox.reset')}</button>
    </div>
  </div>
}
