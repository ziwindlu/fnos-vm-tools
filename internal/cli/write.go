package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
)

// newEngineFor builds an engine wired to the real filesystem and, unless
// --no-virsh was given, to the configured virsh binary.
func newEngineFor(opts *Options) *engine.Engine {
	eng := &engine.Engine{FS: engine.RealFS{}, LibvirtDir: libvirtDir(opts)}
	if !opts.NoVirsh {
		bin := strings.TrimSpace(opts.Virsh)
		if bin == "" {
			bin = "virsh"
		}
		eng.Runner = virsh.ExecRunner{Bin: bin}
	}
	return eng
}

func encodeJSON(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func displayName(title, name string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return name
}

// printSteps renders a step list in a stable, readable order.
func printSteps(cmd *cobra.Command, steps []engine.Step) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "步骤:")
	for i, step := range steps {
		fmt.Fprintf(out, "  %d. %-12s %-8s %s\n", i+1, step.Name, step.Status, step.Detail)
	}
}

func printWarningsList(cmd *cobra.Command, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintf(cmd.OutOrStdout(), "警告: %s\n", warning)
	}
}

func printDiff(cmd *cobra.Command, diff string) {
	if strings.TrimSpace(diff) == "" {
		return
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	fmt.Fprint(out, diff)
	if !strings.HasSuffix(diff, "\n") {
		fmt.Fprintln(out)
	}
}
