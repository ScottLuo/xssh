package main

// version is the application version string. It is set at compile time via:
//
//	-ldflags "-X main.version=<value>"
//
// The default value "dev" is used when no LDFLAGS are provided (e.g.,
// `wails dev` or plain `go run`).
var version = "dev"
