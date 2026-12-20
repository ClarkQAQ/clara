import { getLimits } from '../../../shared/api/limits'

export function wikiMarkdownLimitError(markdown: string) {
  const {wiki_bytes} = getLimits()
  if (new TextEncoder().encode(markdown).length > wiki_bytes) {
    return `Markdown 正文超过 ${wiki_bytes} 字节，请缩减正文后重试。`
  }
}
