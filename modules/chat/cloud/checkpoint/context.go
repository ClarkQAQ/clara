package checkpoint

import "clara/pkg/model"

// A tool schedules replacement of the observed prefix; the next step retains
// new tool results and steering appended after that prefix.
type Rewrite struct {
	Anchors   []int `json:",omitempty"`
	History   []model.Message
	Prefix    int
	Operation string `json:",omitempty"`
}
