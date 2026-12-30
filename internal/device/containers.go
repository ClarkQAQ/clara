package device

import (
	"clara/internal/composer"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"context"
)

type Containers interface {
	References(context.Context, string) ([]composer.Device, error)
	Files(context.Context, string, string) (corefs.FS, func() error, error)
	Writable(context.Context, string, string) error
	CrossVolume(context.Context, string, string, string, string) (bool, error)
	Command(context.Context, string, string, shell.Spec) (shell.CommandResult, error)
	Terminal(context.Context, string, string, terminal.Request) (terminal.Frame, error)
}
