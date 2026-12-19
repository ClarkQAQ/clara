import { useState } from 'react'
import type { Automation } from '../../rpc/cloud/v1/integrations_pb'
import { DotsIcon, EditIcon, PauseIcon, PlayIcon, TrashIcon } from '../../shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../shared/ui/tooltip'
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
    { id: 'toggle', label: item.enabled ? '暂停' : '继续', icon: item.enabled ? <PauseIcon /> : <PlayIcon />, action: action(() => void store.toggle(item)) },
  ]
  if ((item.trigger.case ?? 'cron') === 'cron') {
    items.push({ id: 'run', label: '立即运行', icon: <PlayIcon />, action: action(() => void store.run(item)) })
  }
  items.push({ id: 'edit', label: '编辑', icon: <EditIcon />, action: action(edit) })
  items.push({ id: 'delete', label: '删除', icon: <TrashIcon />, danger: true, separated: true, action: action(() => store.remove(item)) })

  return <>
    <TooltipButton className="icon automation-rule-menu" label={label} tooltip="任务选项" aria-haspopup="menu"
      aria-expanded={!!anchor} disabled={store.busy} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}>
      <DotsIcon />
    </TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label={label} items={items} />}
  </>
}
