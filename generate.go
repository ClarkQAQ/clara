package main

//go:generate go tool buf generate
//go:generate go tool buf generate --template buf.openapi.gen.yaml --path proto/clara/v1/cloud.proto
