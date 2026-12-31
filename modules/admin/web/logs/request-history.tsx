import { createRef, PureComponent } from 'react'
import type { AccountReference, ListRequestLogsResponse, RequestLog } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { RequestTable } from './admin-request-detail'

type HistoryProps = {
  label: string
  data: ListRequestLogsResponse
  details: (entry: RequestLog) => void
  account: (account: AccountReference) => void
}
type ScrollAnchor = {scroller: HTMLElement; row: Element; top: number}

export class RequestHistory extends PureComponent<HistoryProps> {
  private table = createRef<HTMLDivElement>()

  getSnapshotBeforeUpdate(previous: HistoryProps): ScrollAnchor | null {
    const table = this.table.current
    if (!table || previous.data.running === this.props.data.running) return null
    const scroller = table.closest<HTMLElement>('.page-content')
    if (!scroller) return null
    const top = scroller.getBoundingClientRect().top
    if (table.getBoundingClientRect().top >= top) return null
    const rows = table.querySelector('tbody')?.rows
    if (!rows) return null
    let low = 0
    let high = rows.length
    while (low < high) {
      const mid = Math.floor((low + high) / 2)
      if (rows[mid].getBoundingClientRect().bottom <= top) low = mid + 1
      else high = mid
    }
    const row = rows[low]
    return row ? {scroller, row, top: row.getBoundingClientRect().top} : null
  }

  componentDidUpdate(_props: HistoryProps, _state: unknown, anchor: ScrollAnchor | null) {
    if (anchor?.row.isConnected) anchor.scroller.scrollTop += anchor.row.getBoundingClientRect().top - anchor.top
  }

  render() {
    const {label, data, details, account} = this.props
    return <div ref={this.table}>
      <RequestTable label={label} entries={data.entries} details={details} account={account} />
    </div>
  }
}
