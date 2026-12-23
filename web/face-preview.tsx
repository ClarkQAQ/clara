import { t } from './src/shared/i18n'
import { applyLocale, browserLocale } from './src/shared/i18n/locale'
import { useEffect, useRef, useState, type RefObject } from 'react'
import { createRoot } from 'react-dom/client'
import { Checkbox } from './src/shared/ui/checkbox'
import { ClaraFace, type ClaraFaceProps, type ClaraFaceState, type FaceExpression } from './src/features/personal-agent/face/clara-face'
import { faceExpressions, type FacePose } from './src/features/personal-agent/face/face-poses'
import { SharedClaraFace, SharedClaraFaceProvider } from './src/features/personal-agent/face/clara-face-shared'
import './face-preview.css'

applyLocale(browserLocale())
document.title = t('face.title')

const expressionLabels: Record<FaceExpression, string> = {
  gentle: t('face.gentle'), happy: t('face.happy'), shy: t('face.shy'), surprised: t('face.surprised'), wink: t('face.wink'),
  concerned: t('face.concern'), love: t('face.like'), affirm: t('face.yes'), curious: t('face.curious'), refuse: t('face.no'),
  laugh: t('face.laugh'), skeptical: t('face.doubt'), relieved: t('face.relief'), sad: t('face.sad'),
}
const stateLabels: Record<ClaraFaceState, string> = {
  idle: t('face.idle'), queued: t('face.queued'), thinking: t('face.thinking'), working: t('face.working'), organizing: t('face.memory'),
  waiting: t('face.waiting'), paused: t('face.paused'), connecting: t('face.connecting'), error: t('face.failure'),
}
const poseLabels: Record<FacePose, string> = {
  ...expressionLabels, sleepy: t('face.rest'), thinking: t('face.thinking'), focused: t('face.focus'), attentive: t('face.waiting'), input: t('face.typing'),
  queued: t('face.queued'), organizing: t('face.memory'), paused: t('face.paused'), connecting: t('face.connecting'), error: t('face.concern'),
}
const states = Object.entries(stateLabels) as [ClaraFaceState, string][]
const sizes = [20, 32, 42, 51, 64, 72]
const expressionDuration = 4000
let sequence = 0

type PreviewOptions = ClaraFaceProps & { mounted: boolean }
type PreviewControl = {
  set: (patch: Partial<PreviewOptions>) => void
  express: (expression: FaceExpression, duration?: number) => void
}

declare global {
  interface Window {
    __facePreview: PreviewControl
  }
}

function ExpressionSample({expression, label, size = 72}: {expression: FaceExpression; label: string; size?: number}) {
  const sample = useRef<HTMLDivElement>(null)
  const [reaction, setReaction] = useState<ClaraFaceProps['expression']>()
  useEffect(() => {
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) setReaction({expression, expiresAt: Date.now() + 3_600_000, key: 'sample-' + ++sequence})
    })
    observer.observe(sample.current!)
    return () => observer.disconnect()
  }, [expression])
  return <div ref={sample} className="face-sample">
    <ClaraFace expression={reaction} size={size} label={label} />
    <span>{label}</span>
  </div>
}

function Gallery({ dark }: { dark?: boolean }) {
  return <section className={'gallery-theme ' + (dark ? 'dark' : 'light')}>
    <h2>{dark ? t('face.dark') : t('face.light')}</h2>
    <div className="actual-smiles">
      <ExpressionSample expression="happy" label={t('face.happyBar')} size={32} />
      <ExpressionSample expression="happy" label={t('face.happyLarge')} size={51} />
    </div>
    <div className="mood-grid">
      {faceExpressions.map(expression => <ExpressionSample key={expression} expression={expression} label={expressionLabels[expression]} />)}
    </div>
    <div className="size-grid">
      {sizes.map(size => <div className="face-sample" key={size}>
        <ClaraFace size={size} label={t('face.avatar', { size })} />
        <span>{size}px</span>
      </div>)}
    </div>
  </section>
}

function FaceReadout({sample}: {sample: RefObject<HTMLDivElement | null>}) {
  const [actual, setActual] = useState<{pose: string; state: string; animation: string; renderer: string}>()

  useEffect(() => {
    const stage = sample.current
    if (!stage) return

    const read = () => {
      const face = stage.querySelector<HTMLElement>('.preview-face')
      if (!face) {
        setActual(undefined)
        return
      }
      const {expression, state, motion, animation} = face.dataset
      setActual({
        pose: poseLabels[expression as FacePose] ?? expression ?? '—',
        state: stateLabels[state as ClaraFaceState] ?? state ?? '—',
        animation: motion === 'reduced' ? t('face.reducedMotion') : animation === 'running' ? t('face.playing') : t('face.stopped'),
        renderer: face.querySelector('canvas[data-ready]') ? t('face.webgl') : 'SVG',
      })
    }

    const observer = new MutationObserver(read)
    observer.observe(stage, {
      subtree: true, childList: true,
      attributeFilter: ['data-expression', 'data-state', 'data-motion', 'data-animation', 'data-ready'],
    })
    read()
    return () => observer.disconnect()
  }, [sample])

  return <dl className="face-readout" aria-label={t('face.readings')}>
    <div><dt>{t('face.expression')}</dt><dd>{actual?.pose ?? '—'}</dd></div>
    <div><dt>{t('face.state')}</dt><dd>{actual?.state ?? '—'}</dd></div>
    <div><dt>{t('face.animation')}</dt><dd>{actual?.animation ?? '—'}</dd></div>
    <div><dt>{t('face.render')}</dt><dd>{actual?.renderer ?? t('face.unmounted')}</dd></div>
  </dl>
}

function Preview() {
  const [options, setOptions] = useState<PreviewOptions>({
    state: 'idle', size: 72, interactive: true, visible: true, reducedMotion: false, inputActive: false, mounted: true,
  })
  const [dark, setDark] = useState(true)
  const [playing, setPlaying] = useState(false)
  const playback = useRef<number>(undefined)
  const sample = useRef<HTMLDivElement>(null)

  function cancelPlayback() {
    if (playback.current === undefined) return false
    window.clearTimeout(playback.current)
    playback.current = undefined
    setPlaying(false)
    return true
  }

  function patch(value: Partial<PreviewOptions>) {
    const hidden = value.visible === false || value.mounted === false
    const interrupted = (hidden || 'state' in value || 'expression' in value) && cancelPlayback()
    setOptions(previous => ({...previous, expression: hidden || interrupted ? undefined : previous.expression, ...value}))
  }

  function reaction(expression: FaceExpression, duration: number) {
    return {expression, expiresAt: Date.now() + duration, key: 'preview-' + ++sequence}
  }

  function express(expression: FaceExpression, duration = expressionDuration) {
    patch({expression: reaction(expression, duration)})
  }

  function stopPlayback() {
    cancelPlayback()
    setOptions(previous => ({...previous, expression: undefined}))
  }

  function playAll() {
    if (playback.current !== undefined) return
    setPlaying(true)
    setOptions(previous => ({...previous, state: 'idle', inputActive: false, visible: true, mounted: true}))

    function play(index: number) {
      const expression = reaction(faceExpressions[index], expressionDuration)
      setOptions(previous => ({...previous, expression}))
      playback.current = window.setTimeout(() => {
        if (index + 1 < faceExpressions.length) play(index + 1)
        else stopPlayback()
      }, expressionDuration)
    }

    play(0)
  }

  useEffect(() => () => window.clearTimeout(playback.current), [])
  useEffect(() => {
    if (!options.expression) return
    const key = options.expression.key
    const timer = window.setTimeout(() => setOptions(previous => previous.expression?.key === key
      ? {...previous, expression: undefined} : previous), Math.max(0, options.expression.expiresAt - Date.now()))
    return () => window.clearTimeout(timer)
  }, [options.expression])
  window.__facePreview = {set: patch, express}
  const {mounted, ...face} = options
  const mirror = {visible: face.visible, interactive: face.interactive, reducedMotion: face.reducedMotion}

  return <main>
    <header className="page-title">
      <h1>{t('face.title')}</h1>
    </header>
    <section className="playground" aria-label={t('face.actions')}>
      <div className={'stage ' + (dark ? 'dark' : 'light')}>
        <SharedClaraFaceProvider>
          <div className="stage-poses">
            <div className="stage-compact-samples">
              <div className="stage-sample">
                <div className="stage-context stage-compact">
                  {mounted && <SharedClaraFace {...mirror} interactive={false} size={20} label={t('face.sidebar')} />}
                  <strong>Agent</strong>
                </div>
                <span>{t('face.sidebarSize')}</span>
              </div>
              <div className="stage-sample">
                <div className="stage-context stage-compact">
                  {mounted && <SharedClaraFace {...mirror} size={32} label={t('face.header')} />}
                  <strong>Agent</strong>
                </div>
                <span>{t('face.headerSize')}</span>
              </div>
            </div>
            <div className="stage-face" ref={sample}>
              {mounted && <SharedClaraFace {...face} primary className="preview-face" label={t('face.interactions')} />}
            </div>
            <div className="stage-sample">
              <div className="stage-context stage-resident">
                {mounted && <SharedClaraFace {...mirror} size={51} label={t('face.conversation')} />}
                <strong>Agent</strong>
              </div>
              <span>{t('face.chatSize')}</span>
            </div>
          </div>
        </SharedClaraFaceProvider>
        <FaceReadout sample={sample} />
        <p>{t('face.greet')}</p>
      </div>
      <div className="controls">
        <div className="expression-toolbar">
          <h2>{t('face.expressions')}</h2>
          <button type="button" onClick={playing ? stopPlayback : playAll}>{playing ? t('face.stop') : t('face.playAll')}</button>
        </div>
        <div className="expression-buttons">
          {faceExpressions.map(expression => <button key={expression} aria-pressed={options.expression?.expression === expression} onClick={() => express(expression)}>{expressionLabels[expression]}</button>)}
        </div>
        <div className="control-row">
          <label>{t('face.state')}<select value={options.state} onChange={event => patch({state: event.target.value as ClaraFaceState, expression: undefined})}>
            {states.map(([state, label]) => <option value={state} key={state}>{label}</option>)}
          </select></label>
          <label>{t('face.size')}<select value={options.size} onChange={event => patch({size: Number(event.target.value)})}>
            {[...sizes, 144].map(size => <option value={size} key={size}>{size}px{size === 144 ? t('face.zoom') : ''}</option>)}
          </select></label>
        </div>
        <div className="control-row checkboxes">
          <label><Checkbox checked={dark} onChange={event => setDark(event.target.checked)} />{t('face.dark')}</label>
          <label><Checkbox checked={options.inputActive} onChange={event => patch({inputActive: event.target.checked})} />{t('face.response')}</label>
          <label><Checkbox checked={options.reducedMotion} onChange={event => patch({reducedMotion: event.target.checked})} />{t('face.reducedMotion')}</label>
          <label><Checkbox checked={options.interactive} onChange={event => patch({interactive: event.target.checked})} />{t('face.interaction')}</label>
          <label><Checkbox checked={options.visible === false} onChange={event => patch({visible: !event.target.checked})} />{t('face.hidden')}</label>
          <label><Checkbox checked={options.mounted} onChange={event => patch({mounted: event.target.checked})} />{t('face.mount')}</label>
        </div>
        <button className="reset" onClick={() => patch({state: 'idle', expression: undefined, inputActive: false, visible: true, mounted: true})}>{t('face.reset')}</button>
      </div>
    </section>
    <div id="face-gallery">
      <header className="gallery-title"><h2>{t('face.sizes')}</h2></header>
      <Gallery />
      <Gallery dark />
      <section className="gallery-theme light">
        <h2>{t('face.state')}</h2>
        <div className="state-grid">
          {states.map(([state, label]) => <div className="face-sample" key={state}>
            <ClaraFace state={state} size={64} label={label} />
            <span>{label}</span>
          </div>)}
          <div className="face-sample"><ClaraFace inputActive size={64} label={t('face.typing')} /><span>{t('face.typing')}</span></div>
        </div>
      </section>
    </div>
  </main>
}

createRoot(document.getElementById('root')!).render(<Preview />)
