import { t } from '../../../web/src/shared/i18n'
import { useId, useState } from 'react'
import { ChevronDownIcon } from '../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../web/src/shared/ui/sidebar-menu'

const choices = [
  {enabled: true, label: 'chat.personalization.on', description: 'chat.personalization.onHint'},
  {enabled: false, label: 'chat.personalization.off', description: 'chat.personalization.offHint'},
] as const

export function TemporaryPersonalization({enabled, locked, onSelect}: {
  enabled: boolean
  locked: boolean
  onSelect: (enabled: boolean) => void
}) {
  const id = useId()
  const [menu, setMenu] = useState<{anchor: HTMLButtonElement; open: boolean}>()
  const label = enabled ? t('chat.personalization.on') : t('chat.personalization.off')

  if (locked) return <span className="temporary-personalization">{label}</span>

  function closeMenu() {
    setMenu(previous => previous?.open ? {...previous, open: false} : previous)
  }

  return <>
    <button type="button" className="temporary-personalization" aria-label={t('chat.personalization.value', { label })} aria-haspopup="menu"
      aria-expanded={menu?.open ?? false} aria-controls={menu ? id : undefined}
      onClick={event => setMenu({anchor: event.currentTarget, open: !menu?.open})}
      onKeyDown={event => {
        if (event.key !== 'ArrowDown') return
        event.preventDefault()
        setMenu({anchor: event.currentTarget, open: true})
      }}>
      {label}<ChevronDownIcon aria-hidden="true" />
    </button>
    {menu && <SidebarMenu anchor={menu.anchor} id={id} label={t('chat.personalization.title')} align="end" open={menu.open}
      className="temporary-personalization-menu" close={closeMenu} items={choices.map(choice => ({
        id: choice.enabled ? 'on' : 'off', label: t(choice.label), description: t(choice.description), checked: choice.enabled === enabled,
        action: () => {
          closeMenu()
          onSelect(choice.enabled)
          menu.anchor.focus({preventScroll: true})
        },
      }))} />}
  </>
}
