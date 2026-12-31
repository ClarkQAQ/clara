import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { ArrowDown, ArrowLeft, ArrowRight, ArrowUp, Clipboard } from 'lucide-react'
import { t } from '../../../../web/src/shared/i18n'
import '@xterm/xterm/css/xterm.css'

export type Shell = {
  window: number
  terminal: string
  name: string
  status: string
  cwd: string
  running: boolean
  foreground?: string
  foregroundUnknown?: boolean
  opener: string
  unread: boolean
  exitCode?: number
  size: number
  cols: number
  rows: number
}

export type Frame = Shell & {
  output: string
  nextOffset: number
  windows?: Shell[]
  busy?: boolean
  closed?: boolean
  control?: 'available' | 'driving' | 'following'
}
export type Action = (body: Record<string, unknown>, signal?: AbortSignal) => Promise<Frame>

type TerminalViewProps = {
  shell: Shell
  reconnecting?: boolean
  request: Action
  report: (reason: unknown) => void
  interrupt: RefObject<() => void>
}

export function TerminalView({shell, reconnecting = false, request, report, interrupt}: TerminalViewProps) {
  const container = useRef<HTMLDivElement>(null)
  const press = useRef<(key: string) => void>(() => {})
  const paste = useRef<(text: string) => void>(() => {})
  const [modifiers, setModifiers] = useState({ctrl: false, alt: false})
  const held = useRef(modifiers)
  const [readFailed, setReadFailed] = useState(false)
  const disconnected = reconnecting || readFailed || shell.status === 'reconnecting'
  const blocked = useRef(disconnected)
  const generation = useRef(0)
  const screen = useRef<Terminal>(null)
  const [ended, setEnded] = useState(false)
  const {terminal, running} = shell
  function hold(next: typeof modifiers) {
    held.current = next
    setModifiers(next)
  }
  function blockInput(value: boolean) {
    if (value && !blocked.current) {
      generation.current++
      hold({ctrl: false, alt: false})
    }
    blocked.current = value
    if (screen.current) screen.current.options.disableStdin = value || !running || ended
  }
  useLayoutEffect(() => blockInput(disconnected), [disconnected, running, ended])
  useEffect(() => {
    const host = container.current!
    const controller = new AbortController()
    const {signal} = controller
    const colors = () => {
      const style = getComputedStyle(host)
      const color = (name: string) => style.getPropertyValue('--' + name).trim()
      return {background: color('base'), foreground: color('foreground'), cursor: color('foreground')}
    }
    const term = new Terminal({
      cursorBlink: true, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
      fontSize: parseFloat(getComputedStyle(host).fontSize), theme: colors(),
      disableStdin: !running || blocked.current, scrollback: Math.max(1000, shell.size),
      cols: shell.cols, rows: shell.rows,
    })
    screen.current = term
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(host)
    let ended = false
    setEnded(false)
    let offset = 0
    let timer = 0
    let control: Frame['control']
    let resizing = false
    let chain = Promise.resolve()
    function enqueue(task: () => Promise<void>) {
      chain = chain.then(async () => { if (!signal.aborted) await task() })
        .catch(reason => {
          if (signal.aborted) return
          blockInput(true)
          setReadFailed(true)
          report(reason)
        })
    }
    function adapt(frame: Pick<Frame, 'control' | 'cols' | 'rows'>) {
      if (signal.aborted || blocked.current) return
      control = frame.control
      if (control === 'following' || !running) {
        if (term.cols !== frame.cols || term.rows !== frame.rows) term.resize(frame.cols, frame.rows)
        return
      }
      const size = fit.proposeDimensions()
      if (resizing || !size || !host.clientWidth || !host.clientHeight) return
      if (control === 'driving' && size.cols === frame.cols && size.rows === frame.rows) return
      resizing = true
      const current = generation.current
      enqueue(async () => {
        try {
          if (blocked.current || current !== generation.current || control === 'following') return
          fit.fit()
          const resized = await request({op: 'resize', window: terminal, follow: true, cols: term.cols, rows: term.rows}, signal)
          adapt(resized)
        } finally { resizing = false }
      })
    }
    function display(frame: Frame) {
      if (signal.aborted) return
      if (frame.status === 'reconnecting') blockInput(true)
      adapt(frame)
      if (frame.output) {
        if (frame.size > (term.options.scrollback ?? 0)) term.options.scrollback = frame.size
        term.write(frame.output)
      }
      if (frame.closed && frame.nextOffset === offset) {
        ended = true
        setEnded(true)
        term.options.disableStdin = true
      }
      offset = frame.nextOffset
    }
    function read() {
      enqueue(async () => {
        try {
          const frame = await request({op: 'read', window: terminal, offset}, signal)
          if (signal.aborted) return
          setReadFailed(false)
          display(frame)
        } catch {
          if (signal.aborted) return
          blockInput(true)
          setReadFailed(true)
        }
        if (running && !ended && !signal.aborted) timer = window.setTimeout(read, document.hidden ? 1500 : 250)
      })
    }
    function send(input: {text: string} | {keys: string[]}) {
      if (!running || ended || blocked.current) return
      const current = generation.current
      enqueue(async () => {
        if (ended || blocked.current || current !== generation.current) return
        fit.fit()
        const data = {op: 'send', window: terminal, requestId: crypto.randomUUID(), ...input, offset, cols: term.cols, rows: term.rows}
        display(await request(data, signal))
      })
      term.focus()
    }
    function sendKey(key: string) {
      const {ctrl, alt} = held.current
      hold({ctrl: false, alt: false})
      send({keys: [(ctrl ? 'C-' : '') + (alt ? 'M-' : '') + key]})
    }
    press.current = sendKey
    paste.current = text => term.paste(text)
    interrupt.current = () => {
      hold({ctrl: false, alt: false})
      send({keys: ['C-c']})
    }
    const data = term.onData(text => {
      if ((held.current.alt || held.current.ctrl) && [...text].length === 1) sendKey(text)
      else send({text})
    })
    const resize = new ResizeObserver(() => {
      if (running && control === 'driving') adapt({control, cols: term.cols, rows: term.rows})
    })
    resize.observe(host)
    const theme = new MutationObserver(() => { term.options.theme = colors() })
    theme.observe(document.documentElement, {attributes: true})
    function release() {
      if (control === 'driving') void request({op: 'release', window: terminal}).catch(() => {})
    }
    window.addEventListener('pagehide', release)
    read()
    term.focus()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
      resize.disconnect()
      theme.disconnect()
      data.dispose()
      screen.current = null
      term.dispose()
      window.removeEventListener('pagehide', release)
      release()
    }
  }, [terminal, request, running, report, interrupt])

  async function pasteClipboard() {
    const current = generation.current
    const text = await navigator.clipboard.readText()
    if (screen.current && !blocked.current && generation.current === current) paste.current(text)
  }
  function status() {
    if (ended) return t('chat.terminal.ended')
    if (disconnected) return t('chat.terminal.reconnecting')
    if (shell.status === 'interrupted') return t('chat.terminal.interrupted')
    if (shell.status === 'opening') return t('chat.terminal.opening')
    if (shell.exitCode === undefined) return t('chat.terminal.ended')
    return t('chat.terminal.exited', {code: String(shell.exitCode)})
  }
  return <>
    <div className="terminal-screen" ref={container} />
    {(ended || disconnected || shell.status !== 'running') && <small role="status">{status()}</small>}
    {running && !ended && !disconnected && <div className="terminal-keys" role="toolbar" aria-label={t('chat.terminal.keys')} onPointerDown={event => event.preventDefault()}>
      <button type="button" aria-pressed={modifiers.ctrl} onClick={() => hold({...modifiers, ctrl: !modifiers.ctrl})}>Ctrl</button>
      <button type="button" aria-pressed={modifiers.alt} onClick={() => hold({...modifiers, alt: !modifiers.alt})}>Alt</button>
      <button type="button" onClick={() => press.current('Escape')}>Esc</button>
      <button type="button" onClick={() => press.current('Tab')}>Tab</button>
      <button type="button" aria-label={t('chat.terminal.paste')} onClick={() => void pasteClipboard().catch(report)}><Clipboard /></button>
      {[ArrowLeft, ArrowUp, ArrowDown, ArrowRight].map((Icon, i) =>
        <button key={i} type="button" aria-label={['←', '↑', '↓', '→'][i]} onClick={() => press.current(['Left', 'Up', 'Down', 'Right'][i])}><Icon /></button>)}
    </div>}
  </>
}
