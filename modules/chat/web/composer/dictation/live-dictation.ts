import { t } from '../../../../../web/src/shared/i18n'
import { sessionToken } from '@clara/account/web/browser-session'
import { refreshLimits } from '../../../../../web/src/shared/api/limits'
import { apiURL } from '../../../../../web/src/shared/api/requests'
import { DisplayError, reasonMessage } from '../../../../../web/src/shared/errors/errors'

export function writePCM(view: DataView, samples: Float32Array) {
  for (let i = 0; i < samples.length; i++) {
    const value = Math.max(-1, Math.min(1, samples[i]))
    view.setInt16(i * 2, Math.round(value * (value < 0 ? 32768 : 32767)), true)
  }
}

type LiveEvents = {
  preview: (text: string) => void
  failed: (error: unknown, completed?: string) => void
}

export function liveDictation(signal: AbortSignal, events: LiveEvents, blocks: Float32Array[]) {
  let socket: WebSocket | undefined
  let ready = false
  let submitted = false
  let accepted = false
  let stopped = false
  let closed = false
  let completed = ''
  let segment = ''
  let resolve: (text?: string) => void
  const result = new Promise<string | undefined>(done => { resolve = done })

  function close(text?: string) {
    if (closed) return
    closed = true
    signal.removeEventListener('abort', cancel)
    socket?.close()
    resolve(text)
  }

  function cancel() { close() }

  function fail(reason = '') {
    if (closed) return
    close()
    events.failed(new DisplayError(() => reasonMessage(reason) ?? t('chat.dictation.liveInterrupted')), completed)
  }

  function send(block: Float32Array) {
    if (socket?.readyState !== WebSocket.OPEN) return
    const pcm = new DataView(new ArrayBuffer(block.length * 2))
    writePCM(pcm, block)
    socket.send(pcm)
    submitted = true
  }

  function receive({data}: MessageEvent<string>) {
    if (closed) return
    try {
      const {type, text = '', reason} = JSON.parse(data)
      switch (type) {
        case 'ready':
          if (ready) return fail()
          ready = true
          blocks.forEach(send)
          if (stopped) socket?.send('stop')
          break
        case 'accepted':
          accepted = true
          blocks.length = 0
          break
        case 'offline':
          if (accepted) fail()
          else close()
          break
        case 'partial':
          events.preview(completed + text)
          break
        case 'delta':
          segment += text
          events.preview(completed + segment)
          break
        case 'done':
          completed += text
          segment = ''
          events.preview(completed)
          break
        case 'finish':
          close(completed)
          break
        case 'error':
          fail(reason)
          break
      }
    } catch {
      fail()
    }
  }

  signal.addEventListener('abort', cancel, {once: true})
  void refreshLimits(signal).then(enabled => {
    if (closed || !enabled) return close()
    const url = apiURL('/asr/live')
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    socket = new WebSocket(url)
    socket.onopen = () => socket?.send(JSON.stringify({token: sessionToken()}))
    socket.onmessage = receive
    socket.onclose = () => submitted ? fail() : close()
  }).catch(cancel)

  return {
    push(block: Float32Array) {
      // Keep the original audio for offline recognition until the upstream accepts it.
      if (!accepted) blocks.push(block)
      if (ready && !closed) send(block)
    },
    finish() {
      stopped = true
      if (ready && !closed) socket?.send('stop')
      return result
    },
  }
}
