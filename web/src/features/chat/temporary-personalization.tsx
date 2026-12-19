import { useId, useState } from 'react'
import { ChevronDownIcon } from '../../shared/ui/openai-icons'
import { SidebarMenu } from '../../shared/ui/sidebar-menu'

const choices = [
  {enabled: true, label: '个性化', description: '自动使用重要记忆、全局指令和技能'},
  {enabled: false, label: '不个性化', description: '跳过重要记忆、全局指令和自动加载的技能，仍可手动选用技能'},
]

export function TemporaryPersonalization({enabled, locked, onSelect}: {
  enabled: boolean
  locked: boolean
  onSelect: (enabled: boolean) => void
}) {
  const id = useId()
  const [menu, setMenu] = useState<{anchor: HTMLButtonElement; open: boolean}>()
  const label = enabled ? '个性化' : '不个性化'

  if (locked) return <span className="temporary-personalization">{label}</span>

  function closeMenu() {
    setMenu(previous => previous?.open ? {...previous, open: false} : previous)
  }

  return <>
    <button type="button" className="temporary-personalization" aria-label={`聊天个性化：${label}`} aria-haspopup="menu"
      aria-expanded={menu?.open ?? false} aria-controls={menu ? id : undefined}
      onClick={event => setMenu({anchor: event.currentTarget, open: !menu?.open})}
      onKeyDown={event => {
        if (event.key !== 'ArrowDown') return
        event.preventDefault()
        setMenu({anchor: event.currentTarget, open: true})
      }}>
      {label}<ChevronDownIcon aria-hidden="true" />
    </button>
    {menu && <SidebarMenu anchor={menu.anchor} id={id} label="聊天个性化" align="end" open={menu.open}
      className="temporary-personalization-menu" close={closeMenu} items={choices.map(choice => ({
        id: choice.enabled ? 'on' : 'off', label: choice.label, description: choice.description, checked: choice.enabled === enabled,
        action: () => {
          closeMenu()
          onSelect(choice.enabled)
          menu.anchor.focus({preventScroll: true})
        },
      }))} />}
  </>
}
