package calendar

import (
	"context"

	"clara/internal/db/ent"
	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/entstore"
)

const searchReindexBatchSize = 100

// ReindexSearch removes retired location fields from legacy search indexes.
func (s *Service) ReindexSearch(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	var after string
	for {
		var scanned int
		err := s.db.Write(ctx, func(tx *ent.Tx) error {
			rows, err := tx.CalendarEntry.Query().Where(calendarentry.IDGT(after), calendarentry.LocationNEQ("")).
				Order(calendarentry.ByID()).Limit(searchReindexBatchSize).
				Select(calendarentry.FieldID, calendarentry.FieldTitle, calendarentry.FieldNotes, calendarentry.FieldVersion, calendarentry.FieldSearchText).All(ctx)
			if err != nil {
				return err
			}
			scanned = len(rows)
			for _, row := range rows {
				searchText := entrySearchText(row.Title, row.Notes)
				if searchText != row.SearchText {
					if err := tx.CalendarEntry.Update().Where(calendarentry.IDEQ(row.ID), calendarentry.VersionEQ(row.Version)).
						SetSearchText(searchText).Exec(ctx); err != nil {
						return err
					}
				}
				after = row.ID
			}
			return nil
		})
		if err != nil || scanned < searchReindexBatchSize {
			return err
		}
	}
}
