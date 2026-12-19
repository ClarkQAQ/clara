import { useEffect, useRef, useState } from 'react'
import { mobileNavigation } from './sidebar-resize'

export function useNavigationDrawer(managementOpen: boolean) {
  const [drawer, setDrawer] = useState(false)
  const [sidebar, setSidebar] = useState(true)
  const [mobile, setMobile] = useState(() => matchMedia(mobileNavigation).matches)
  const [railMenu, setRailMenu] = useState<'profile' | 'usage'>()
  const profile = railMenu === 'profile'
  const usageOpen = railMenu === 'usage'
  const [search, setSearch] = useState(false)
  const navButton = useRef<HTMLButtonElement>(null)
  const sidebarButton = useRef<HTMLButtonElement>(null)
  const managementBackButton = useRef<HTMLButtonElement>(null)
  const profileButton = useRef<HTMLButtonElement>(null)
  const profileMenu = useRef<HTMLDivElement>(null)
  const usageButton = useRef<HTMLButtonElement>(null)
  const usageMenu = useRef<HTMLDivElement>(null)

  function openChatSearch() {
    setRailMenu(undefined)
    setSearch(true)
  }

  useEffect(() => {
    const keys = (event: KeyboardEvent) => {
      if (event.defaultPrevented || document.querySelector('dialog[open]')) return
      if (event.key === 'Escape') {
        if (railMenu) {
          event.preventDefault()
          setRailMenu(undefined)
          const trigger = railMenu === 'usage' ? usageButton : profileButton
          trigger.current?.focus({preventScroll:true})
          return
        }
        if (drawer) {
          event.preventDefault()
          closeDrawer()
        }
      }
      if (!managementOpen && !event.isComposing && !event.altKey && !event.shiftKey && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        openChatSearch()
      }
    }
    const narrow=matchMedia(mobileNavigation)
    setMobile(narrow.matches)
    const changeNavigation=(event:MediaQueryListEvent)=>{
      setMobile(event.matches)
      setRailMenu(undefined)
      if (!event.matches) setDrawer(false)
    }
    window.addEventListener('keydown', keys)
    narrow.addEventListener('change',changeNavigation)
    return ()=>{
      window.removeEventListener('keydown',keys)
      narrow.removeEventListener('change',changeNavigation)
    }
  }, [managementOpen, railMenu, drawer])

  useEffect(() => {
    if (!railMenu) return
    const menu = railMenu === 'usage' ? usageMenu : profileMenu
    const trigger = railMenu === 'usage' ? usageButton : profileButton
    const dismissOutside = (event: PointerEvent | FocusEvent) => {
      const target = event.target
      if (target instanceof Node && !menu.current?.contains(target) && !trigger.current?.contains(target)) {
        setRailMenu(undefined)
      }
    }
    document.addEventListener('pointerdown', dismissOutside)
    document.addEventListener('focusin', dismissOutside)
    return () => {
      document.removeEventListener('pointerdown', dismissOutside)
      document.removeEventListener('focusin', dismissOutside)
    }
  }, [railMenu])

  function closeDrawer() {
    setDrawer(false)
    requestAnimationFrame(() => navButton.current?.focus({preventScroll:true}))
  }

  function toggleSidebar() {
    if (matchMedia(mobileNavigation).matches) {
      setRailMenu(undefined)
      if (drawer) closeDrawer()
      else {
        setDrawer(true)
        requestAnimationFrame(() => (managementOpen ? managementBackButton : sidebarButton).current?.focus({preventScroll:true}))
      }
      return
    }
    setSidebar(!sidebar)
    requestAnimationFrame(() => {
      const focus = sidebar ? navButton.current : sidebarButton.current
      focus?.focus({preventScroll:true})
    })
  }

  function toggleRailMenu(menu: 'profile' | 'usage') {
    setRailMenu(current => current === menu ? undefined : menu)
  }

  return {
    drawer, setDrawer, sidebar, mobile, railMenu, setRailMenu, profile, usageOpen, search, setSearch,
    navButton, sidebarButton, managementBackButton, profileButton, profileMenu, usageButton, usageMenu,
    openChatSearch, closeDrawer, toggleSidebar, toggleRailMenu,
  }
}
