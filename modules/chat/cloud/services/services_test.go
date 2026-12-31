package services

import (
	"log/slog"
	"testing"

	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"github.com/samber/do/v2"
)

func TestWithoutAgent(t *testing.T) {
	i := do.New(Register)
	do.ProvideValue(i, new(store.Store))
	do.ProvideValue(i, new(host.Policy))
	do.ProvideValue(i, new(host.Storage))
	do.ProvideValue(i, new(host.Channels))
	do.ProvideValue(i, new(host.AutomationKeys))
	do.ProvideValue(i, new(host.ImageKeys))
	do.ProvideValue(i, slog.Default())
	s, err := do.Invoke[*Services](i)
	if err != nil {
		t.Fatal(err)
	}
	if s.Workers != nil || s.Ticks != nil || s.Inspection != nil || s.Conversations == nil || s.Preferences == nil {
		t.Fatal("unexpected execution or missing shared service")
	}
}
