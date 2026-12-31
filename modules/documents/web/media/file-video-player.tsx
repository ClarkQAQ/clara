import { locale, t } from '../../../../web/src/shared/i18n'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { BufferingIndicator, Container, Controls, FullscreenButton, Gesture, MuteButton, PlayButton, StatusAnnouncer, Time, TimeSlider, VolumeSlider } from '@videojs/react'
import { I18nProvider } from '@videojs/react/i18n'
import '@videojs/react/i18n/locales/zh-CN/register'
import { Video, VideoPlayer } from '@videojs/react/video'
import { Maximize, Minimize, Pause, Play, Volume2, VolumeX } from 'lucide-react'
import type { FileMediaPlaybackEvents } from './file-media'
import { FileMediaTitle } from './file-media-title'

export default function FileVideoPlayer({name, src, onPreview, onError, onMetadata, onActivity}: FileMediaPlaybackEvents & {
  name: string; src: string
}) {
  const [hasStarted, setHasStarted] = useState(false)
  const [nativeFullscreen] = useState(() => document.fullscreenEnabled ||
    ('webkitFullscreenEnabled' in document && document.webkitFullscreenEnabled === true))
  const [previewOpen, setPreviewOpen] = useState(false)
  const startButton = useRef<HTMLButtonElement>(null)
  const playButton = useRef<HTMLButtonElement>(null)
  const fullscreenButton = useRef<HTMLButtonElement>(null)
  const container = useRef<HTMLDivElement>(null)
  const video = useRef<HTMLVideoElement>(null)
  const preview = useRef<HTMLDialogElement>(null)

  useLayoutEffect(() => {
    const media = video.current
    const player = container.current
    if (!media || !player) return
    const updateAspectRatio = () => {
      const ratio = media.videoWidth / media.videoHeight
      if (Number.isFinite(ratio) && ratio > 0) player.style.setProperty('--file-video-aspect-ratio', String(ratio))
    }
    media.addEventListener('loadedmetadata', updateAspectRatio)
    media.addEventListener('resize', updateAspectRatio)
    updateAspectRatio()
    return () => {
      media.removeEventListener('loadedmetadata', updateAspectRatio)
      media.removeEventListener('resize', updateAspectRatio)
    }
  }, [])

  useEffect(() => {
    if (!nativeFullscreen || !container.current) return
    const player = container.current
    let wasFullscreen = false
    function restoreFullscreenFocus() {
      const element = document.fullscreenElement ?? ('webkitFullscreenElement' in document ? document.webkitFullscreenElement : undefined)
      const fullscreen = element === player
      if (wasFullscreen && !fullscreen) fullscreenButton.current?.focus({preventScroll: true})
      wasFullscreen = fullscreen
    }
    player.addEventListener('fullscreenchange', restoreFullscreenFocus)
    player.addEventListener('webkitfullscreenchange', restoreFullscreenFocus)
    return () => {
      player.removeEventListener('fullscreenchange', restoreFullscreenFocus)
      player.removeEventListener('webkitfullscreenchange', restoreFullscreenFocus)
    }
  }, [nativeFullscreen])

  function setFullscreenPreview(open: boolean) {
    const dialog = preview.current
    if (!dialog || dialog.open === open) return
    if (open) dialog.showModal()
    else dialog.close()
    setPreviewOpen(open)
    fullscreenButton.current?.focus({preventScroll: true})
  }

  const player = <Container ref={container} className="file-video-player" aria-label={name}>
    <Video ref={video} className="file-video-media" src={src} playsInline preload="metadata" disableRemotePlayback aria-label={name}
      onLoadedMetadata={onMetadata} onError={onError}
      onPlay={event => {
        onActivity(event)
        if (startButton.current && document.activeElement === startButton.current) playButton.current?.focus({preventScroll: true})
        setHasStarted(true)
      }} onPause={onActivity} onEnded={onActivity} onSeeking={onActivity} onWaiting={onActivity} onStalled={onActivity} />
    <BufferingIndicator className="file-video-buffering" aria-hidden="true" />
    <Controls.Root>
      <Controls.Content className="file-video-controls">
        <FileMediaTitle video name={name} onPreview={onPreview} />
        {!hasStarted && <PlayButton ref={startButton} className="file-video-control file-video-start" render={props =>
          <button {...props} tabIndex={-1}><Play aria-hidden="true" /></button>} />}
        <div className="file-video-panel">
          <TimeSlider.Root className="file-video-slider" label={t('documents.videoProgress')}>
            <TimeSlider.Track className="file-video-slider-track">
              <TimeSlider.Buffer className="file-video-slider-buffer" />
              <TimeSlider.Fill className="file-video-slider-fill" />
            </TimeSlider.Track>
            <TimeSlider.Thumb className="file-video-slider-thumb" />
          </TimeSlider.Root>
          <Controls.Group className="file-video-transport" aria-label={t('documents.videoControls')}>
            <PlayButton ref={playButton} className="file-video-control file-video-toggle" render={(props, {paused}) => <button {...props}>
              {paused ? <Play aria-hidden="true" /> : <Pause aria-hidden="true" />}
            </button>} />
            <span className="file-video-time"><Time.Value type="current" /><span aria-hidden="true"> / </span><Time.Value type="duration" /></span>
            <MuteButton className="file-video-control" render={(props, {volumeLevel}) => <button {...props}>
              {volumeLevel === 'off' ? <VolumeX aria-hidden="true" /> : <Volume2 aria-hidden="true" />}
            </button>} />
            <VolumeSlider.Root className="file-video-slider file-video-volume" label={t('documents.volume')}>
              <VolumeSlider.Track className="file-video-slider-track"><VolumeSlider.Fill className="file-video-slider-fill" /></VolumeSlider.Track>
              <VolumeSlider.Thumb className="file-video-slider-thumb" />
            </VolumeSlider.Root>
            {nativeFullscreen ?
              <FullscreenButton ref={fullscreenButton} className="file-video-control" render={(props, {fullscreen}) => <button {...props}>
                {fullscreen ? <Minimize aria-hidden="true" /> : <Maximize aria-hidden="true" />}
              </button>} /> :
              <button type="button" ref={fullscreenButton} className="file-video-control"
                aria-label={previewOpen ? t('documents.exitFullscreen') : t('documents.fullscreen')} onClick={() => setFullscreenPreview(!previewOpen)}>
                {previewOpen ? <Minimize aria-hidden="true" /> : <Maximize aria-hidden="true" />}
              </button>}
          </Controls.Group>
        </div>
      </Controls.Content>
    </Controls.Root>
    <Gesture type="tap" action="togglePaused" pointer="mouse" region="center" />
    <StatusAnnouncer className="file-video-announcer" />
  </Container>

  return <I18nProvider locale={locale()}>
    <VideoPlayer title={name}>
      {nativeFullscreen ? player : <dialog ref={preview} className="file-video-lightbox" aria-label={name}
        onCancel={event => {
          event.preventDefault()
          event.stopPropagation()
          setFullscreenPreview(false)
        }}>{player}</dialog>}
    </VideoPlayer>
  </I18nProvider>
}
