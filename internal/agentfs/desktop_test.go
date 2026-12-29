package agentfs

import "testing"

func TestDesktopWorkspacePaths(t *testing.T) {
	files := Files{RemoteAllowed: true, Cwd: "device://laptop/d:/Users/One%20User/project"}
	for _, tc := range []struct{ input, uri, root string }{
		{"../notes.txt", "device://laptop/d:/Users/One%20User/notes.txt", "device://laptop/d:"},
		{"device://laptop/D:/", "device://laptop/D:", "device://laptop/D:"},
		{"device://other/home/user", "device://other/home/user", "device://other/"},
		{"ssh://laptop/d:/notes.txt", "sftp://laptop/d:/notes.txt", "sftp://laptop/"},
		{"sftp://laptop/d:/notes.txt", "sftp://laptop/d:/notes.txt", "sftp://laptop/"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			canonical, err := files.ResolvePath(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			// Canonical paths must keep their original device even after a cwd change.
			other := Files{RemoteAllowed: true, Cwd: "ssh://another/tmp"}
			target, err := other.target(canonical)
			if err != nil || target.String() != tc.uri {
				t.Fatalf("resolved %q as %q, %v", canonical, target.String(), err)
			}
			root := target.instructionRoot()
			want, err := other.ResolvePath(tc.root)
			if err != nil || root != want {
				t.Fatalf("instruction root = %q, want %q, %v", root, want, err)
			}
		})
	}
}
