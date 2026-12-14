package appwire

import "slices"

const TaskPageSize = 64

type TaskRecord struct {
	Sequence int64  `json:"sequence,string"`
	Text     string `json:"text"`
}

type TaskPage struct {
	Events []TaskRecord `json:"events"`
	More   bool         `json:"more"`
}

// Keep the newest records when paging backwards and the oldest when catching up.
func TaskHistory[T any](rows []T, forward bool, record func(T) TaskRecord) TaskPage {
	page := TaskPage{Events: []TaskRecord{}}
	bytes := 0
	for _, row := range rows {
		item := record(row)
		bytes += len(item.Text)
		if len(page.Events) == TaskPageSize || len(page.Events) > 0 && bytes > 768<<10 {
			page.More = true
			break
		}
		page.Events = append(page.Events, item)
	}
	if !forward {
		slices.Reverse(page.Events)
	}
	return page
}
