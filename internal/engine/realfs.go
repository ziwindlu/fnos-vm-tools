package engine

import (
	"io/fs"
	"os"
)

// RealFS is the operating-system implementation of FS.
type RealFS struct{}

// ReadFile reads a file from disk.
func (RealFS) ReadFile(name string) ([]byte, error) { return os.ReadFile(name) }

// Stat returns file metadata.
func (RealFS) Stat(name string) (fs.FileInfo, error) { return os.Stat(name) }

// ReadDir lists a directory.
func (RealFS) ReadDir(name string) ([]fs.DirEntry, error) { return os.ReadDir(name) }

// WriteFile writes data with the given permission bits.
func (RealFS) WriteFile(name string, data []byte, perm fs.FileMode) error {
	return os.WriteFile(name, data, perm)
}

// Chmod changes permission bits.
func (RealFS) Chmod(name string, perm fs.FileMode) error { return os.Chmod(name, perm) }

// Rename atomically moves a file within a filesystem.
func (RealFS) Rename(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }

// Remove deletes a file.
func (RealFS) Remove(name string) error { return os.Remove(name) }

// MkdirAll creates a directory tree.
func (RealFS) MkdirAll(path string, perm fs.FileMode) error { return os.MkdirAll(path, perm) }
