import { getLimits } from '../../../shared/api/limits'

export function wikiMarkdownLimitError(markdown: string) {
  const {text_bytes} = getLimits()
  if (new TextEncoder().encode(markdown).length > text_bytes) {
    return `Markdown 正文超过 ${text_bytes} 字节，请缩减正文后重试。`
  }
}
