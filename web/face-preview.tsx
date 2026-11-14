import { useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { ClaraFace, type ClaraFaceProps, type ClaraFaceState, type FaceExpression } from './src/clara-face'
import './face-preview.css'

const expressions: [FaceExpression, string][] = [
  ['gentle', '温柔'], ['happy', '开心'], ['shy', '害羞'], ['surprised', '惊讶'], ['wink', '眨眼'],
  ['concerned', '关切'], ['love', '喜欢'], ['affirm', '肯定'], ['curious', '好奇'], ['refuse', '拒绝'],
]
const states: [ClaraFaceState, string][] = [
  ['idle', '空闲'], ['queued', '排队'], ['thinking', '思考'], ['working', '执行'], ['organizing', '整理记忆'],
  ['waiting', '等待回答'], ['paused', '暂停'], ['connecting', '连接中'], ['error', '失败'],
]
const sizes = [20, 32, 42, 51, 64, 72]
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
      <ExpressionSample expression="happy" label="开心 · 51px Clara" size={51} />
    </div>
    <div className="mood-grid">
      {expressions.map(([expression, label]) => <ExpressionSample key={expression} expression={expression} label={label} />)}
    </div>
    <div className="size-grid">
      {sizes.map(size => <div className="face-sample" key={size}>
        <ClaraFace size={size} label={size + 'px Clara'} />
        <span>{size}px</span>
      </div>)}
    </div>
  </section>
}

function Preview() {
  const [options, setOptions] = useState<PreviewOptions>({
    state: 'idle', size: 72, interactive: true, visible: true, reducedMotion: false, inputActive: false, mounted: true,
  })
  const [dark, setDark] = useState(true)
  function patch(value: Partial<PreviewOptions>) {
    setOptions(previous => ({...previous, ...value}))
  }
  function express(expression: FaceExpression, duration = 4000) {
    patch({expression: {expression, expiresAt: Date.now() + duration, key: 'preview-' + ++sequence}})
  }
  useEffect(() => {
    if (!options.expression) return
    const key = options.expression.key
    const timer = window.setTimeout(() => setOptions(previous => previous.expression?.key === key
      ? {...previous, expression: undefined} : previous), Math.max(0, options.expression.expiresAt - Date.now()))
    return () => window.clearTimeout(timer)
  }, [options.expression])
  window.__facePreview = {set: patch, express}
  const expressionLabel = expressions.find(([value]) => value === options.expression?.expression)?.[1]
  const stateLabel = states.find(([value]) => value === options.state)?.[1]

  return <main>
    <header className="page-title">
      <p>CLARA FACE · DEVELOPMENT PREVIEW</p>
      <h1>有回应的小表情</h1>
      <span>睁眼微笑 · 侧探与摆头 · 实际尺寸</span>
    </header>
    <section className="playground" aria-label="动作预览">
      <div className={'stage ' + (dark ? 'dark' : 'light')}>
        <div className="stage-poses">
          <div className="stage-sample">
            <div className="stage-context stage-toolbar">
              {options.mounted && <ClaraFace {...options} size={32} label="顶栏头像" />}
              <strong>Clara</strong>
            </div>
            <span>32px · 顶栏</span>
          </div>
          <div className="stage-face">
            {options.mounted && <ClaraFace {...options} className="preview-face" label="Clara 互动预览" />}
          </div>
          <div className="stage-sample">
            <div className="stage-context stage-resident">
              {options.mounted && <ClaraFace {...options} size={51} label="Clara 会话头像" />}
              <strong>Clara</strong>
            </div>
            <span>51px · 会话</span>
          </div>
        </div>
        <span className="stage-label">{expressionLabel ?? (options.inputActive && options.state === 'idle' ? '输入中' : stateLabel)}</span>
        <p>点击小脸，或用 Enter / Space 打个招呼</p>
      </div>
      <div className="controls">
        <h2>情绪 · 每次四秒</h2>
        <div className="expression-buttons">
          {expressions.map(([expression, label]) => <button key={expression} aria-pressed={options.expression?.expression === expression} onClick={() => express(expression)}>{label}</button>)}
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
          <label><input type="checkbox" checked={dark} onChange={event => setDark(event.target.checked)} />深色背景</label>
          <label><input type="checkbox" checked={options.inputActive} onChange={event => patch({inputActive: event.target.checked})} />输入回应</label>
          <label><input type="checkbox" checked={options.reducedMotion} onChange={event => patch({reducedMotion: event.target.checked})} />减少动态</label>
          <label><input type="checkbox" checked={options.visible} onChange={event => patch({visible: event.target.checked})} />可见</label>
        </div>
        <button className="reset" onClick={() => patch({state: 'idle', expression: undefined, inputActive: false, visible: true, mounted: true})}>恢复空闲</button>
      </div>
    </section>
    <div id="face-gallery">
      <header className="gallery-title"><h2>表情与实际尺寸</h2><p>上方可以回放动作；这里对照开心在实际尺寸下的睁眼微笑。</p></header>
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
