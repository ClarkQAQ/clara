package server

import (
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func TestAccountRPCAuthenticatesBeforeDispatch(t *testing.T) {
	s := new(Server)
	if msg, err := s.GetMessageQueue(t.Context(), connect.NewRequest(&v1.GetMessageQueueRequest{})); msg != nil || connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("query returned %v, %v", msg, err)
	}
	if msg, err := s.DeleteFile(t.Context(), connect.NewRequest(&v1.DeleteFileRequest{})); msg != nil || connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("action returned %v, %v", msg, err)
	}
}

func TestAppendMappedPreservesEmptyList(t *testing.T) {
	identity := func(v int) int { return v }
	if got := appendMapped(nil, []int{}, identity); got != nil {
		t.Fatalf("nil list became %#v", got)
	}
	if got := appendMapped([]int{}, nil, identity); got == nil {
		t.Fatal("empty list became nil")
	}
}
