// Command seamcheck enforces spec §6: the engine must not import the os or
// os/exec packages directly — only the single filesystem implementation file
// (realfs.go) may, because it is the real FS seam.
//
// Unlike the old `grep -rn 'os\.'` gate, this parses imports with go/parser, so
// comments and string literals that merely mention os.Open or exec.Command can
// no longer trip (or mask) the check.
//
// Usage:
//
//	go run ./scripts/seamcheck               # scan internal/engine
//	go run ./scripts/seamcheck -dir <dir>    # scan another tree (tests)
//
// Exit codes: 0 = clean, 1 = forbidden import, stale allowlist, or scan error.
package main

import (
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// forbidden lists the import paths the engine may only use through the FS seam.
var forbidden = []string{"os", "os/exec"}

// violation is one forbidden import found in a file.
type violation struct {
	File   string
	Line   int
	Import string
}

// scanResult describes what scan saw, so a vacuous pass is impossible: the
// command fails when no file was scanned or when the allowlisted file no longer
// imports a forbidden package (a stale allowlist would hide a renamed seam).
type scanResult struct {
	FilesScanned   int
	AllowImports   int
	Violations     []violation
	AllowlistStale bool
}

// isForbidden reports whether an import path is one the engine must hide behind
// the FS seam.
func isForbidden(path string) bool {
	for _, f := range forbidden {
		if path == f {
			return true
		}
	}
	return false
}

// scan parses every non-test .go file in dir and reports forbidden imports.
// Files whose base name is in allowed may import them (the FS implementation).
func scan(dir string, allowed map[string]bool) (scanResult, error) {
	var result scanResult
	entries, err := os.ReadDir(dir)
	if err != nil {
		return result, fmt.Errorf("读取目录 %s: %w", dir, err)
	}
	fileSet := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(fileSet, path, nil, parser.ImportsOnly)
		if err != nil {
			return result, fmt.Errorf("解析 %s: %w", path, err)
		}
		result.FilesScanned++
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return result, fmt.Errorf("解析 %s 的 import %s: %w", path, spec.Path.Value, err)
			}
			if !isForbidden(imported) {
				continue
			}
			if allowed[name] {
				result.AllowImports++
				continue
			}
			result.Violations = append(result.Violations, violation{
				File:   path,
				Line:   fileSet.Position(spec.Pos()).Line,
				Import: imported,
			})
		}
	}
	if result.FilesScanned == 0 {
		return result, fmt.Errorf("%s 下没有可扫描的 .go 文件（门禁不能空转通过）", dir)
	}
	if result.AllowImports == 0 {
		result.AllowlistStale = true
	}
	return result, nil
}

// allowlist parses the -allow flag value.
func allowlist(value string) map[string]bool {
	allowed := map[string]bool{}
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		if name != "" {
			allowed[name] = true
		}
	}
	return allowed
}

func main() {
	dir := flag.String("dir", "internal/engine", "要扫描的引擎目录")
	allow := flag.String("allow", "realfs.go", "允许直接 import os/os-exec 的文件名（逗号分隔，默认 realfs.go）")
	flag.Parse()

	result, err := scan(*dir, allowlist(*allow))
	if err != nil {
		fmt.Fprintf(os.Stderr, "seamcheck: %v\n", err)
		os.Exit(1)
	}
	if len(result.Violations) > 0 {
		sort.Slice(result.Violations, func(i, j int) bool {
			if result.Violations[i].File != result.Violations[j].File {
				return result.Violations[i].File < result.Violations[j].File
			}
			return result.Violations[i].Line < result.Violations[j].Line
		})
		fmt.Fprintf(os.Stderr, "engine 内有文件直接 import os/os/exec（只允许 %s）:\n", *allow)
		for _, v := range result.Violations {
			fmt.Fprintf(os.Stderr, "  %s:%d import %q\n", v.File, v.Line, v.Import)
		}
		fmt.Fprintf(os.Stderr, "把 OS 访问加到 FS 接口并在 %s 里实现，不要在引擎其它文件里直接调用。\n", *allow)
		os.Exit(1)
	}
	if result.AllowlistStale {
		fmt.Fprintf(os.Stderr, "seamcheck: %s 都没有 import os/os/exec，allowlist %q 已过期——门禁可能在空转，请更新 -allow。\n", *dir, *allow)
		os.Exit(1)
	}
	fmt.Printf("ok  engine seam：%d 个文件，仅 %s 直接 import os/os/exec（%d 处），其余文件全部只依赖 FS 接口\n",
		result.FilesScanned, *allow, result.AllowImports)
}
