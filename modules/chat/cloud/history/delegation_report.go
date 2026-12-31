package history

import "slices"

type ReportBatchReceipt struct {
	Purpose string   `json:"purpose"`
	Reports []string `json:"reports"`
}

func (in SendOutput) ReportReceipt() ReportBatchReceipt {
	if len(in.ReportIDs) > 0 && in.Purpose == "" {
		in.Purpose = "result"
	}
	refs := slices.Clone(in.ReportIDs)
	slices.Sort(refs)
	return ReportBatchReceipt{in.Purpose, refs}
}
