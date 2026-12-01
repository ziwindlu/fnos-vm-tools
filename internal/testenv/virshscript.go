package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// VirshConfig describes the behaviour of a generated fake virsh executable.
type VirshConfig struct {
	// NetList is the raw stdout of `virsh net-list --all`. Empty means the
	// default network is defined, active and autostarted.
	NetList string
	// NetListAfterDefine, when set, replaces NetList after net-define has been
	// called. It lets a fake network move from "missing" to "inactive".
	NetListAfterDefine string
	// DomState is the stdout of `virsh domstate`. Empty means "shut off".
	DomState string
	// FailCommands maps a subcommand (define, net-start, net-autostart,
	// net-define, net-list, domstate) to a non-zero exit code.
	FailCommands map[string]int
	// FailOnceCommands makes the first N invocations of a subcommand fail with
	// the given code, then succeed. Useful for testing automatic rollback,
	// where the retried define must work.
	FailOnceCommands map[string]int
	// LogPath overrides the call log location.
	LogPath string
}

// VirshScript is a generated fake virsh with a recorded call log.
type VirshScript struct {
	Path    string
	LogPath string
	Dir     string
}

// NewVirshScript writes an executable fake virsh into <dir>/bin/virsh.
func NewVirshScript(t testing.TB, dir string, cfg VirshConfig) *VirshScript {
	t.Helper()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("创建 bin 目录: %v", err)
	}
	logPath := cfg.LogPath
	if logPath == "" {
		logPath = filepath.Join(dir, "virsh.log")
	}
	netList := cfg.NetList
	if netList == "" {
		netList = NetListOutput(true, true, true)
	}
	domState := cfg.DomState
	if domState == "" {
		domState = "shut off"
	}

	exitCode := func(cmd string) int {
		if code, ok := cfg.FailCommands[cmd]; ok {
			return code
		}
		return 0
	}

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set +e\n")
	fmt.Fprintf(&b, "printf '%%s\\n' \"$*\" >> %s\n", shellQuote(logPath))
	b.WriteString("case \"$1\" in\n")
	b.WriteString("  net-list)\n")
	if code := exitCode("net-list"); code != 0 {
		fmt.Fprintf(&b, "    exit %d\n", code)
	} else if cfg.NetListAfterDefine != "" {
		flag := filepath.Join(dir, ".net-defined")
		fmt.Fprintf(&b, "    if [ -f %s ]; then\n", shellQuote(flag))
		b.WriteString("      cat <<'FNVM_NETLIST'\n")
		b.WriteString(strings.TrimRight(cfg.NetListAfterDefine, "\n"))
		b.WriteString("\nFNVM_NETLIST\n")
		b.WriteString("    else\n")
		b.WriteString("      cat <<'FNVM_NETLIST'\n")
		b.WriteString(strings.TrimRight(netList, "\n"))
		b.WriteString("\nFNVM_NETLIST\n")
		b.WriteString("    fi\n")
	} else {
		b.WriteString("    cat <<'FNVM_NETLIST'\n")
		b.WriteString(strings.TrimRight(netList, "\n"))
		b.WriteString("\nFNVM_NETLIST\n")
	}
	b.WriteString("    ;;\n")
	b.WriteString("  domstate)\n")
	if code := exitCode("domstate"); code != 0 {
		fmt.Fprintf(&b, "    exit %d\n", code)
	} else {
		fmt.Fprintf(&b, "    printf '%%s\\n' %s\n", shellQuote(domState))
	}
	b.WriteString("    ;;\n")
	for _, cmd := range []string{"define", "net-start", "net-autostart", "net-define"} {
		fmt.Fprintf(&b, "  %s)\n", cmd)
		if cmd == "net-define" && cfg.NetListAfterDefine != "" {
			flag := filepath.Join(dir, ".net-defined")
			fmt.Fprintf(&b, "    touch %s\n", shellQuote(flag))
		}
		switch {
		case exitCode(cmd) != 0:
			fmt.Fprintf(&b, "    exit %d\n", exitCode(cmd))
		case cfg.FailOnceCommands[cmd] > 0:
			counter := filepath.Join(dir, ".count-"+cmd)
			fmt.Fprintf(&b, "    n=0\n")
			fmt.Fprintf(&b, "    [ -f %s ] && n=$(cat %s)\n", shellQuote(counter), shellQuote(counter))
			b.WriteString("    n=$((n+1))\n")
			fmt.Fprintf(&b, "    printf '%%s' \"$n\" > %s\n", shellQuote(counter))
			fmt.Fprintf(&b, "    if [ \"$n\" -le %d ]; then exit 1; fi\n", cfg.FailOnceCommands[cmd])
			b.WriteString("    exit 0\n")
		default:
			b.WriteString("    exit 0\n")
		}
		b.WriteString("    ;;\n")
	}
	b.WriteString("  *)\n    exit 0\n    ;;\n")
	b.WriteString("esac\n")

	path := filepath.Join(binDir, "virsh")
	if err := os.WriteFile(path, []byte(b.String()), 0o755); err != nil {
		t.Fatalf("写入假 virsh: %v", err)
	}
	return &VirshScript{Path: path, LogPath: logPath, Dir: binDir}
}

// Log returns the recorded calls, one per line.
func (v *VirshScript) Log(t testing.TB) []string {
	t.Helper()
	data, err := os.ReadFile(v.LogPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("读取假 virsh 日志: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
