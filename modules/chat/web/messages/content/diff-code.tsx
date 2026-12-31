import { t } from '../../../../../web/src/shared/i18n'
export function DiffLines({ text }: { text: string }) {
  return (
    <>
      {text.split(/(?<=\n)/).map((line, index) => {
        const kind = /^(?:diff |index |--- |\+\+\+ |@@)/.test(line)
          ? 'header'
          : line.startsWith('+')
            ? 'added'
            : line.startsWith('-')
              ? 'removed'
              : 'context'
        return (
          <span className={'diff-line diff-' + kind} key={index}>
            {line}
          </span>
        )
      })}
    </>
  )
}

export function ToolOutput({ text, truncated }: { text: string; truncated: boolean }) {
  const blocks = [...text.matchAll(/^(`{3,}|~{3,})(?:diff|patch)[^\S\n]*\n([\s\S]*?)^\1[^\S\n]*(?:\n|$)/gm)]
  let offset = 0
  const children = []
  for (const block of blocks) {
    children.push(text.slice(offset, block.index))
    const start = block[0].indexOf('\n') + 1
    children.push(
      <code className="diff-code" key={block.index}>
        {block[0].slice(0, start)}
        <DiffLines text={block[2]} />
        {block[0].slice(start + block[2].length)}
      </code>,
    )
    offset = block.index + block[0].length
  }
  children.push(text.slice(offset))
  return (
    <pre aria-label={t('chat.output.tool')}>
      {children}
      {truncated && t('chat.output.truncated')}
    </pre>
  )
}
