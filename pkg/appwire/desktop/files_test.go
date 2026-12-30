package desktop

import (
	"context"
	"io"
	"testing"

	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func TestLegacyDesktopRejectsExclusiveOperations(t *testing.T) {
	var calls int
	link := &Files{Call: func(context.Context, appwire.DesktopRequest, io.Reader) (appwire.DesktopResponse, error) {
		calls++
		return appwire.DesktopResponse{}, nil
	}}
	if err := CheckTransfer(link, false); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	if err := link.RenameNoReplace(t.Context(), "/a", "/b"); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	if err := link.Mkdir(t.Context(), "/a", 0755); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	link.Hello.FileTransfers = true
	if err := CheckTransfer(link, false); err != nil {
		t.Fatal(err)
	}
	if err := link.RemoveVerified(t.Context(), "/a", corefs.Removal{}); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	link.Hello.VerifiedRemoval = true
	if err := CheckTransfer(link, true); err != nil || calls != 0 {
		t.Fatalf("capability check sent %d requests: %v", calls, err)
	}
}
