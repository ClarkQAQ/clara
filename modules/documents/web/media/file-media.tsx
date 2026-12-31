import { downloadRequest } from '../../../../web/src/shared/api/transfer-idle'
import { t } from '../../../../web/src/shared/i18n'
import { lazy, Suspense, useEffect, useRef, useState, type CSSProperties, type SyntheticEvent } from 'react'
import { Pause, Play } from 'lucide-react'
import { prepareDownload, prepareFilePreview, type FilePreviewGrant, type ImagePreview } from '../../../../web/src/shared/api/transfers'
import { PreviewImage } from '../../../../web/src/shared/ui/preview-image'
import { FileMediaTitle, type MediaPreviewAction } from './file-media-title'
import type { MediaPreviewKind, PreviewFile } from '../file-preview-types'
import { mediaTime, waveformPeaks } from './file-waveform'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import './file-video-player.css'

const waveformBars = 80
const waveformMaxBytes = 8 * 1024 * 1024
const waveformMaxSeconds = 5 * 60
const grantRefreshLead = 1500
const VideoAttachmentPlayer = lazy(() => import('./file-video-player'))

export type FileMediaPlaybackEvents = {
  onPreview?: MediaPreviewAction
  onError: (event: SyntheticEvent<HTMLMediaElement>) => void
  onMetadata: (event: SyntheticEvent<HTMLMediaElement>) => void
  onActivity: (event: SyntheticEvent<HTMLMediaElement>) => void
}
type MediaSource = ImagePreview & {url: string; size: number; revision?: string}
type AudioPlayerProps = FileMediaPlaybackEvents & {name: string; source: MediaSource}

function ignorePlaybackEvent() {}

function togglePlayback(player: HTMLMediaElement | null) {
  if (!player) return
  if (player.paused) void player.play().catch(() => {})
  else player.pause()
}

function AudioPlayer({ name, source, onPreview, onError, onMetadata, onActivity }: AudioPlayerProps) {
  const audio = useRef<HTMLAudioElement>(null)
  const [duration, setDuration] = useState(0)
  const [current, setCurrent] = useState(0)
  const [playing, setPlaying] = useState(false)
  const [started, setStarted] = useState(false)
  const [peaks, setPeaks] = useState<number[]>()
  const waveformRevision = useRef<string>(undefined)
  const {url, size, revision = url} = source

  useEffect(() => {
    if (waveformRevision.current === revision || !size || size > waveformMaxBytes || !duration || duration > waveformMaxSeconds ||
      typeof OfflineAudioContext === 'undefined') return
    const request = new AbortController()
    void (async () => {
      const response = await downloadRequest(url, {signal: request.signal, credentials: 'omit'})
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

  const position = duration ? Math.min(current / duration, 1) : 0
  return <div className="file-audio" role="group" aria-label={name}>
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
    <button type="button" className="file-audio-play" onClick={() => togglePlayback(audio.current)} aria-label={playing ? t('documents.pauseAudio') : t('documents.playAudio')}>
      {playing ? <Pause aria-hidden="true" /> : <Play aria-hidden="true" />}
    </button>
    <div className="file-audio-progress">
      <div className="file-player-heading"><FileMediaTitle name={name} onPreview={onPreview} /></div>
      <div className="file-audio-position" style={{'--file-audio-position': `${position * 100}%`} as CSSProperties}>
        {peaks ? <div className="file-waveform" aria-hidden="true">
          {peaks.map((peak, index) => <i key={index} data-played={index / peaks.length < position || undefined}
            style={{height: `${15 + peak * 85}%`}} />)}
        </div> : <div className="file-audio-track" aria-hidden="true" />}
        <input type="range" min="0" max={duration || 1} step="any" value={duration ? Math.min(current, duration) : 0}
          aria-label={t('documents.audioProgress')} aria-valuetext={`${mediaTime(current)} / ${mediaTime(duration)}`} disabled={!duration}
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

export function FileMediaContent({name, kind, source, onPreview, onError, onMetadata = ignorePlaybackEvent, onActivity = ignorePlaybackEvent}: {
  name: string; kind: MediaPreviewKind; source: MediaSource; onError: (event?: SyntheticEvent<HTMLMediaElement>) => void
  onPreview?: MediaPreviewAction
  onMetadata?: FileMediaPlaybackEvents['onMetadata']; onActivity?: FileMediaPlaybackEvents['onActivity']
}) {
  if (kind === 'audio') return <AudioPlayer name={name} source={source} onPreview={onPreview} onError={onError} onMetadata={onMetadata} onActivity={onActivity} />
  if (kind === 'video') return <Suspense fallback={<div className="file-video-player" role="status" aria-label={t('documents.loadingPlayer')} />}>
    <VideoAttachmentPlayer name={name} src={source.url} onPreview={onPreview} onError={onError} onMetadata={onMetadata} onActivity={onActivity} />
  </Suspense>

  return <PreviewImage className="file-image" src={source.url} preview={source} alt={name} onError={() => onError()} />
}

export function FileMedia({ nodeId, file, kind, grant, onPreview, onError, renew, preventResume = false }: {
  nodeId?:string; file: PreviewFile; kind: MediaPreviewKind; grant: FilePreviewGrant; onError: () => void; preventResume?: boolean
  onPreview?: MediaPreviewAction
  renew?: (signal: AbortSignal) => Promise<FilePreviewGrant>
}) {
  const [renewed, setRenewed] = useState<{original: FilePreviewGrant; replacement: FilePreviewGrant}>()
  const active = renewed?.original === grant ? renewed.replacement : grant
  const renewal = useRef<AbortController>(undefined)
  const desiredPlayback = useRef(false)
  const resume = useRef<{time: number; replacingSource: boolean}>(undefined)
  useEffect(() => () => {
    renewal.current?.abort()
    renewal.current = undefined
    resume.current = undefined
    desiredPlayback.current = false
  }, [file.path, grant])

  function renewIfExpired(player?: HTMLMediaElement) {
    if (Date.now() < active.expiresAt - grantRefreshLead) return false
    if (player && !resume.current?.replacingSource) resume.current = {time: player.currentTime, replacingSource: false}
    if (renewal.current || resume.current?.replacingSource) return true
    const request = new AbortController()
    renewal.current = request
    const replacement = renew ? renew(request.signal) : nodeId
      ? prepareDownload({kind:'library',entryId:nodeId},'preview',request.signal) : prepareFilePreview(file.path, request.signal)
    void replacement.then(next => {
      if (request.signal.aborted) return
      if (next.revision !== active.revision || next.url === active.url || next.expiresAt <= Date.now() + grantRefreshLead) onError()
      else {
        if (resume.current) {
          if (player && !player.error) {
            resume.current.time = player.currentTime
            desiredPlayback.current = !player.paused
          }
          resume.current.replacingSource = true
        }
        setRenewed({original: grant, replacement: next})
      }
    }).catch(() => {
      if (!request.signal.aborted) onError()
    }).finally(() => {
      if (renewal.current === request) renewal.current = undefined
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
    const time = Number.isFinite(player.duration) ? Math.min(saved.time, player.duration) : saved.time
    if (Number.isFinite(time) && time > 0) player.currentTime = time
    if (desiredPlayback.current && !preventResume) void player.play().catch(() => {})
  }

  return <FileMediaContent name={file.name} kind={kind} source={active} onPreview={onPreview} onError={failed} onMetadata={restore} onActivity={onActivity} />
}
