//go:build desktop

package web

import _ "embed"

//go:embed public/assets/clara/app-icon-512.png
var desktopAppIcon []byte

//go:embed public/assets/clara/favicon-32.png
var desktopMenuIcon []byte

func DesktopIcons() (app, menu []byte) {
	return desktopAppIcon, desktopMenuIcon
}
