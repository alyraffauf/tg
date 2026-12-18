// Package app coordinates ticket, discussion and repository operations.
package app

import (
	"io"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

// Service adds repository and ticket operations to the shared clients.
type Service struct {
	backend.Client
}

// NewWithOptions wires up a service for a command invocation.
func NewWithOptions(appviewHost string, opts backend.Options) *Service {
	s := new(Service)
	s.Init(appviewHost, opts)
	return s
}

// NewWithStreams uses the default request timeout and the supplied command streams.
func NewWithStreams(appviewHost string, stdout, stderr io.Writer) *Service {
	return NewWithOptions(appviewHost, backend.Options{Stdout: stdout, Stderr: stderr})
}
