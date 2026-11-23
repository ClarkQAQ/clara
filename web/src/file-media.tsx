import { useEffect, useRef, useState, type CSSProperties, type SyntheticEvent } from 'react'
import { Pause, Play } from 'lucide-react'
import { prepareFilePreview, type FilePreviewGrant } from './api'
import type { MediaPreviewKind, PreviewFile } from './file-preview-types'
import { mediaTime, waveformPeaks } from './file-waveform'
import { formatBytes } from './workspace'

const waveformBars = 80
const waveformMaxBytes = 8 * 1024 * 1024
const waveformMaxSeconds = 5 * 60

function AudioPlayer({ file, grant, onError, onMetadata, onActivity }: {
  file: PreviewFile; grant: FilePreviewGrant; onError: (event: SyntheticEvent<HTMLMediaElement>) => void
  onMetadata: (event: SyntheticEvent<HTMLMediaElement>) => void
  onActivity: (event: SyntheticEvent<HTMLMediaElement>) => void
}) {
  const audio = useRef<HTMLAudioElement>(null)
  const [duration, setDuration] = useState(0)
  const [current, setCurrent] = useState(0)
  const [playing, setPlaying] = useState(false)
  const [started, setStarted] = useState(false)
  const [peaks, setPeaks] = useState<number[]>()
  const waveformRevision = useRef<string>(undefined)
  const {url, size, revision} = grant

  useEffect(() => {
    if (waveformRevision.current === revision || !size || size > waveformMaxBytes || !duration || duration > waveformMaxSeconds ||
      typeof OfflineAudioContext === 'undefined') return
    const request = new AbortController()
    void (async () => {
      const response = await fetch(url, {signal: request.signal, credentials: 'omit'})
      if (!response.ok) return
      const bytes = await response.arrayBuffer()
      if (request.signal.aborted || bytes.byteLength > waveformMaxBytes) return
      const decoded = await new OfflineAudioContext(1, 1, 8000).decodeAudioData(bytes)
      if (!request.signal.aborted) {
        waveformRevision.current = revision
        setPeaks(waveformPeaks(decoded, waveformBars))
      }
    })().catch(() => {
      // The seek control stays available when the browser cannot decode the waveform.
    })
    return () => request.abort()
  }, [url, size, duration, revision])

  function toggle() {
    const player = audio.current
    if (!player) return
    if (player.paused) void player.play().catch(() => setPlaying(false))
    else player.pause()
  }

  const position = duration ? Math.min(current / duration, 1) : 0
  return <div className="file-audio" role="group" aria-label={file.name}>
    <audio ref={audio} src={url} preload="metadata" onLoadedMetadata={event => {
      const time = event.currentTarget.duration
      setDuration(Number.isFinite(time) ? time : 0)
      onMetadata(event)
    }} onDurationChange={event => {
      const time = event.currentTarget.duration
      setDuration(Number.isFinite(time) ? time : 0)
    }} onTimeUpdate={event => setCurrent(event.currentTarget.currentTime)} onSeeking={onActivity} onWaiting={onActivity}
    onStalled={onActivity} onPlay={event => {
      setStarted(true)
      setPlaying(true)
      onActivity(event)
    }} onPause={event => {setPlaying(false); onActivity(event)}} onEnded={event => {setPlaying(false); onActivity(event)}} onError={onError} />
    <button type="button" className="file-audio-play" onClick={toggle} aria-label={playing ? '暂停音频' : '播放音频'}>
      {playing ? <Pause aria-hidden="true" /> : <Play aria-hidden="true" />}
    </button>
    <div className="file-audio-progress">
      <div className="file-audio-position" style={{'--file-audio-position': `${position * 100}%`} as CSSProperties}>
        {peaks ? <div className="file-waveform" aria-hidden="true">
          {peaks.map((peak, index) => <i key={index} data-played={index / peaks.length < position || undefined}
            style={{height: `${15 + peak * 85}%`}} />)}
        </div> : <div className="file-audio-track" aria-hidden="true" />}
        <input type="range" min="0" max={duration || 1} step="any" value={duration ? Math.min(current, duration) : 0}
          aria-label="音频进度" aria-valuetext={`${mediaTime(current)} / ${mediaTime(duration)}`} disabled={!duration}
          onChange={event => {
            const time = Number(event.target.value)
            if (audio.current) audio.current.currentTime = time
            setCurrent(time)
          }} />
      </div>
      <div className="file-audio-facts">
        <span>{started ? `${mediaTime(current)} / ${mediaTime(duration)}` : mediaTime(duration)}</span>
        <span>{formatBytes(BigInt(size))}</span>
      </div>
    </div>
  </div>
}

export function FileMedia({ file, kind, grant, onOpen, onError }: {
  file: PreviewFile; kind: MediaPreviewKind; grant: FilePreviewGrant; onOpen?: () => void; onError: () => void
}) {
  const [renewed, setRenewed] = useState<FilePreviewGrant>()
  const active = renewed?.revision === grant.revision ? renewed : grant
  const renewal = useRef<AbortController>(undefined)
  const desiredPlayback = useRef(false)
  const resume = useRef<{time: number; replacingSource: boolean}>(undefined)
  useEffect(() => () => renewal.current?.abort(), [])

  function renewIfExpired(player?: HTMLMediaElement) {
    if (Date.now() < active.expiresAt - 1500) return false
    if (player && !resume.current?.replacingSource) resume.current = {time: player.currentTime, replacingSource: false}
    if (renewal.current) return true
    const request = new AbortController()
    renewal.current = request
    void prepareFilePreview(file.path, request.signal).then(next => {
      if (request.signal.aborted) return
      if (next.revision !== active.revision) onError()
      else {
        if (resume.current) {
          if (player && !player.error) {
            resume.current.time = player.currentTime
            desiredPlayback.current = !player.paused
          }
          resume.current.replacingSource = true
        }
        setRenewed(next)
      }
    }).catch(() => {
      if (!request.signal.aborted) onError()
    }).finally(() => {
      renewal.current = undefined
    })
    return true
  }

  function failed(event?: SyntheticEvent<HTMLMediaElement>) {
    if (!renewIfExpired(event?.currentTarget)) onError()
  }

  function onActivity(event: SyntheticEvent<HTMLMediaElement>) {
    const player = event.currentTarget
    if (resume.current?.replacingSource) return
    if (event.type === 'pause' || event.type === 'ended') {
      if (!player.error) desiredPlayback.current = false
      return
    }
    if (event.type === 'play') desiredPlayback.current = true
    renewIfExpired(player)
  }

  function restore(event: SyntheticEvent<HTMLMediaElement>) {
    const saved = resume.current
    if (!saved) return
    resume.current = undefined
    const player = event.currentTarget
    if (saved.time > 0) player.currentTime = saved.time
    if (desiredPlayback.current) void player.play().catch(() => {})
  }

  if (kind === 'audio') return <AudioPlayer file={file} grant={active} onError={failed} onMetadata={restore} onActivity={onActivity} />
  if (kind === 'video') return <video className="file-video" controls playsInline preload="metadata"
    src={active.url} aria-label={file.name} onError={failed} onLoadedMetadata={restore} onPlay={onActivity} onPause={onActivity}
    onEnded={onActivity} onSeeking={onActivity} onWaiting={onActivity} onStalled={onActivity} />

  const image = <img className="file-image" src={active.url} alt={file.name} decoding="async" onError={() => failed()} />
  return onOpen ? <button type="button" className="file-image-open" aria-label={'预览 ' + file.name} onClick={onOpen}>{image}</button> : image
}
