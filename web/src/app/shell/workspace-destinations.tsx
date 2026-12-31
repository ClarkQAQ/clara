import { destinations as moduleDestinations } from './module-pages'
import { t } from '../../shared/i18n'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import {
  ArrowDown,
  ArrowUp,
  CalendarCheck,
  Folder,
  GripVertical,
  Grid2X2,
  Settings2,
  type LucideIcon,
} from 'lucide-react'
import { Checkbox } from '../../shared/ui/checkbox'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { SidebarMenu } from '../../shared/ui/sidebar-menu'
import { sidebarDestinations, type Destination } from './sidebar-destination-preferences'
import { useErrorReporter } from '../../shared/errors/error-provider'
import './workspace-destinations.css'

const destinations = (): Record<Destination, readonly [string, LucideIcon]> => ({
  files: [t('app.library'), Folder],
  ...Object.fromEntries(Object.entries(moduleDestinations).map(([id, item]) => [id, [item.label(), item.icon] as const])),
  schedule: [t('app.automations'), CalendarCheck],
})

export function WorkspaceDestinations({ active, choose, visible }: {
  active?: string
  choose: (id: Destination) => void
  visible: boolean
}) {
  const itemsById = destinations()
  const { sidebar, setSidebar, ready } = usePreferences()
  const report = useErrorReporter()
  const headingId = useId()
  const nav = useRef<HTMLElement>(null)
  const moreButton = useRef<HTMLButtonElement>(null)
  const firstCheckbox = useRef<HTMLInputElement>(null)
  const [anchor, setAnchor] = useState<HTMLButtonElement>()
  const [draft, setDraft] = useState<ReturnType<typeof sidebarDestinations>>()
  const [reorder, setReorder] = useState<{ id: Destination; anchor: HTMLButtonElement }>()
  const [drag, setDrag] = useState<Destination>()
  const [busy, setBusy] = useState(false)
  const { order, hidden } = sidebarDestinations(sidebar.destinationOrder, sidebar.hiddenDestinations)
  const editing = !!draft

  function closeCustomization(restoreFocus: boolean) {
    setDraft(undefined)
    setReorder(undefined)
    setDrag(undefined)
    if (restoreFocus) requestAnimationFrame(() => moreButton.current?.focus({ preventScroll: true }))
  }

  useLayoutEffect(() => {
    if (!visible) {
      setAnchor(undefined)
      if (!busy) closeCustomization(false)
      return
    }
    if (!editing) return
    function outside(event: MouseEvent) {
      if (!busy && !nav.current?.contains(event.target as Node)) closeCustomization(false)
    }
    document.addEventListener('click', outside, true)
    return () => document.removeEventListener('click', outside, true)
  }, [busy, editing, visible])

  useLayoutEffect(() => {
    if (editing && visible) firstCheckbox.current?.focus({ preventScroll: true })
  }, [editing, visible])

  function move(id: Destination, to: number) {
    setDraft(previous => {
      if (!previous) return previous
      const order = previous.order.filter(key => key !== id)
      order.splice(to, 0, id)
      return { ...previous, order }
    })
  }

  async function save() {
    if (!draft || busy) return
    setBusy(true)
    try {
      await setSidebar({ ...sidebar, destinationOrder: draft.order, hiddenDestinations: draft.hidden })
      closeCustomization(true)
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  function moveFromMenu(to: number) {
    if (!reorder) return
    move(reorder.id, to)
    setReorder(undefined)
    requestAnimationFrame(() => reorder.anchor.focus({ preventScroll: true }))
  }

  const reorderIndex = reorder && draft ? draft.order.indexOf(reorder.id) : -1
  return <nav ref={nav} className="workspace-destinations" aria-label={t('app.workspace')}>
    {draft ? (
      <section className="workspace-destinations-editor" aria-labelledby={headingId} aria-busy={busy}
        onKeyDown={event => {
          if (!busy && event.key === 'Escape') {
            event.preventDefault()
            event.stopPropagation()
            closeCustomization(true)
          }
        }}>
        <header>
          <h2 id={headingId}>{t('app.customize')}</h2>
          <button type="button" className="destination-save" disabled={busy} onClick={() => void save()}>
            {busy ? t('app.saving') : t('app.done')}
          </button>
        </header>
        <ul className="destination-order">
          {draft.order.map((id, index) => {
            const [label, Icon] = itemsById[id]
            return <li key={id} data-dragging={drag === id || undefined}
              onDragOver={event => {
                if (!busy && drag && drag !== id) {
                  event.preventDefault()
                  event.dataTransfer.dropEffect = 'move'
                }
              }}
              onDrop={event => {
                if (busy || !drag || drag === id) return
                event.preventDefault()
                move(drag, index)
                setDrag(undefined)
              }}>
              <label>
                <Checkbox round className="destination-check" ref={index === 0 ? firstCheckbox : undefined} disabled={busy}
                  checked={!draft.hidden.includes(id)} onChange={event => {
                    const checked = event.currentTarget.checked
                    setDraft(previous => previous && ({
                      ...previous,
                      hidden: checked ? previous.hidden.filter(key => key !== id) : [...previous.hidden, id],
                    }))
                  }} />
                <Icon className="destination-icon" aria-hidden="true" />
                <span className="destination-label">{label}</span>
              </label>
              <button type="button" className="icon destination-drag-handle" aria-label={t('app.reorder', { label })}
                aria-haspopup="menu" aria-expanded={reorder?.id === id} disabled={busy} draggable={!busy}
                onClick={event => setReorder(reorder?.id === id ? undefined : { id, anchor: event.currentTarget })}
                onDragStart={event => {
                  event.dataTransfer.setData('text/plain', id)
                  event.dataTransfer.effectAllowed = 'move'
                  setReorder(undefined)
                  setDrag(id)
                }} onDragEnd={() => setDrag(undefined)}>
                <GripVertical aria-hidden="true" />
              </button>
            </li>
          })}
        </ul>
        {reorder && reorderIndex !== -1 && (
          <SidebarMenu anchor={reorder.anchor} label={t('app.reorder', { label: itemsById[reorder.id][0] })}
            align="end" compact clipWithin=".conversation-navigation" portal={nav.current ?? undefined}
            close={() => setReorder(undefined)}
            items={[
              { id: 'up', label: t('app.moveUp'), icon: <ArrowUp />, disabled: reorderIndex === 0,
                action: () => moveFromMenu(reorderIndex - 1) },
              { id: 'down', label: t('app.moveDown'), icon: <ArrowDown />, disabled: reorderIndex === draft.order.length - 1,
                action: () => moveFromMenu(reorderIndex + 1) },
            ]} />
        )}
      </section>
    ) : <>
      {order.filter(id => !hidden.includes(id)).map(id => {
        const [label, Icon] = itemsById[id]
        return <button key={id} type="button" className={'nav-row' + (active === id ? ' selected' : '')}
          aria-current={active === id ? 'page' : undefined} onClick={() => choose(id)}>
          <Icon aria-hidden="true" />
          {label}
        </button>
      })}
      <button ref={moreButton} type="button" className={'nav-row' + (anchor ? ' selected' : '')}
        aria-haspopup="menu" aria-expanded={!!anchor} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}>
        <Grid2X2 aria-hidden="true" />
        {t('app.more')}
      </button>
      {anchor && (
        <SidebarMenu anchor={anchor} label={t('app.more')} preferSide clipWithin=".conversation-navigation"
          close={() => setAnchor(undefined)}
          items={[
            ...order.filter(id => hidden.includes(id)).map(id => {
              const [label, Icon] = itemsById[id]
              return { id, label, icon: <Icon aria-hidden="true" />, action: () => { setAnchor(undefined); choose(id) } }
            }),
            { id: 'customize', label: t('app.customize'), icon: <Settings2 aria-hidden="true" />, disabled: !ready,
              separated: hidden.length > 0, action: () => { setDraft({ order, hidden }); setAnchor(undefined) } },
          ]} />
      )}
    </>}
  </nav>
}
