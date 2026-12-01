package cli

import (
	"errors"
	"fmt"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// Exit codes are a stable contract; see README and the fnvm specification.
const (
	ExitOK           = 0
	ExitRuntime      = 1
	ExitUsage        = 2
	ExitPrecondition = 3
	ExitConflict     = 4
)

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usageErrorf(format string, args ...any) error {
	return &exitError{code: ExitUsage, err: fmt.Errorf(format, args...)}
}

func preconditionErrorf(format string, args ...any) error {
	return &exitError{code: ExitPrecondition, err: fmt.Errorf(format, args...)}
}

// ExitCode maps an error to the documented process exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	switch {
	case errors.Is(err, vm.ErrNotFound), errors.Is(err, vm.ErrAmbiguous):
		return ExitUsage
	case errors.Is(err, engine.ErrNoBackup):
		return ExitUsage
	case errors.Is(err, libvirtxml.ErrUnsupportedInterface), errors.Is(err, engine.ErrPrecondition):
		return ExitPrecondition
	case errors.Is(err, engine.ErrConflict):
		return ExitConflict
	default:
		return ExitRuntime
	}
}
