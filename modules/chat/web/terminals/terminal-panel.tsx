import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { useCallback, useEffect, useEffectEvent, useRef, useState } from 'react'
import { CircleStop, RotateCcw } from 'lucide-react'
import { api } from '../../../../web/src/shared/api/api'
import { t } from '../../../../web/src/shared/i18n'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { AsyncSelect, type LoadOptions } from '../../../../web/src/shared/ui/dropdown'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { IconButton } from '../../../../web/src/shared/ui/icon-button'
import { CloseIcon, ComposeIcon, DotsIcon, FolderIcon, PlusIcon, TerminalIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { DevicePreview } from '@clara/connections/web/device-preview'
import { TerminalView, type Action, type Frame, type Shell } from './terminal-view'
import './terminal-panel.css'

type Props = {id: string; target: string; close: () => void; report: (reason: unknown) => void}

function remote(cwd: string) {
  return /^(device|sftp|ssh|container):\/\//i.test(cwd)
}

function TerminalTarget({choose}: {choose: (cwd: string) => void}) {
  const cursor = useRef('')
  const load: LoadOptions = async (query, offset, signal) => {
    const result = await api.searchDevices({query, cursor: offset ? cursor.current : ''}, {signal})
    if (!signal.aborted) cursor.current = result.nextCursor
    const options = result.devices.map(({kind, id, name}) => ({
      value: (kind === 'container' ? 'container://' : kind === 'ssh' ? 'ssh://' : 'device://') + id + '/',
      label: kind === 'container' ? t('container.title') + ' · ' + name : kind === 'ssh' ? 'SSH · ' + name : name,
    }))
    const total = offset + options.length
    return {options, total, nextOffset: result.nextCursor ? total : undefined}
  }
  const label = t('chat.terminal.target')
  return <AsyncSelect sourceKey="terminal" load={load} label={label} placeholder={label} change={item => choose(item.value)} />
}

function TerminalPath({cwd}: {cwd: string}) {
  const match = /^(device|ssh|sftp):\/\/([^/]+)/i.exec(cwd)
  if (!match) return cwd.replace(/^local:\/\//, '')
  const [host, scheme, id] = match
  return <><DevicePreview kind={scheme.toLowerCase() === 'device' ? 'desktop' : 'ssh'} id={id} name={id} trigger={host} />{cwd.slice(host.length)}</>
}

function windowName(shell: Shell) {
  return shell.name || t('chat.terminal.defaultName', {number: shell.window})
}

export default function TerminalPanel({id, target, close, report}: Props) {
  const [actor] = useState(() => crypto.randomUUID())
  const [windows, setWindows] = useState<Shell[]>()
  const [selected, select] = useState(target)
  const [cwd, setCwd] = useState('')
  const [pending, setPending] = useState(false)
  const interrupt = useRef(() => {})
  const [confirm, setConfirm] = useState<Shell>()
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const [dialog, setDialog] = useState<'cwd' | Shell>()
  const input = useRef<HTMLInputElement>(null)
  const activeRow = useRef<HTMLDivElement>(null)
  const [offline, setOffline] = useState(false)
  const active = windows?.find(item => item.terminal === selected) ?? windows?.[0]
  const [lost, setLost] = useState('')
  const reconnecting = offline || active?.status === 'reconnecting' || lost === active?.terminal
  const version = useRef(0)
  const request = useCallback<Action>(async (body, signal) => {
    const actionJson = JSON.stringify({wait: 'none', ...body})
    const exchange = body.op === 'read' || body.op === 'send' || body.op === 'resize'
    const reply = await api.terminalAction({id, actor, actionJson}, {signal}).catch(error => {
      if (exchange && !signal?.aborted) setLost(String(body.window))
      throw error
    })
    const frame = JSON.parse(reply.resultJson) as Frame
    if (!signal?.aborted && exchange) {
      setLost(current => current === frame.terminal ? '' : current)
      setWindows(current => {
        const old = current?.find(item => item.terminal === frame.terminal)
        if (!old || (old.status === frame.status && old.running === frame.running && old.foreground === frame.foreground && old.cwd === frame.cwd)) return current
        return current?.map(item => item === old ? {...frame, name: old.name} : item)
      })
    }
    return frame
  }, [id, actor])

  async function change(op: 'open' | 'close' | 'restart' | 'rename', data: Record<string, unknown> = {}) {
    setPending(true)
    try {
      const result = await request({op, ...data, requestId: crypto.randomUUID()})
      if (result.busy) {
        setConfirm(result)
        return
      }
      version.current++
      if (op === 'close') {
        setWindows(current => current?.filter(item => item.terminal !== result.terminal))
        if (windows?.length === 1) close()
      } else if (op === 'rename') {
        setWindows(current => current?.map(item => item.terminal === result.terminal ? {...item, name: result.name} : item))
      } else {
        setWindows(current => [
          ...(current ?? []).filter(item => item.terminal !== data.window && item.terminal !== result.terminal),
          result,
        ].sort((a, b) => a.window - b.window))
        select(result.terminal)
      }
    } finally { setPending(false) }
  }

  function newTerminal() {
    if (remote(cwd)) void change('open', {cwd}).catch(report)
    else setDialog('cwd')
  }

  const openFirst = useEffectEvent((cwd: string) => change('open', {cwd}).catch(report))
  const refresh = useRef<() => void>(undefined)
  usePageChange(offline ? ['terminals', 'devices', 'containers'] : 'terminals', () => refresh.current?.())
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    let initial = !target
    let reading = false
    let pending = false
    async function load() {
      pending = true
      if (reading) return
      reading = true
      while (pending && !signal.aborted) {
        pending = false
        try {
          const current = version.current
          const result = await request({op: 'list'}, signal)
          if (signal.aborted) return
          if (current !== version.current) continue
          setOffline(false)
          setWindows(result.windows ?? [])
          setCwd(result.cwd)
          const shouldOpen = initial && !result.windows?.length && remote(result.cwd)
          initial = false
          if (shouldOpen) await openFirst(result.cwd)
        } catch { if (!signal.aborted) setOffline(true) }
      }
      reading = false
    }
    refresh.current = load
    void load()
    return () => controller.abort()
  }, [request, target])

  useEffect(() => {
    input.current?.focus()
    input.current?.select()
  }, [dialog])
  useEffect(() => {
    activeRow.current?.scrollIntoView({block: 'nearest'})
  }, [active?.terminal])

  function end(shell: Shell) {
    void change('close', {window: shell.terminal, ifIdle: true}).catch(report)
  }
  function dismissMenu() {
    setMenu(undefined)
    menu?.focus({preventScroll: true})
  }

  return <section className="terminal-panel" aria-label={t('chat.terminal.title')}>
    <div className="terminal-bar">
      <TerminalIcon />
      <strong className={active ? 'terminal-heading' : undefined}>{t('chat.terminal.title')}</strong>
      {active && <select value={active.terminal} disabled={pending} aria-label={t('chat.terminal.title')} onChange={e => select(e.target.value)}>
        {windows?.map(w => <option key={w.terminal} value={w.terminal}>
          {w.unread && w !== active ? '● ' : ''}{windowName(w)}
        </option>)}
      </select>}
      <IconButton label={t('chat.terminal.new')} disabled={pending || !windows} onClick={newTerminal}><PlusIcon /></IconButton>
      <span className="terminal-spacer" />
      {active && remote(active.cwd) && (active.running
        ? <IconButton label={t('chat.terminal.interrupt')} shortcut="Ctrl+C" disabled={pending || reconnecting}
          onClick={() => interrupt.current()}><CircleStop /></IconButton>
        : <IconButton label={t('chat.terminal.restart')} disabled={pending || reconnecting}
          onClick={() => void change('restart', {window: active.terminal}).catch(report)}><RotateCcw /></IconButton>)}
      <IconButton label={t('app.more')} aria-haspopup="menu" aria-expanded={!!menu} disabled={pending || !windows}
        onClick={event => setMenu(menu ? undefined : event.currentTarget)}><DotsIcon /></IconButton>
      <IconButton label={t('chat.terminal.hide')} onClick={close}><CloseIcon /></IconButton>
      {menu && <SidebarMenu anchor={menu} close={() => setMenu(undefined)} label={t('chat.terminal.title')} align="end" preferAbove items={[
        {id: 'rename', label: t('common.rename'), icon: <ComposeIcon />, disabled: !active, action: () => {dismissMenu(); setDialog(active)}},
        {id: 'cwd', label: t('chat.terminal.newIn'), icon: <FolderIcon />, action: () => {dismissMenu(); setDialog('cwd')}},
        {id: 'close', label: t('chat.terminal.end'), icon: <TrashIcon />, danger: true, separated: true, disabled: !active,
          action: () => {dismissMenu(); if (active) end(active)}},
      ]} />}
    </div>
    <div className="terminal-body">
      <div className="terminal-session">
        {active ? <TerminalView key={active.terminal} shell={active} reconnecting={reconnecting} request={request} report={report} interrupt={interrupt} />
          : !offline && !pending && windows ? <div className="terminal-target">
            <TerminalTarget choose={cwd => void change('open', {cwd}).catch(report)} />
          </div> : <small role="status">{offline ? t('chat.terminal.reconnecting') : (pending || !windows) && t('chat.terminal.opening')}</small>}
      </div>
      {active && <div className="terminal-windows">
        {windows?.map(w => <div key={w.terminal} ref={w === active ? activeRow : null} className="terminal-window" data-active={w === active || undefined}>
          <button type="button" aria-pressed={w === active} title={windowName(w)} disabled={pending}
            onClick={() => select(w.terminal)} onDoubleClick={() => setDialog(w)}>
            <TerminalIcon /><span>{windowName(w)}</span>{w.unread && w !== active && <i />}
          </button>
          <IconButton label={t('connections.terminalClose', {name: windowName(w)})} disabled={pending} onClick={() => end(w)}><CloseIcon /></IconButton>
        </div>)}
      </div>}
    </div>
    {active && <div className="terminal-path" data-device={/^(device|sftp|ssh):/.test(active.cwd) || undefined}>
      {active.opener === 'agent' && 'Agent · '}<TerminalPath cwd={active.cwd} />
      {!reconnecting && active.foreground && ' · ' + active.foreground}
      {!reconnecting && active.running && ' · ' + t('common.state.running')}
    </div>}
    {dialog === 'cwd' ? <EditDialog title={t('chat.terminal.newIn')} close={() => setDialog(undefined)} submit={t('common.open')}
      save={data => change('open', {cwd: field(data, 'cwd')})}>
      <TerminalTarget choose={path => {
        if (!input.current) return
        input.current.value = path
        input.current.focus()
      }} />
      <label>{t('chat.terminal.cwd')}<input ref={input} name="cwd" required defaultValue={remote(cwd) ? cwd : ''}
        pattern={remote(cwd) ? undefined : "(device|ssh|sftp|container)://.+"} placeholder="container://…/ · device://…/ · ssh://…/" /></label>
    </EditDialog> : dialog && <EditDialog title={t('chat.terminal.rename')} close={() => setDialog(undefined)}
      save={data => change('rename', {window: dialog.terminal, name: field(data, 'name')})}>
      <input ref={input} name="name" aria-label={t('common.name')} defaultValue={dialog.name}
        placeholder={t('chat.terminal.defaultName', {number: dialog.window})} />
    </EditDialog>}
    {confirm && <ConfirmAction close={() => setConfirm(undefined)} action={{
      title: t('connections.terminalClose', {name: windowName(confirm)}), label: t('chat.terminal.end'), danger: true,
      description: confirm.status === 'reconnecting' ? t('connections.offlineClose') : confirm.foreground
        ? t('chat.terminal.stopProgram', {program: confirm.foreground})
        : t('chat.terminal.unknownProgram'),
      run: () => change('close', {window: confirm.terminal}),
    }} />}
  </section>
}
