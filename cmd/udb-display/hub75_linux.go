//go:build cgo

package main

import (
	"github.com/benwiebe/udb-core/internal/display/host"
	"github.com/benwiebe/udb-core/internal/display/hub75"
)

func registerHardware(drivers host.Registry) {
	drivers["hub75"] = host.Driver{Open: hub75.Open, ElevatedStartup: true}
}
