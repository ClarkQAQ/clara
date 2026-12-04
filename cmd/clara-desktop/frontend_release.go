//go:build darwin && desktop && cgo && !desktopdev

package main

import "clara/internal/desktop"

const desktopProfileName = appName

func frontendDevURL() string {
	return ""
}

func desktopCredentials(_, service string) desktop.Credentials {
	return keychainCredentials{service: service}
}
