//go:build !windows

package main

import "context"

func runFromExplorer(context.Context) bool { return false }
