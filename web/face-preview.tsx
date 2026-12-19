import { useEffect, useRef, useState, type RefObject } from 'react'
import { createRoot } from 'react-dom/client'
import { Checkbox } from './src/shared/ui/checkbox'
import { ClaraFace, type ClaraFaceProps, type ClaraFaceState, type FaceExpression } from './src/features/personal-agent/face/clara-face'
import { faceExpressions, type FacePose } from './src/features/personal-agent/face/face-poses'
import { SharedClaraFace, SharedClaraFaceProvider } from './src/features/personal-agent/face/clara-face-shared'
import './face-preview.css'

const expressionLabels: Record<FaceExpression, string> = {
  gentle: '温柔', happy: '开心', shy: '害羞', surprised: '惊讶', wink: '眨眼',
  concerned: '关切', love: '喜欢', affirm: '肯定', curious: '好奇', refuse: '拒绝',
  laugh: '大笑', skeptical: '怀疑', relieved: '松口气', sad: '失落',
}
const stateLabels: Record<ClaraFaceState, string> = {
  idle: '空闲', queued: '排队', thinking: '思考', working: '执行', organizing: '整理记忆',
  waiting: '等待回答', paused: '暂停', connecting: '连接中', error: '失败',
}
const poseLabels: Record<FacePose, string> = {
  ...expressionLabels, sleepy: '休息', thinking: '思考', focused: '专注', attentive: '等待回答', input: '输入中',
  queued: '排队', organizing: '整理记忆', paused: '暂停', connecting: '连接中', error: '关切',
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
    <h2>{dark ? '深色背景' : '浅色背景'}</h2>
    <div className="actual-smiles">
      <ExpressionSample expression="happy" label="开心 · 32px 顶栏" size={32} />
      <ExpressionSample expression="happy" label="开心 · 51px" size={51} />
    </div>
    <div className="mood-grid">
      {faceExpressions.map(expression => <ExpressionSample key={expression} expression={expression} label={expressionLabels[expression]} />)}
    </div>
    <div className="size-grid">
      {sizes.map(size => <div className="face-sample" key={size}>
        <ClaraFace size={size} label={size + 'px 头像'} />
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
        animation: motion === 'reduced' ? '减少动态' : animation === 'running' ? '播放中' : '已停止',
        renderer: face.querySelector('canvas[data-ready]') ? '共享 WebGL2' : 'SVG',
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

  return <dl className="face-readout" aria-label="主头像读数">
    <div><dt>实际表情</dt><dd>{actual?.pose ?? '—'}</dd></div>
    <div><dt>运行状态</dt><dd>{actual?.state ?? '—'}</dd></div>
    <div><dt>动画</dt><dd>{actual?.animation ?? '—'}</dd></div>
    <div><dt>渲染</dt><dd>{actual?.renderer ?? '未挂载'}</dd></div>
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
      <h1>Clara 表情调试</h1>
    </header>
    <section className="playground" aria-label="动作预览">
      <div className={'stage ' + (dark ? 'dark' : 'light')}>
        <SharedClaraFaceProvider>
          <div className="stage-poses">
            <div className="stage-compact-samples">
              <div className="stage-sample">
                <div className="stage-context stage-compact">
                  {mounted && <SharedClaraFace {...mirror} interactive={false} size={20} label="侧栏头像" />}
                  <strong>Agent</strong>
                </div>
                <span>20px · 侧栏</span>
              </div>
              <div className="stage-sample">
                <div className="stage-context stage-compact">
                  {mounted && <SharedClaraFace {...mirror} size={32} label="顶栏头像" />}
                  <strong>Agent</strong>
                </div>
                <span>32px · 顶栏</span>
              </div>
            </div>
            <div className="stage-face" ref={sample}>
              {mounted && <SharedClaraFace {...face} primary className="preview-face" label="头像互动预览" />}
            </div>
            <div className="stage-sample">
              <div className="stage-context stage-resident">
                {mounted && <SharedClaraFace {...mirror} size={51} label="会话头像" />}
                <strong>Agent</strong>
              </div>
              <span>51px · 会话</span>
            </div>
          </div>
        </SharedClaraFaceProvider>
        <FaceReadout sample={sample} />
        <p>点击小脸，或用 Enter / Space 打个招呼</p>
      </div>
      <div className="controls">
        <div className="expression-toolbar">
          <h2>表情</h2>
          <button type="button" onClick={playing ? stopPlayback : playAll}>{playing ? '停止播放' : '播放全部'}</button>
        </div>
        <div className="expression-buttons">
          {faceExpressions.map(expression => <button key={expression} aria-pressed={options.expression?.expression === expression} onClick={() => express(expression)}>{expressionLabels[expression]}</button>)}
        </div>
        <div className="control-row">
          <label>运行状态<select value={options.state} onChange={event => patch({state: event.target.value as ClaraFaceState, expression: undefined})}>
            {states.map(([state, label]) => <option value={state} key={state}>{label}</option>)}
          </select></label>
          <label>大小<select value={options.size} onChange={event => patch({size: Number(event.target.value)})}>
            {[...sizes, 144].map(size => <option value={size} key={size}>{size}px{size === 144 ? ' · 放大观察' : ''}</option>)}
          </select></label>
        </div>
        <div className="control-row checkboxes">
          <label><Checkbox checked={dark} onChange={event => setDark(event.target.checked)} />深色背景</label>
          <label><Checkbox checked={options.inputActive} onChange={event => patch({inputActive: event.target.checked})} />输入回应</label>
          <label><Checkbox checked={options.reducedMotion} onChange={event => patch({reducedMotion: event.target.checked})} />减少动态</label>
          <label><Checkbox checked={options.interactive} onChange={event => patch({interactive: event.target.checked})} />交互</label>
          <label><Checkbox checked={options.visible === false} onChange={event => patch({visible: !event.target.checked})} />模拟不可见</label>
          <label><Checkbox checked={options.mounted} onChange={event => patch({mounted: event.target.checked})} />挂载</label>
        </div>
        <button className="reset" onClick={() => patch({state: 'idle', expression: undefined, inputActive: false, visible: true, mounted: true})}>恢复空闲</button>
      </div>
    </section>
    <div id="face-gallery">
      <header className="gallery-title"><h2>表情与实际尺寸</h2></header>
      <Gallery />
      <Gallery dark />
      <section className="gallery-theme light">
        <h2>运行状态</h2>
        <div className="state-grid">
          {states.map(([state, label]) => <div className="face-sample" key={state}>
            <ClaraFace state={state} size={64} label={label} />
            <span>{label}</span>
          </div>)}
          <div className="face-sample"><ClaraFace inputActive size={64} label="输入中" /><span>输入中</span></div>
        </div>
      </section>
    </div>
  </main>
}

createRoot(document.getElementById('root')!).render(<Preview />)
