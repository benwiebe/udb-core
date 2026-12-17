package main

import "errors"

func elevatedReady(string) (func() error, error) {
	return nil, errors.New("elevated display startup is unavailable on macOS")
}
