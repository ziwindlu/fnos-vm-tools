// Package virsh adapts the libvirt shell client: it runs commands and parses
// the human-oriented tables that virsh prints.
//
// Parsing is deliberately tolerant: column order, column name casing, extra
// blank lines and separator rows differ between libvirt versions and locales.
package virsh

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// Runner is the process execution seam used by the rest of the tool. The real
// implementation is ExecRunner; tests inject fakes.
type Runner interface {
	Run(args ...string) (stdout []byte, err error)
}

// ExecRunner runs the real virsh binary.
type ExecRunner struct {
	// Bin is the virsh executable path; empty means "virsh" from PATH.
	Bin string
}

// Run executes virsh with args and returns its stdout.
func (r ExecRunner) Run(args ...string) ([]byte, error) {
	bin := r.Bin
	if bin == "" {
		bin = "virsh"
	}
	cmd := exec.Command(bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), &CommandError{
			Args:   args,
			Stderr: strings.TrimSpace(stderr.String()),
			Err:    err,
		}
	}
	return stdout.Bytes(), nil
}

// CommandError is returned when a virsh invocation exits non-zero.
type CommandError struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *CommandError) Error() string {
	if e.Stderr != "" {
		return fmt.Sprintf("virsh %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Stderr)
	}
	return fmt.Sprintf("virsh %s: %v", strings.Join(e.Args, " "), e.Err)
}

func (e *CommandError) Unwrap() error { return e.Err }

// ParseDomState extracts the domain state from `virsh domstate` output.
// Empty output means the state could not be determined ("unknown").
func ParseDomState(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return "unknown"
}

// Network is one row of `virsh net-list --all`.
type Network struct {
	Name       string
	State      string
	Autostart  string
	Persistent string
}

// ParseNetList parses `virsh net-list --all` table output. It tolerates
// different column orders, header casing, blank lines and separator rows. When
// no recognisable header is present it falls back to positional parsing.
func ParseNetList(out []byte) []Network {
	lines := strings.Split(string(out), "\n")
	columns := map[string]int{}
	headerFound := false
	var networks []Network

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isSeparator(trimmed) {
			continue
		}
		fields := strings.Fields(trimmed)
		if !headerFound {
			lower := make([]string, len(fields))
			for i, f := range fields {
				lower[i] = strings.ToLower(f)
			}
			if contains(lower, "name") && contains(lower, "state") {
				for i, f := range lower {
					columns[f] = i
				}
				headerFound = true
			}
			continue
		}
		get := func(name string) string {
			idx, ok := columns[name]
			if !ok || idx >= len(fields) {
				return ""
			}
			return fields[idx]
		}
		name := get("name")
		if name == "" {
			continue
		}
		networks = append(networks, Network{
			Name:       name,
			State:      get("state"),
			Autostart:  get("autostart"),
			Persistent: get("persistent"),
		})
	}
	if headerFound {
		return networks
	}

	// No header: keep the classic positional order (name, state, autostart,
	// persistent) and skip anything that does not look like a row.
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isSeparator(trimmed) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 || strings.EqualFold(fields[0], "name") {
			continue
		}
		n := Network{Name: fields[0], State: fields[1]}
		if len(fields) > 2 {
			n.Autostart = fields[2]
		}
		if len(fields) > 3 {
			n.Persistent = fields[3]
		}
		networks = append(networks, n)
	}
	return networks
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func isSeparator(line string) bool {
	if line == "" {
		return false
	}
	for _, r := range line {
		switch r {
		case '-', '=', '+', '_', ' ':
		default:
			return false
		}
	}
	return true
}
