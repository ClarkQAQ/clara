import mermaid from 'mermaid'

mermaid.initialize({
  startOnLoad:false,
  suppressErrorRendering:true,
  theme:getComputedStyle(document.documentElement).colorScheme === 'dark' ? 'dark' : 'default',
})

export async function renderDiagram(source: string) {
  const {svg} = await mermaid.render('diagram-' + crypto.randomUUID(), source)
  return svg
}
