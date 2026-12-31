import { usePageChange } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { roleLabel, shareRoles, storageKindLabel, storageKindIcon, type ShareTarget } from './share-target'
import { ShareLinksPanel } from './share-links'
import { notifyLibraryChanged } from '@clara/storage/web/library-nodes'
import { useId, useState, type ComponentType } from 'react'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from '../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { accountInitials } from '@clara/account/web/account-identity'
import { TrashIcon } from '../../../web/src/shared/ui/openai-icons'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { SettingsTabs } from '../../../web/src/shared/ui/forms/settings-components'
import { storageApi } from './storage-sharing-data'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import './storage-members.css'

const shareTabs = [{id: 'members', get label() { return t('sharing.manage') }}, {id: 'links', get label() { return t('sharing.links') }}]
type Member = {accountId: string; name: string; email: string; role: string; invited?: boolean}
export function ResourceMembersDialog({target, name, label, icon: Icon, owner, close, changed, list, update, remove}: {
  target: ShareTarget; name: string; label: string; icon: ComponentType; owner: boolean; close: () => void
  changed?: () => void
  list: (signal: AbortSignal) => Promise<{members: Member[]}>
  update: (accountId: string, role: string) => Promise<unknown>
  remove: (accountId: string) => Promise<unknown>
}) {
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(list)
  usePageChange('sharing', () => void refresh(true))
  const [tab, setTab] = useState('members')
  const [acting, setActing] = useState(false)
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const tabsId = useId()

  async function act(change: () => Promise<unknown>) {
    setActing(true)
    try {
      await change()
      await refresh(true)
      changed?.()
    } finally {
      setActing(false)
    }
  }

  const members = <section aria-label={t('sharing.members')}>
    <ul className="sharing-list">{data?.members.filter(member => !member.invited).map(member => {
      const identity = member.email || member.accountId
      const memberName = member.name || identity
      const label = memberName === identity ? memberName : memberName + ' · ' + identity
      return <li className="sharing-member" key={member.accountId}>
        <span className="sharing-member-avatar" aria-hidden="true">{accountInitials(memberName)}</span>
        <div className="sharing-member-name"><strong>{memberName}</strong>{memberName !== identity && <small>{identity}</small>}</div>
        {owner && member.role !== 'owner' ? <>
          <select aria-label={t('sharing.member', { label })} value={member.role} disabled={acting} onChange={event => {
            const role = event.target.value
            void act(() => update(member.accountId, role)).catch(report)
          }}>{shareRoles.map(role => <option value={role} key={role}>{roleLabel[role]}</option>)}</select>
          <TooltipButton type="button" className="icon" label={t('sharing.remove', { label })} disabled={acting}
            onClick={() => setConfirm({
              title: t('sharing.removeMember'), description: t('sharing.removeWarning', { label, name }), danger: true,
              label: t('sharing.removeMember'), run: () => act(() => remove(member.accountId)),
            })}><TrashIcon /></TooltipButton>
        </> : <span>{roleLabel[member.role]}</span>}
      </li>
    })}</ul>
    <PanelStatus busy={busy} error={error} refresh={() => void refresh()} />
  </section>

  return <Dialog title={owner ? t('sharing.share', { label }) : t('sharing.spaceMembers')} close={close} closeDisabled={acting} className="resource-sharing-dialog">
    <p className="sharing-target"><Icon />{name}</p>
    {owner ? <>
      <SettingsTabs id={tabsId} label={t('sharing.settings')} items={shareTabs} value={tab} onChange={setTab} />
      <div role="tabpanel" id={tabsId + '-members-panel'} aria-labelledby={tabsId + '-members-tab'} hidden={tab !== 'members'} tabIndex={0}>
        {members}
      </div>
      <div role="tabpanel" id={tabsId + '-links-panel'} aria-labelledby={tabsId + '-links-tab'} hidden={tab !== 'links'} tabIndex={0}>
        {tab === 'links' && <ShareLinksPanel target={target} changed={changed} />}
      </div>
    </> : members}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </Dialog>
}

type StorageShareTarget = {entryId: string; name: string; kind: string}
export function StorageShareDialog({target, close}: {target: StorageShareTarget; close: () => void}) {
  const key = {entryId: target.entryId}
  return <ResourceMembersDialog target={key} name={target.name} label={storageKindLabel(target.kind)}
    icon={storageKindIcon(target.kind)} owner close={close} changed={target.kind === 'folder' ? notifyLibraryChanged : undefined}
    list={signal => storageApi.listStorageMembers(key, {signal})}
    update={(accountId, role) => storageApi.updateStorageMember({...key, accountId, role})}
    remove={accountId => storageApi.removeStorageMember({...key, accountId})} />
}
