package engine

import (
	"fmt"
	"io/fs"
	"path/filepath"
)

// FS is the file access seam used by the engine. Engine code never calls the
// os package directly: every read and write goes through this interface, which makes the
// write path fully testable with a fake filesystem.
type FS interface {
	ReadFile(name string) ([]byte, error)
	Stat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	WriteFile(name string, data []byte, perm fs.FileMode) error
	Chmod(name string, perm fs.FileMode) error
	Rename(oldpath, newpath string) error
	Remove(name string) error
	MkdirAll(path string, perm fs.FileMode) error
}

// writeAtomic replaces path with data atomically: the bytes are written to a
// temporary file in the same directory, given the original permissions, then
// renamed over the target. Rename is atomic within a filesystem, so readers see
// either the old or the new file — never a half-written one. On any failure the
// temporary file is removed and the original is left untouched.
func writeAtomic(fsys FS, path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".fnvm-tmp")

	// Clear a stale temp file left by an interrupted previous run.
	_ = fsys.Remove(tmp)

	if err := fsys.WriteFile(tmp, data, perm); err != nil {
		_ = fsys.Remove(tmp)
		return fmt.Errorf("写入临时文件 %s: %w", tmp, err)
	}
	if err := fsys.Chmod(tmp, perm); err != nil {
		_ = fsys.Remove(tmp)
		return fmt.Errorf("设置临时文件权限 %s（%04o）: %w", tmp, perm, err)
	}
	if err := fsys.Rename(tmp, path); err != nil {
		_ = fsys.Remove(tmp)
		return fmt.Errorf("原子替换 %s: %w", path, err)
	}
	return nil
}
