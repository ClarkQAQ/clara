import { common, createLowlight } from 'lowlight'

const lowlight = createLowlight(common)

export function highlight(language: string, text: string) {
  const spans: {from:number; to:number; style:string}[] = []
  if (!language || !lowlight.registered(language)) return spans
  const tree = lowlight.highlight(language, text)
  let from = 0
  function visit(nodes: typeof tree.children, style = '') {
    for (const node of nodes) {
      if (node.type === 'element') {
        const names = node.properties.className
        visit(node.children, Array.isArray(names) ? names.join(' ') : style)
      } else if (node.type === 'text') {
        const to = from + node.value.length
        if (style) spans.push({from, to, style})
        from = to
      }
    }
  }
  visit(tree.children)
  return spans
}
