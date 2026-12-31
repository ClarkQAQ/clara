// Package transport supplies the authenticated context shared by RPC modules.
package transport

import (
	"context"
	"net/http"

	"clara/internal/selected/account/cloud/profiles"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"github.com/samber/do/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Host struct {
	Services         do.Injector
	StorageError     func(context.Context, error) error
	SecretsConfigKey string
	DB               *store.Store
	Account          func(context.Context, http.Header) (profiles.AccountProfile, error)
	RPCError         func(context.Context, error) error
	Error            func(connect.Code, error) *connect.Error
	PublicError      func(connect.Code, string, string) *connect.Error
}

type Service func(Host, ...connect.HandlerOption) (string, http.Handler, protoreflect.ServiceDescriptor)

func Response[T any](value *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(value), nil
}
