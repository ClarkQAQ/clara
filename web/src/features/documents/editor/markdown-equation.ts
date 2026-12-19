import katex from 'katex'
import 'katex/dist/katex.min.css'

export function renderEquation(dom: HTMLElement, latex: string, displayMode: boolean) {
  const content = katex.renderToString(latex, {displayMode, throwOnError:true})
  dom.innerHTML = content
}
