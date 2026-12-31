import { t } from '../../../web/src/shared/i18n'
import { useState } from 'react'
import type { Automation } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { DotsIcon, EditIcon, PauseIcon, PlayIcon, TrashIcon } from '../../../web/src/shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import type { AutomationStore } from './use-automations'

export function AutomationMenu({ item, label, store, edit }: {
  item: Automation; label: string; store: AutomationStore; edit: () => void;
}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement>()

  function action(run: () => void) {
    return () => {
      setAnchor(undefined)
      anchor?.focus({ preventScroll: true })
      run()
    }
  }

  const items: SidebarMenuItem[] = [
    { id: 'toggle', label: item.enabled ? t('common.pause') : t('common.resume'), icon: item.enabled ? <PauseIcon /> : <PlayIcon />, action: action(() => void store.toggle(item)) },
  ]
  if ((item.trigger.case ?? 'cron') === 'cron') {
    items.push({ id: 'run', label: t('automations.runNow'), icon: <PlayIcon />, action: action(() => void store.run(item)) })
  }
  items.push({ id: 'edit', label: t('common.edit'), icon: <EditIcon />, action: action(edit) })
  items.push({ id: 'delete', label: t('common.delete'), icon: <TrashIcon />, danger: true, separated: true, action: action(() => store.remove(item)) })

  return <>
    <TooltipButton className="icon automation-rule-menu" label={label} tooltip={t('automations.options')} aria-haspopup="menu"
      aria-expanded={!!anchor} disabled={store.busy} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}>
      <DotsIcon />
    </TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label={label} items={items} />}
  </>
}
