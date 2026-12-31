package changes

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/calendarentry"
	"clara/internal/store/pagechange"
)

func Source() pagechange.Definition {
	return pagechange.Definition{
		Topic:  "calendar",
		Attach: func(c *ent.Client, h ent.Hook) { c.CalendarEntry.Use(h) },
		Owners: func(ctx context.Context, c *ent.Client, ids []string) ([]string, error) {
			return c.CalendarEntry.Query().Where(calendarentry.IDIn(ids...)).Select(calendarentry.FieldAccountID).Strings(ctx)
		},
	}
}
