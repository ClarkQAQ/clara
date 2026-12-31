import { useCallback, useEffect, useRef, useState } from 'react'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { t } from '../../../web/src/shared/i18n'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { TerminalView, type Action, type Shell } from '@clara/chat/web/terminals/terminal-view'
import '@clara/chat/web/terminals/terminal-panel.css'
import { action } from './api'
import type { Container } from './model'

type Result = {window: string; output: string; next: number; closed: boolean}
const escapes: Record<string, string> = {Escape: '\x1b', Tab: '\t', Up: '\x1b[A', Down: '\x1b[B', Right: '\x1b[C', Left: '\x1b[D'}

function inputKey(key: string) {
  const ctrl = key.startsWith('C-')
  const plain = ctrl ? key.slice(2) : key
  const alt = plain.startsWith('M-')
  const value = alt ? plain.slice(2) : plain
  const code = ctrl && value.length === 1 ? String.fromCharCode(value.toUpperCase().charCodeAt(0) & 31) : escapes[value] ?? value
  return (alt ? '\x1b' : '') + code
}

export default function ContainerTerminal({item, admin, close}: {item: Container; admin: boolean; close: () => void}) {
  const {id} = item
  const report = useErrorReporter()
  const [shell, setShell] = useState<Shell>()
  const [failed, setFailed] = useState(false)
  const interrupt = useRef(() => {})
  const size = useRef({cols: 80, rows: 24})
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    let terminal = ''
    function release() {
      controller.abort()
      if (terminal) void action(admin, 'terminal', id, {op: 'close', window: terminal}).catch(report)
      terminal = ''
    }
    async function open() {
      if (signal.aborted) return
      const result = await action<Result>(admin, 'terminal', id, {op: 'open', cwd: '/', ...size.current}, signal)
      terminal = result.window
      if (signal.aborted) return release()
      setShell({terminal, window: 1, name: '', status: 'running', cwd: '/', running: true,
        opener: '', unread: false, size: 0, ...size.current})
    }
    void Promise.resolve().then(open).catch(error => {
      if (!signal.aborted) {
        report(error)
        setFailed(true)
      }
    })
    window.addEventListener('pagehide', release)
    return () => {
      window.removeEventListener('pagehide', release)
      release()
    }
  }, [admin, id, report])
  const request = useCallback<Action>(async (body, signal) => {
    if (!shell) throw new Error('Terminal is not open')
    if (body.op === 'release') return {...shell, output: '', nextOffset: 0}
    const {text, keys, ...params} = body
    const input = Array.isArray(keys) ? keys.map(inputKey).join('') : text
    const frame = await action<Result>(admin, 'terminal', id, {...params, window: shell.terminal, input}, signal)
    if (body.op === 'resize') size.current = {cols: Number(body.cols), rows: Number(body.rows)}
    return {...shell, ...size.current, control: 'driving', output: frame.output, nextOffset: frame.next, closed: frame.closed}
  }, [shell, admin, id])
  return <Dialog title={item.name + ' · ' + t('container.terminal')} close={close} className="container-terminal">
    <div className="terminal-session">
      {shell ? <TerminalView shell={shell} request={request} report={report} interrupt={interrupt} /> :
        <p role="status">{t(failed ? 'common.loadFailed' : 'chat.terminal.opening')}</p>}
    </div>
  </Dialog>
}
