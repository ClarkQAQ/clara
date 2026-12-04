//go:build darwin && desktop && cgo && desktopdev

package main

import (
	"os"

	"clara/internal/desktop"
)

const desktopProfileName = appName + " Dev"

func frontendDevURL() string {
	return os.Getenv("FRONTEND_DEVSERVER_URL")
}

func desktopCredentials(home, _ string) desktop.Credentials {
	return desktop.DevelopmentCredentials(home)
}
