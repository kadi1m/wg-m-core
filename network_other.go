//go:build !linux

package main

import (
	"errors"
	"net/http"
	"time"
)

func newNetwork() (Network, error) {
	return nil, errors.New("wg-m-core runs on Linux only (use the container image)")
}

func lockData(string) (func(), error) { return func() {}, nil }

func tunnelClient(string, time.Duration) *http.Client { return &http.Client{} }
