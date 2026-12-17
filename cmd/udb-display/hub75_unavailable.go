//go:build !linux || !cgo

package main

import "github.com/benwiebe/udb-core/internal/display/host"

func registerHardware(host.Registry) {}
