package server

import (
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/cloud/cloud/endpoint"
	pages "clara/internal/selected/knowledge/cloud/rpc"
)

type Context = endpoint.Context

type Server struct {
	Context      `do:""`
	methods      cloudMethodsState
	pagePresence pages.Presence
	pageEvents   pageConnections
}

var _ cloudv1connect.CloudServiceHandler = (*endpoints)(nil)

type endpoints struct {
	state *Server
	*Context
	cloudMethods
}

func (s *Server) endpoints() *endpoints {
	return &endpoints{state: s, Context: &s.Context, cloudMethods: s.methods.bind(&s.Context)}
}
