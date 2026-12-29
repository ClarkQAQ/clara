package core

import "clara/pkg/tool/catalog"

// ToolGroup is shared by activity events and Code Mode discovery.
func ToolGroup(name string) string { return catalog.Group(name) }
