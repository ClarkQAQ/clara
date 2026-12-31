package share

import (
	ent "clara/ent/cloud"
	"clara/internal/selected/sharing/contract"
	storage "clara/internal/selected/storage/cloud/share"
)

var Pages = contract.Target{
	Summary: func(node *ent.File) (string, string, bool) { return node.LibraryName, "page", !node.LibraryHidden },
	Access:  storage.Access,
	Grant:   storage.Grant,
}
