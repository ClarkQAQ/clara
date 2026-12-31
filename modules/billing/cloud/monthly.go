package billing

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/localtime"
)

// The original start determines the local day and clock even after a short
// month or a daylight saving transition moved the preceding boundary.
func nextMonthlyEnd(start, previous int64, zone *time.Location) int64 {
	anchor := time.UnixMilli(start).In(zone)
	current := time.UnixMilli(previous).In(zone)
	year, month := current.Year(), current.Month()+1
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := min(anchor.Day(), last)
	wall := time.Date(year, month, day, anchor.Hour(), anchor.Minute(), anchor.Second(), anchor.Nanosecond(), time.UTC)

	// Try the earlier offset first to choose the first occurrence of a repeated
	// time. In a gap neither offset matches, so retain the forward-shifted time.
	_, before := wall.Add(-24 * time.Hour).In(zone).Zone()
	candidate := wall.Add(-time.Duration(before) * time.Second).In(zone)
	if _, after := candidate.Zone(); after != before {
		other := wall.Add(-time.Duration(after) * time.Second).In(zone)
		if _, offset := other.Zone(); offset == after {
			return other.UnixMilli()
		}
	}
	return candidate.UnixMilli()
}

type billingMonth struct {
	anchor, end int64
	timezone    string
}

func monthlyPeriod(ctx context.Context, tx *ent.Tx, account string, start int64, renewal *ent.BillingSubscription) (billingMonth, error) {
	anchor := start
	var zone *time.Location
	var err error
	if renewal != nil && renewal.MonthlyTimezone != "" {
		anchor = renewal.MonthlyAnchor
		if anchor == 0 {
			anchor = renewal.StartsAt
		}
		zone, err = localtime.Load(renewal.MonthlyTimezone)
	} else {
		// A fixed-term subscription starts its first calendar month at its prior expiry.
		zone, err = store.AccountTimezone(ctx, tx.AccountPreference, account)
	}
	if err != nil {
		return billingMonth{}, err
	}
	return billingMonth{anchor: anchor, end: nextMonthlyEnd(anchor, start, zone), timezone: zone.String()}, nil
}
