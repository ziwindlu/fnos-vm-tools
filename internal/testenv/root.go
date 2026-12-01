package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Root is a throwaway fake root that mirrors the libvirt layout:
//
//	<dir>/etc/libvirt/qemu/            domain XML files
//	<dir>/etc/libvirt/qemu/fnvm-backups/
//	<dir>/etc/libvirt/qemu/networks/default.xml
type Root struct {
	Dir        string
	LibvirtDir string
	NetDir     string
	BackupDir  string
}

// NewRoot creates an empty fake root under t.TempDir().
func NewRoot(t testing.TB) *Root {
	t.Helper()
	dir := t.TempDir()
	libvirtDir := filepath.Join(dir, "etc", "libvirt", "qemu")
	r := &Root{
		Dir:        dir,
		LibvirtDir: libvirtDir,
		NetDir:     filepath.Join(libvirtDir, "networks"),
		BackupDir:  filepath.Join(libvirtDir, "fnvm-backups"),
	}
	if err := os.MkdirAll(libvirtDir, 0o755); err != nil {
		t.Fatalf("创建假根失败: %v", err)
	}
	return r
}

// Path returns an absolute path inside the fake root.
func (r *Root) Path(rel string) string {
	return filepath.Join(r.Dir, filepath.FromSlash(rel))
}

// MkdirAll creates a directory (and parents) under the fake root.
func (r *Root) MkdirAll(t testing.TB, rel string, perm fs.FileMode) string {
	t.Helper()
	path := r.Path(rel)
	if err := os.MkdirAll(path, perm); err != nil {
		t.Fatalf("创建目录 %s: %v", path, err)
	}
	return path
}

// WriteFile writes data at a path relative to the fake root.
func (r *Root) WriteFile(t testing.TB, rel string, data []byte, perm fs.FileMode) string {
	t.Helper()
	path := r.Path(rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录 %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("写入 %s: %v", path, err)
	}
	return path
}

// AddVM writes a domain XML file into the qemu directory.
func (r *Root) AddVM(t testing.TB, name, xml string, perm fs.FileMode) string {
	t.Helper()
	return r.WriteFile(t, filepath.ToSlash(filepath.Join("etc", "libvirt", "qemu", name+".xml")), []byte(xml), perm)
}

// ReadFile reads a file relative to the fake root.
func (r *Root) ReadFile(t testing.TB, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(r.Path(rel))
	if err != nil {
		t.Fatalf("读取 %s: %v", rel, err)
	}
	return data
}

// Exists reports whether a path relative to the fake root exists.
func (r *Root) Exists(rel string) bool {
	_, err := os.Stat(r.Path(rel))
	return err == nil
}
