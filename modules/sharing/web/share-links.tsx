import { usePageChange } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { roleLabel, shareRoles, type ShareTarget } from './share-target'
import { useState, type FormEvent } from 'react'
import { accountLocalInput, formatAccountTime, parseAccountLocalTime, shortDateTime } from '../../../web/src/shared/lib/account-time'
import { DateTimePicker } from '../../../web/src/shared/ui/date/date-time-picker'
import { ConfirmAction, Dialog } from '../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { EditIcon, LinkIcon, TrashIcon } from '../../../web/src/shared/ui/openai-icons'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import type { ShareLink, ShareLinkOptions } from '../../../web/src/rpc/cloud/v1/sharing_pb'
import { StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { shareInviteURL, sharingApi } from './sharing-api'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'

const linkStatusLabel: Record<string, string> = {get active() { return t('sharing.active') }, get expired() { return t('sharing.expired') }, get revoked() { return t('sharing.revoked') }, get exhausted() { return t('sharing.full') }}
type LinkOptions = Pick<ShareLinkOptions, 'role' | 'maxAccounts' | 'expiresAt'>
export function ShareLinksPanel({target, changed}: {target: ShareTarget; changed?: () => void}) {
  const {timezone} = usePreferences()
  const {data, busy, error, refresh} = usePanel(signal => sharingApi.listShareLinks(target, {signal}))
  usePageChange('sharing', () => void refresh(true))
  const [editing, setEditing] = useState<ShareLink | 'new'>()
  const [revoking, setRevoking] = useState<ShareLink>()
  const links = data?.links ?? []

  async function save(options: LinkOptions) {
    const link = editing && editing !== 'new'
      ? await sharingApi.updateShareLink({target, linkId: editing.id, options})
      : await sharingApi.createShareLink({target, options})
    changed?.()
    void refresh(true)
    return link
  }

  return <>
    <div className="sharing-panel-actions">
      <button type="button" className="primary" onClick={() => setEditing('new')}>{t('sharing.newLink')}</button>
    </div>
    <PanelStatus busy={busy} error={error} refresh={() => void refresh()} />
    {!busy && !error && !links.length && <p className="subtle">{t('sharing.emptyLinks')}</p>}
    {!error && <ul className="sharing-list">
      {links.map(link => {
        const url = link.status === 'active' && link.token ? shareInviteURL(link.token) : undefined
        const immutable = link.status === 'revoked'
        return <li className="sharing-link" key={link.id}>
          <div className="sharing-link-info">
            <div className="sharing-link-title">
              <strong>{roleLabel[link.role]}</strong>
              <StatusLabel tone={link.status === 'active' ? 'success' : 'neutral'}>{linkStatusLabel[link.status]}</StatusLabel>
            </div>
            <small>{[
              link.token && '…' + link.token.slice(-8),
              link.expiresAt ? t('sharing.expiry', { time: formatAccountTime(link.expiresAt, timezone, shortDateTime) }) : link.status === 'active' && t('sharing.noExpiry'),
              link.maxAccounts ? t('sharing.limited', { used: link.usedAccounts, limit: link.maxAccounts }) : t('sharing.accepted', { count: link.usedAccounts }),
            ].filter(Boolean).join(' · ')}</small>
          </div>
          {!immutable && <div className="sharing-link-actions">
            {url && <CopyShareLinkButton url={url} />}
            <TooltipButton type="button" className="icon" label={t('sharing.editLink')} onClick={() => setEditing(link)}><EditIcon /></TooltipButton>
            <TooltipButton type="button" className="icon" label={t('sharing.revoke')} onClick={() => setRevoking(link)}><TrashIcon /></TooltipButton>
          </div>}
        </li>
      })}
    </ul>}
    {editing && <ShareLinkEditor link={editing === 'new' ? undefined : editing} save={save} close={() => setEditing(undefined)} />}
    {revoking && <ConfirmAction close={() => setRevoking(undefined)} action={{
      title: t('sharing.revokeTitle'), label: t('sharing.revoke'), danger: true,
      description: t('sharing.revokeWarning'),
      run: async () => {
        await sharingApi.revokeShareLink({target, linkId: revoking.id})
        changed?.()
        await refresh(true)
      },
    }} />}
  </>
}

function CopyShareLinkButton({url}: {url: string}) {
  const [copied, setCopied] = useState(false)
  const [manualCopy, setManualCopy] = useState(false)
  async function copy() {
    try {
      await navigator.clipboard.writeText(url)
      setCopied(true)
    } catch {
      setManualCopy(true)
    }
  }

  return <>
    <button type="button" className="chip sharing-copy-button" onClick={() => void copy()}>
      <LinkIcon /><span aria-live="polite">{copied ? t('common.copied') : t('sharing.copy')}</span>
    </button>
    {manualCopy && <Dialog title={t('sharing.copyLink')} close={() => setManualCopy(false)}>
      <div className="work-form"><ShareLinkAddress url={url} /></div>
    </Dialog>}
  </>
}

function ShareLinkAddress({url}: {url: string}) {
  return <label>{t('sharing.links')}<input value={url} readOnly onFocus={event => event.currentTarget.select()} /></label>
}

function ShareLinkEditor({link, save, close}: {
  link?: ShareLink; save: (options: LinkOptions) => Promise<ShareLink>; close: () => void
}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [busy, setBusy] = useState(false)
  const [createdURL, setCreatedURL] = useState('')
  const [initialExpiry] = useState(() => {
    const expiresAt = link ? link.expiresAt : Date.now() + 7 * 24 * 60 * 60 * 1000
    return expiresAt ? accountLocalInput(expiresAt, timezone) : ''
  })
  const initialLimit = link ? link.maxAccounts : 1n

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    try {
      const fields = new FormData(event.currentTarget)
      const role = String(fields.get('role'))
      const limit = String(fields.get('maxAccounts'))
      const expires = String(fields.get('expiresAt'))
      if (limit && (!/^\d+$/.test(limit) || BigInt(limit) > 9_223_372_036_854_775_807n)) {
        throw new DisplayError(() => t('sharing.invalidLimit'))
      }
      const maxAccounts = limit ? BigInt(limit) : 0n
      const expiresAt = expires ? parseAccountLocalTime(expires, timezone, link?.expiresAt || undefined) : 0n
      const result = await save({role, maxAccounts, expiresAt})
      if (link) close()
      else setCreatedURL(shareInviteURL(result.token))
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title={createdURL ? t('sharing.created') : link ? t('sharing.edit') : t('sharing.newLink')}
    close={close} closeDisabled={busy}>
    {createdURL ? <div className="work-form">
      <ShareLinkAddress url={createdURL} />
      <div className="dialog-actions"><CopyShareLinkButton url={createdURL} /><button type="button" className="primary" onClick={close}>{t('app.done')}</button></div>
    </div> : <form className="work-form" onSubmit={event => void submit(event)}>
      <label>{t('sharing.access')}<select name="role" disabled={busy} defaultValue={link?.role ?? 'viewer'}>
        {shareRoles.map(role => <option value={role} key={role}>{roleLabel[role]}</option>)}
      </select></label>
      <label>{t('sharing.limit')}<input name="maxAccounts" type="number" min="1" step="1" placeholder={t('sharing.unlimited')}
        defaultValue={initialLimit ? String(initialLimit) : ''} disabled={busy} /></label>
      <DateTimePicker mode="date-time" label={t('sharing.optionalExpiry')} name="expiresAt" timezone={timezone}
        defaultValue={initialExpiry} disabled={busy} />
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={close} disabled={busy}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy}>{busy ? t('common.saving') : link ? t('common.save') : t('sharing.create')}</button>
      </div>
    </form>}
  </Dialog>
}
