package main

//go:generate -command buf bun --cwd ../.. web/node_modules/.bin/buf
//go:generate buf lint
//go:generate buf generate
