export function changedRange(base:string, next:string) {
  let start = 0
  while (start < Math.min(base.length,next.length) && base[start] === next[start]) start++
  // Keep replacements on code-point boundaries, using UTF-16 offsets like the editors.
  if (start && /[\uDC00-\uDFFF]/.test(base[start] ?? '')) start--
  let end = base.length
  let tail = next.length
  while (end > start && tail > start && base[end - 1] === next[tail - 1]) {
    end--
    tail--
  }
  if (end < base.length && /[\uDC00-\uDFFF]/.test(base[end])) {
    end++
    tail++
  }
  return {start,end,text:next.slice(start,tail)}
}

export function mergeSource(base:string, local:string, remote:string) {
  if (base === local || local === remote) return remote
  if (base === remote) return local
  const a = changedRange(base,local)
  const b = changedRange(base,remote)
  const [first,last] = a.start < b.start ? [a,b] : [b,a]
  if (first.start === last.start || first.end > last.start) return
  return base.slice(0,first.start) + first.text + base.slice(first.end,last.start) + last.text + base.slice(last.end)
}

export function mapOffset(base:string, next:string, offset:number) {
  const {start,end,text} = changedRange(base,next)
  if (offset <= start) return offset
  if (offset >= end) return offset + start + text.length - end
  return start + text.length
}
