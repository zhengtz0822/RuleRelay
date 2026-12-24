//go:build !windows

package main

import (
	"context"
	"errors"
	"rule-relay/internal/wire"
)

func runTun(context.Context, clientConfig, *wire.Snapshot) error {
	return errors.New("automatic TUN routing is available on Windows")
}
