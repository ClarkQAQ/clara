import { useRef, useState } from 'react'
import { BufferingIndicator, Container, Controls, FullscreenButton, Gesture, MuteButton, PlayButton, StatusAnnouncer, Time, TimeSlider, VolumeSlider } from '@videojs/react'
import { I18nProvider } from '@videojs/react/i18n'
import '@videojs/react/i18n/locales/zh-CN/register'
import { Video, VideoPlayer } from '@videojs/react/video'
import { Maximize, Minimize, Pause, Play, Volume2, VolumeX } from 'lucide-react'
import type { FileMediaPlaybackEvents } from './file-media'

export default function FileVideoPlayer({name, src, onError, onMetadata, onActivity}: FileMediaPlaybackEvents & {
  name: string; src: string
}) {
  const [hasStarted, setHasStarted] = useState(false)
  const startButton = useRef<HTMLButtonElement>(null)
  const playButton = useRef<HTMLButtonElement>(null)

  return <I18nProvider locale="zh-CN">
    <VideoPlayer title={name}>
      <Container className="file-video-player" aria-label={name}>
        <Video className="file-video-media" src={src} playsInline preload="metadata" disableRemotePlayback aria-label={name}
          onLoadedMetadata={onMetadata} onError={onError}
          onPlay={event => {
            onActivity(event)
            if (startButton.current && document.activeElement === startButton.current) playButton.current?.focus({preventScroll: true})
            setHasStarted(true)
          }} onPause={onActivity} onEnded={onActivity} onSeeking={onActivity} onWaiting={onActivity} onStalled={onActivity} />
        <BufferingIndicator className="file-video-buffering" aria-hidden="true" />
        <Controls.Root>
          <Controls.Content className="file-video-controls">
            <div className="file-video-title" title={name} aria-hidden="true">{name}</div>
            {!hasStarted && <PlayButton ref={startButton} className="file-video-control file-video-start" render={props =>
              <button {...props} tabIndex={-1}><Play aria-hidden="true" /></button>} />}
            <div className="file-video-panel">
              <TimeSlider.Root className="file-video-slider" label="视频进度">
                <TimeSlider.Track className="file-video-slider-track">
                  <TimeSlider.Buffer className="file-video-slider-buffer" />
                  <TimeSlider.Fill className="file-video-slider-fill" />
                </TimeSlider.Track>
                <TimeSlider.Thumb className="file-video-slider-thumb" />
              </TimeSlider.Root>
              <Controls.Group className="file-video-transport" aria-label="视频控制">
                <PlayButton ref={playButton} className="file-video-control file-video-toggle" render={(props, {paused}) => <button {...props}>
                  {paused ? <Play aria-hidden="true" /> : <Pause aria-hidden="true" />}
                </button>} />
                <span className="file-video-time"><Time.Value type="current" /><span aria-hidden="true"> / </span><Time.Value type="duration" /></span>
                <MuteButton className="file-video-control" render={(props, {volumeLevel}) => <button {...props}>
                  {volumeLevel === 'off' ? <VolumeX aria-hidden="true" /> : <Volume2 aria-hidden="true" />}
                </button>} />
                <VolumeSlider.Root className="file-video-slider file-video-volume" label="视频音量">
                  <VolumeSlider.Track className="file-video-slider-track"><VolumeSlider.Fill className="file-video-slider-fill" /></VolumeSlider.Track>
                  <VolumeSlider.Thumb className="file-video-slider-thumb" />
                </VolumeSlider.Root>
                <FullscreenButton className="file-video-control" render={(props, {fullscreen}) => <button {...props}>
                  {fullscreen ? <Minimize aria-hidden="true" /> : <Maximize aria-hidden="true" />}
                </button>} />
              </Controls.Group>
            </div>
          </Controls.Content>
        </Controls.Root>
        <Gesture type="tap" action="togglePaused" pointer="mouse" region="center" />
        <StatusAnnouncer className="file-video-announcer" />
      </Container>
    </VideoPlayer>
  </I18nProvider>
}
