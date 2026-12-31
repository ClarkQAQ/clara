package tray

import (
	"context"
	"os"

	"github.com/godbus/dbus/v5"
)

func hasDesktop(ctx context.Context) bool {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	// The tray library succeeds even when no panel can display its menu.
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false
	}
	defer conn.Close()
	const watcher = "org.kde.StatusNotifierWatcher"
	obj := conn.Object(watcher, "/StatusNotifierWatcher")
	var host dbus.Variant
	err = obj.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, watcher, "IsStatusNotifierHostRegistered").Store(&host)
	return err == nil && host.Value() == true
}
