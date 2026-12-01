package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeGo(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func allowed() map[string]bool { return map[string]bool{"realfs.go": true} }

// TestEnginePackagePasses 是门禁的正向用例：真实 engine 目录必须通过。
func TestEnginePackagePasses(t *testing.T) {
	result, err := scan("../../internal/engine", allowed())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Violations) != 0 {
		t.Fatalf("engine 不应有 os 直接依赖: %+v", result.Violations)
	}
	if result.AllowImports == 0 {
		t.Fatal("realfs.go 应被识别为唯一允许 import os 的文件")
	}
	if result.FilesScanned < 5 {
		t.Fatalf("只扫描到 %d 个文件，路径可能不对", result.FilesScanned)
	}
}

// TestForbiddenImportOutsideAllowlistFails 是核心回归：非 realfs.go 直接
// import os 必须被抓住。
func TestForbiddenImportOutsideAllowlistFails(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "realfs.go", "package engine\n\nimport \"os\"\n\nvar _ = os.Getenv\n")
	writeGo(t, dir, "apply.go", "package engine\n\nimport (\n\t\"fmt\"\n\t\"os/exec\"\n)\n\nvar _ = fmt.Sprint\nvar _ = exec.Command\n")

	result, err := scan(dir, allowed())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Violations) != 1 {
		t.Fatalf("应只报告 apply.go 的 os/exec，实际: %+v", result.Violations)
	}
	if filepath.Base(result.Violations[0].File) != "apply.go" || result.Violations[0].Import != "os/exec" {
		t.Fatalf("违规定位不对: %+v", result.Violations[0])
	}
	if result.Violations[0].Line != 5 {
		t.Errorf("违规行号 = %d，期望 5", result.Violations[0].Line)
	}
}

// TestCommentsAndStringsAreIgnored 锁定与旧文本 grep 的差异：注释或字符串里
// 出现 os.Open / exec.Command 不再误报（也不该因为写了注释就漏报）。
func TestCommentsAndStringsAreIgnored(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "realfs.go", "package engine\n\nimport \"os\"\n\nvar _ = os.Getenv\n")
	writeGo(t, dir, "plan.go", `package engine

// 这里提到 os.Open 和 exec.Command 只是注释，不能触发门禁。
const hint = "os.Stat / exec.Run 也只是字符串"

var _ = hint
`)
	result, err := scan(dir, allowed())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Violations) != 0 {
		t.Fatalf("注释与字符串不应被当成违规: %+v", result.Violations)
	}
}

// TestTestFilesAreIgnored：测试文件允许 import os（用来建临时目录）。
func TestTestFilesAreIgnored(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "realfs.go", "package engine\n\nimport \"os\"\n\nvar _ = os.Getenv\n")
	writeGo(t, dir, "apply_test.go", "package engine\n\nimport \"os\"\n\nvar _ = os.TempDir\n")
	result, err := scan(dir, allowed())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Violations) != 0 {
		t.Fatalf("_test.go 应被跳过: %+v", result.Violations)
	}
}

// TestStaleAllowlistIsReported：当 allowlist 里的文件不再 import os 时，
// 门禁必须报告可疑空转而不是安静通过。
func TestStaleAllowlistIsReported(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "realfs.go", "package engine\n\nimport \"io/fs\"\n\nvar _ fs.FileMode\n")
	result, err := scan(dir, allowed())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !result.AllowlistStale {
		t.Fatal("allowlist 过期应被标记")
	}
}

// TestEmptyDirFails：扫不到文件说明路径写错了，不能算通过。
func TestEmptyDirFails(t *testing.T) {
	if _, err := scan(t.TempDir(), allowed()); err == nil {
		t.Fatal("空目录应返回错误")
	} else if !strings.Contains(err.Error(), "没有可扫描") {
		t.Errorf("错误信息应说明目录为空: %v", err)
	}
}
