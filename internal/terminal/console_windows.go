package terminal

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

func setupTerminal(in, out *os.File) (func() error, error) {
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, err
	}
	restoreInput := func() error { return term.Restore(int(in.Fd()), state) }
	inHandle, outHandle := windows.Handle(in.Fd()), windows.Handle(out.Fd())
	var inputMode, outputMode uint32
	if err := windows.GetConsoleMode(inHandle, &inputMode); err != nil {
		return nil, errors.Join(err, restoreInput())
	}
	// Quick Edit can freeze reads. ConPTY enables mouse reporting if mouse input remains on when Quick Edit is disabled.
	inputMode = (inputMode | windows.ENABLE_EXTENDED_FLAGS | windows.ENABLE_WINDOW_INPUT) &^ (windows.ENABLE_QUICK_EDIT_MODE | windows.ENABLE_MOUSE_INPUT)
	if err := windows.SetConsoleMode(inHandle, inputMode); err != nil {
		return nil, errors.Join(err, restoreInput())
	}
	if err := windows.GetConsoleMode(outHandle, &outputMode); err != nil {
		return nil, errors.Join(err, restoreInput())
	}
	if err := windows.SetConsoleMode(outHandle, outputMode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return nil, errors.Join(err, restoreInput())
	}
	return func() error {
		return errors.Join(windows.SetConsoleMode(outHandle, outputMode), restoreInput())
	}, nil
}

func resizeEvents(_ chan os.Signal) func() {
	return func() {} // readInput receives resize records from the console.
}
