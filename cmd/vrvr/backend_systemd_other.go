//go:build !linux

package main

import "errors"

const systemdAvailable = false

type systemdBackend struct{ backend }

func newSystemd() (*systemdBackend, error) { return nil, errors.New("systemd backend: Linux only") }
