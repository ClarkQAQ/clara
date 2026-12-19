import { lazy, Suspense } from 'react'

const MarkdownView = lazy(() => import('./markdown'))
export function Markdown({ text, ...props }: React.ComponentProps<typeof MarkdownView>) {
  return <Suspense fallback={<p>{text}</p>}><MarkdownView text={text} {...props} /></Suspense>
}
