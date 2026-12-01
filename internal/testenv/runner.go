package testenv

import (
	"errors"
	"strings"
)

// FakeRunner is an in-memory implementation of virsh.Runner. Calls are recorded
// in order so tests can assert the exact command sequence and arguments.
type FakeRunner struct {
	Outputs   map[string][]byte
	Errors    map[string]error
	FailTimes map[string]int
	Calls     [][]string
}

// NewFakeRunner returns a runner that succeeds with empty output.
func NewFakeRunner() *FakeRunner {
	return &FakeRunner{
		Outputs:   map[string][]byte{},
		Errors:    map[string]error{},
		FailTimes: map[string]int{},
	}
}

// SetOutput sets the stdout for the command with the given argument key
// (arguments joined with a single space).
func (f *FakeRunner) SetOutput(key, output string) {
	f.Outputs[key] = []byte(output)
}

// SetError makes the command with the given argument key fail.
func (f *FakeRunner) SetError(key string, err error) {
	f.Errors[key] = err
}

// Run implements virsh.Runner.
func (f *FakeRunner) Run(args ...string) ([]byte, error) {
	call := append([]string(nil), args...)
	f.Calls = append(f.Calls, call)
	key := strings.Join(call, " ")
	if remaining, ok := f.FailTimes[key]; ok && remaining > 0 {
		f.FailTimes[key] = remaining - 1
		return nil, ErrFake
	}
	if err, ok := f.Errors[key]; ok {
		return f.Outputs[key], err
	}
	return f.Outputs[key], nil
}

// Joined returns the recorded calls as printable strings.
func (f *FakeRunner) Joined() []string {
	out := make([]string, len(f.Calls))
	for i, call := range f.Calls {
		out[i] = strings.Join(call, " ")
	}
	return out
}

// Has reports whether a recorded call starts with prefix.
func (f *FakeRunner) Has(prefix string) bool {
	for _, call := range f.Joined() {
		if call == prefix || strings.HasPrefix(call, prefix+" ") {
			return true
		}
	}
	return false
}

// NetListHeader is the table header virsh prints for `net-list --all`.
const NetListHeader = " Name      State    Autostart   Persistent\n" +
	"--------------------------------------------------\n"

// NetListOutput builds a `virsh net-list --all` table for the default network.
func NetListOutput(defined, active, autostart bool) string {
	out := NetListHeader
	if defined {
		state := "inactive"
		if active {
			state = "active"
		}
		auto := "no"
		if autostart {
			auto = "yes"
		}
		out += " default   " + state + "   " + auto + "         yes\n"
	}
	return out
}

// ErrFake is a convenient injected error.
var ErrFake = errors.New("testenv: injected failure")
