package tray

import (
	"clara/internal/selected/devices/code"
	"fmt"
	"io"
)

func PrintLoginLink(stderr io.Writer, link deviceagent.LoginLink) {
	if link.UserCode == "" {
		fmt.Fprintln(stderr, "Open this link to sign in to Clara Cloud:", link.URL)
		return
	}
	fmt.Fprintln(stderr, link.Message())
}
