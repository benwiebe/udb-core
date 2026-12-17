package main

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/benwiebe/udb-core/internal/launch"
)

func elevatedReady(account string) (func() error, error) {
	var id launch.Identity
	if err := json.Unmarshal([]byte(account), &id); err != nil {
		return nil, err
	}
	if id.UID == 0 {
		return nil, errors.New("display worker requires a non-root runtime account")
	}
	pipe := os.NewFile(4, "display worker readiness")
	return func() error {
		defer pipe.Close()
		if err := id.Drop(); err != nil {
			return err
		}
		_, err := pipe.Write([]byte{launch.DisplayReady})
		return err
	}, nil
}
