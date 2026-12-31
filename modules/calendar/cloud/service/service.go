// Package service selects the calendar implementation for RPC and Agent tools.
package service

import (
	"clara/internal/selected/calendar/cloud"
	store "clara/internal/store/cloud"
)

type Factory func(*store.Store) calendar.API

func open(db *store.Store) calendar.API {
	if db == nil {
		return nil
	}
	return calendar.New(db)
}
