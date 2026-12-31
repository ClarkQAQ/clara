import { t } from '../../../../web/src/shared/i18n'
import { getLimits } from '../../../../web/src/shared/api/limits'

export function wikiMarkdownLimitError(markdown: string) {
  const {text_bytes} = getLimits()
  if (new TextEncoder().encode(markdown).length > text_bytes) {
    return () => t('documents.markdownLimit', { limit: text_bytes })
  }
}
