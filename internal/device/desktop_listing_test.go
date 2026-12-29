package device

import (
	"testing"

	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func TestDesktopListingRejectsGapsAndTruncation(t *testing.T) {
	entries := []corefs.Entry{{Name: "item"}}
	for _, frame := range []appwire.DesktopResponse{
		{Offset: 0}, {Offset: 2}, {Offset: 1, More: true}, {Offset: 1, Entries: entries},
		{Offset: 1, Error: "missing status"}, {Offset: 1, More: true, Entries: entries, Code: errs.CodeInternal},
	} {
		reply := desktopReply{listing: true, done: make(chan appwire.DesktopResponse, 1)}
		if reply.accept(appwire.DesktopResponse{More: true, Entries: entries}) || !reply.accept(frame) {
			t.Fatalf("did not reject %+v", frame)
		}
		if result := <-reply.done; result.Code == "" || len(result.Entries) > 0 {
			t.Fatalf("returned partial directory: %+v", result)
		}
	}
}

func TestLegacyDesktopRejectsExclusiveOperations(t *testing.T) {
	link := &desktopLink{}
	if err := CheckDesktopTransfer(link, false); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	if err := link.RenameNoReplace(t.Context(), "/a", "/b"); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	if err := link.Mkdir(t.Context(), "/a", 0755); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	link.hello.FileTransfers = true
	if err := CheckDesktopTransfer(link, false); err != nil {
		t.Fatal(err)
	}
	if err := link.RemoveVerified(t.Context(), "/a", corefs.Removal{}); !errs.IsCode(err, errs.CodeUnsupported) {
		t.Fatal(err)
	}
	link.hello.VerifiedRemoval = true
	if err := CheckDesktopTransfer(link, true); err != nil || link.sequence != 0 {
		t.Fatalf("capability check sent %d requests: %v", link.sequence, err)
	}
}
