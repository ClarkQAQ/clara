import { locale, t } from '../../../../../web/src/shared/i18n'
import { useId, useMemo, useState, type CSSProperties, type ReactNode } from 'react'
import { CornerDownLeft } from 'lucide-react'
import { ChipSelect } from '../../../../../web/src/shared/ui/form-controls'
import './inline-ui.css'

type Append = (text: string) => void
type Cell = string | number
type Field = {
  type: 'text' | 'number' | 'select' | 'multiselect' | 'range' | 'date'
  label: string; options?: string[]; min?: number; max?: number; step?: number; required?: boolean
}
type Form = {type: 'form'; title?: string; fields: Field[]; submit?: string; prompt?: string}
type Chart = {type: 'chart'; kind: 'line' | 'bar' | 'pie' | 'donut'; title?: string; labels: string[]; values: number[]}
type Node =
  | {type: 'stack' | 'row' | 'grid'; children: Node[]; columns?: number}
  | {type: 'heading' | 'text' | 'badge'; text: string}
  | {type: 'divider'}
  | {type: 'metric'; label: string; value: Cell; change?: string}
  | {type: 'progress'; label: string; value: number}
  | {type: 'table'; columns: string[]; rows: Cell[][]}
  | {type: 'button'; label: string; prompt?: string}
  | Form | Chart

function label(value: unknown) {
  return typeof value === 'string' && !!value.trim()
}

function optional(value: unknown) {
  return value === undefined || typeof value === 'string'
}

function labels(value: unknown) {
  return Array.isArray(value) && value.length > 0 && value.every(label)
}

function cell(value: unknown) {
  return typeof value === 'string' || Number.isFinite(value)
}

function validField(field: Field) {
  if (!field || !label(field.label) || (field.required !== undefined && typeof field.required !== 'boolean')) return false
  switch (field.type) {
    case 'select': case 'multiselect':
      return labels(field.options) && new Set(field.options).size === field.options?.length
    case 'number': case 'range':
      return [field.min, field.max, field.step].every(n => n === undefined || Number.isFinite(n)) &&
        (field.step === undefined || field.step > 0) &&
        (field.min ?? (field.type === 'range' ? 0 : -Infinity)) <= (field.max ?? (field.type === 'range' ? 100 : Infinity))
    case 'text': case 'date': return true
    default: return false
  }
}

function valid(node: Node): boolean {
  if (!node) return false
  switch (node.type) {
    case 'stack': case 'row': case 'grid':
      return Array.isArray(node.children) && node.children.length > 0 && node.children.every(valid) &&
        (node.columns === undefined || (Number.isInteger(node.columns) && node.columns > 0))
    case 'heading': case 'text': case 'badge': return label(node.text)
    case 'divider': return true
    case 'metric': return label(node.label) && cell(node.value) && optional(node.change)
    case 'progress': return label(node.label) && Number.isFinite(node.value) && node.value >= 0 && node.value <= 100
    case 'table':
      return labels(node.columns) && Array.isArray(node.rows) &&
        node.rows.every(row => Array.isArray(row) && row.length === node.columns.length && row.every(cell))
    case 'chart':
      return ['bar', 'line', 'pie', 'donut'].includes(node.kind) && optional(node.title) && labels(node.labels) &&
        Array.isArray(node.values) && node.values.length === node.labels.length && node.values.every(Number.isFinite) &&
        (node.kind === 'bar' || node.kind === 'line' || node.values.every(value => value >= 0))
    case 'button': return label(node.label) && optional(node.prompt)
    case 'form':
      return optional(node.title) && optional(node.submit) && optional(node.prompt) &&
        Array.isArray(node.fields) && node.fields.length > 0 && node.fields.every(validField)
    default: return false
  }
}

function parse(source: string) {
  try {
    const node: Node = JSON.parse(source)
    if (valid(node)) return node
  } catch {
    return undefined
  }
}

export default function InlineUI({source, onAppend, fallback}: {source: string; onAppend?: Append; fallback: ReactNode}) {
  const node = useMemo(() => parse(source), [source])
  if (!node) return fallback
  return <div className="inline-ui" key={source}><InlineNode node={node} onAppend={onAppend} /></div>
}

function InlineNode({node, onAppend}: {node: Node; onAppend?: Append}) {
  switch (node.type) {
    case 'row': case 'stack': case 'grid':
      return <div className={'inline-ui-' + node.type} style={node.type === 'grid' ? {'--columns': node.columns ?? 2} as CSSProperties : undefined}>
        {node.children.map((child, index) => <InlineNode key={index} node={child} onAppend={onAppend} />)}
      </div>
    case 'heading': return <h3>{node.text}</h3>
    case 'text': return <div className="inline-ui-text">{node.text}</div>
    case 'badge': return <span className="inline-ui-badge">{node.text}</span>
    case 'divider': return <hr />
    case 'metric':
      return <div className="inline-ui-metric"><span>{node.label}</span>
        <div><strong>{node.value}</strong>{node.change && <span>{node.change}</span>}</div>
      </div>
    case 'progress':
      return <div className="inline-ui-progress">
        <div><span>{node.label}</span><strong>{node.value}%</strong></div>
        <progress aria-label={node.label} value={node.value} max={100} />
      </div>
    case 'table':
      return <div className="inline-ui-table"><table>
        <thead><tr>{node.columns.map((name, i) => <th key={i} scope="col">{name}</th>)}</tr></thead>
        <tbody>{node.rows.map((row, i) => <tr key={i}>{row.map((value, j) => <td key={j}>{value}</td>)}</tr>)}</tbody>
      </table></div>
    case 'chart':
      return node.kind === 'pie' || node.kind === 'donut' ? <Pie chart={node} /> : <Plot chart={node} />
    case 'button':
      return <button type="button" className="chip" disabled={!onAppend} onClick={() => onAppend?.(node.prompt?.trim() || node.label)}>
        {node.label}<CornerDownLeft aria-hidden="true" />
      </button>
    case 'form': return <InlineForm form={node} onAppend={onAppend} />
  }
}


function Plot({chart: {title, kind, labels, values}}: {chart: Chart}) {
  const axisNumber = new Intl.NumberFormat(locale(), {notation: 'compact', maximumSignificantDigits: 3})
  const id = useId()
  const [active, setActive] = useState(values.length - 1)
  const bar = kind === 'bar'
  const low = values.reduce((a, b) => Math.min(a, b), bar ? 0 : values[0])
  const high = values.reduce((a, b) => Math.max(a, b), bar ? 0 : values[0])
  const min = low === high ? Math.min(0, low) : low
  const max = low === high ? (high === 0 ? 1 : Math.max(0, high)) : high
  const y = (value: number) => (max - value) / (max - min) * 100
  const slot = 100 / values.length
  const x = (i: number) => (i + .5) * slot
  const points = values.map((value, i) => x(i) + ',' + y(value)).join(' ')
  const width = Math.min(12, slot * .6)
  return <div className="inline-ui-chart">
    <div className="inline-ui-caption">{title && <strong>{title}</strong>}
      <output><span>{labels[active]}</span><b>{values[active]}</b></output>
    </div>
    <div className="inline-ui-plot">
      <div className="inline-ui-axis" aria-hidden="true">
        {[max, (min + max) / 2, min].map((n, i) => <span key={i}>{axisNumber.format(n)}</span>)}
      </div>
      <div className="inline-ui-series" data-sparse={labels.length > 7}>
        <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          {[0, 50, 100].map(y => <line key={y} x1="0" x2="100" y1={y} y2={y} stroke="var(--line)" strokeDasharray="3 3" />)}
          {bar ? <>
            <line x1="0" x2="100" y1={y(0)} y2={y(0)} stroke="var(--edge)" />
            {values.map((value, i) => <rect key={i} x={x(i) - width / 2} width={width} rx=".75" ry="2"
              y={Math.min(y(0), y(value))} height={Math.abs(y(0) - y(value))} opacity={active === i ? 1 : .6} />)}
          </> : <>
            <defs><linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
              <stop stopColor="currentColor" stopOpacity=".25" /><stop offset="1" stopColor="currentColor" stopOpacity="0" />
            </linearGradient></defs>
            <polygon points={`${x(0)},100 ${points} ${x(values.length - 1)},100`} fill={`url(#${id})`} />
            <polyline points={points} fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinejoin="round" />
          </>}
        </svg>
        {labels.map((label, i) => <button key={i} type="button" aria-label={label + ' ' + values[i]} aria-pressed={i === active}
          onPointerEnter={() => setActive(i)} onFocus={() => setActive(i)} onClick={() => setActive(i)}>
          {!bar && <i style={{top: y(values[i]) + '%'}} />}
          {(labels.length <= 7 || i === 0 || i === labels.length - 1 || i === Math.floor(labels.length / 2)) && <span>{label}</span>}
        </button>)}
      </div>
    </div>
  </div>
}

function Pie({chart: {title, kind, labels, values}}: {chart: Chart}) {
  const [active, setActive] = useState(0)
  const donut = kind === 'donut'
  const total = values.reduce((sum, value) => sum + value, 0)
  let offset = 0
  const parts = values.map((value, index) => {
    const size = total ? value / total * 100 : 0
    const start = offset
    offset += size
    const weight = 100 - index * 68 / Math.max(1, values.length - 1)
    const color = `color-mix(in srgb, var(--accent) ${weight}%, var(${index % 2 ? '--foreground' : '--base'}))`
    return {size, start, color}
  })
  const arc = {cx: 50, cy: 50, r: donut ? 39 : 24, strokeWidth: donut ? 18 : 48}
  return <div className="inline-ui-chart">
    {title && <strong>{title}</strong>}
    <div className="inline-ui-pie">
      <div>
        <svg viewBox="0 0 100 100" fill="none" aria-hidden="true">
          {!total && <circle {...arc} stroke="var(--line)" />}
          {parts.map(({size, start, color}, i) => <circle key={i} {...arc} transform="rotate(-90 50 50)"
            stroke={color} pathLength={100} strokeDasharray={size + ' 100'} strokeDashoffset={-start}
            opacity={i === active ? 1 : .86} onPointerEnter={() => setActive(i)} onClick={() => setActive(i)} />)}
        </svg>
        {donut && <strong>{Math.round(parts[active].size)}%</strong>}
      </div>
      <div className="inline-ui-key">
        {parts.map(({color, size}, i) => <button type="button" key={i} aria-pressed={active === i}
          onPointerEnter={() => setActive(i)} onFocus={() => setActive(i)} onClick={() => setActive(i)}>
          <i style={{backgroundColor: color}} /><span>{labels[i]}</span><b>{values[i]}</b><small>{Math.round(size)}%</small>
        </button>)}
      </div>
    </div>
  </div>
}

function InlineForm({form, onAppend}: {form: Form; onAppend?: Append}) {
  const [reset, setReset] = useState(0)
  const [selections, setSelections] = useState<Record<number, string[]>>({})
  const [missing, setMissing] = useState<number>()
  return <form className="inline-ui-form" onReset={() => {
    setReset(reset + 1)
    setSelections({})
    setMissing(undefined)
  }} onSubmit={event => {
    event.preventDefault()
    if (!onAppend) return
    const data = new FormData(event.currentTarget)
    const lines = [form.prompt?.trim() || form.title || form.submit || t('chat.form.title')]
    for (const [i, field] of form.fields.entries()) {
      const value = field.type === 'multiselect' ? selections[i]?.join(locale() === 'en' ? ', ' : '、') : String(data.get(String(i)) ?? '').trim()
      if (field.required && !value) {
        setMissing(i)
        event.currentTarget.querySelector<HTMLInputElement>(`[data-field="${i}"] input`)?.focus()
        return
      }
      if (value) lines.push(t('chat.inline.fieldValue', { label: field.label, value }))
    }
    onAppend(lines.join('\n'))
  }}>
    {form.title && <strong>{form.title}</strong>}
    <div key={reset} className="inline-ui-fields">
      {form.fields.map((field, i) => {
        const name = field.label + (field.required ? ' *' : '')
        return <div key={i} data-field={i} onChange={() => {if (missing === i) setMissing(undefined)}}>
          {field.type === 'multiselect' ?
            <ChipSelect label={name} value={selections[i] ?? []} options={field.options?.map(value => ({value, label: value}))}
              change={items => {setSelections({...selections, [i]: items}); setMissing(undefined)}} /> :
            <label><span>{name}</span>
              {field.type === 'select' ? <select name={String(i)} required={field.required} defaultValue="">
                <option value="">{t('chat.form.select')}</option>
                {field.options?.map(option => <option key={option}>{option}</option>)}
              </select> : field.type === 'range' ? <Range field={field} name={String(i)} /> :
                <input type={field.type} name={String(i)} required={field.required}
                  {...(field.type === 'number' && {min: field.min, max: field.max, step: field.step ?? 'any'})} />}
            </label>}
          {missing === i && <small role="alert">{t('chat.form.required', { field: field.label })}</small>}
        </div>
      })}
    </div>
    <div className="inline-ui-actions">
      <button type="reset">{t('chat.form.reset')}</button>
      <button type="submit" className="primary" disabled={!onAppend}>{form.submit || t('chat.form.insert')}<CornerDownLeft aria-hidden="true" /></button>
    </div>
  </form>
}

function Range({field, name}: {field: Field; name: string}) {
  const [value, setValue] = useState(String(field.min ?? 0))
  return <span className="inline-ui-range">
    <input type="range" name={name} min={field.min} max={field.max} step={field.step} value={value} onChange={event => setValue(event.target.value)} />
    <output>{value}</output>
  </span>
}
