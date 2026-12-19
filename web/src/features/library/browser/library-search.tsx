import { SearchIcon } from '../../../shared/ui/openai-icons'

export function LibrarySearch({label, value, change}: {label: string; value: string; change: (term: string) => void}) {
  return <label className="library-search"><SearchIcon aria-hidden="true" />
    <input aria-label={label} placeholder="搜索" value={value} onChange={event => change(event.target.value)} />
  </label>
}
