// Package testenv provides fake roots, an in-memory filesystem and fake virsh
// runners for the fnvm engine and CLI tests. Nothing in this package touches the
// real libvirt configuration.
package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MemFile is one file stored by MemFS.
type MemFile struct {
	Data    []byte
	Perm    fs.FileMode
	ModTime time.Time
}

// MemFS is an in-memory implementation of the engine.FS seam. It records every
// operation in Calls and can inject failures through Fail, which is how the
// atomic-write and rollback failure paths are tested.
type MemFS struct {
	files map[string]*MemFile
	dirs  map[string]bool
	// Fail is consulted before every operation. Returning an error aborts it.
	// op is one of read, stat, readdir, write, chmod, rename, remove, mkdir.
	Fail func(op, path string) error
	// CorruptWrites flips a byte in atomic-write temp files, simulating a
	// broken disk that makes the post-write sha256 check fail.
	CorruptWrites bool
	Calls         []string
	clock         time.Time
}

// NewMemFS returns an empty in-memory filesystem.
func NewMemFS() *MemFS {
	return &MemFS{
		files: map[string]*MemFile{},
		dirs:  map[string]bool{"/": true},
		clock: time.Unix(1700000000, 0).UTC(),
	}
}

func clean(path string) string {
	return filepath.Clean(path)
}

func (m *MemFS) tick() time.Time {
	m.clock = m.clock.Add(time.Second)
	return m.clock
}

func (m *MemFS) record(op, path string) error {
	path = clean(path)
	m.Calls = append(m.Calls, op+" "+path)
	if m.Fail != nil {
		return m.Fail(op, path)
	}
	return nil
}

func notExist(path string) error {
	return &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
}

// SeedDir creates a directory (and its parents).
func (m *MemFS) SeedDir(path string) {
	path = clean(path)
	for {
		m.dirs[path] = true
		parent := filepath.Dir(path)
		if parent == path {
			return
		}
		path = parent
	}
}

// SeedFile creates a file with data and permissions (and its parent dirs).
func (m *MemFS) SeedFile(path string, data []byte, perm fs.FileMode) {
	path = clean(path)
	m.SeedDir(filepath.Dir(path))
	m.files[path] = &MemFile{Data: append([]byte(nil), data...), Perm: perm, ModTime: m.tick()}
}

// Data returns a copy of a file's bytes and whether it exists.
func (m *MemFS) Data(path string) ([]byte, bool) {
	f, ok := m.files[clean(path)]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), f.Data...), true
}

// Mode returns a file's permission bits.
func (m *MemFS) Mode(path string) (fs.FileMode, bool) {
	f, ok := m.files[clean(path)]
	if !ok {
		return 0, false
	}
	return f.Perm, true
}

// Exists reports whether a file or directory exists.
func (m *MemFS) Exists(path string) bool {
	path = clean(path)
	if m.dirs[path] {
		return true
	}
	_, ok := m.files[path]
	return ok
}

// Files returns all file paths, sorted.
func (m *MemFS) Files() []string {
	out := make([]string, 0, len(m.files))
	for path := range m.files {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// ReadFile implements engine.FS.
func (m *MemFS) ReadFile(name string) ([]byte, error) {
	if err := m.record("read", name); err != nil {
		return nil, err
	}
	f, ok := m.files[clean(name)]
	if !ok {
		return nil, notExist(name)
	}
	return append([]byte(nil), f.Data...), nil
}

// Stat implements engine.FS.
func (m *MemFS) Stat(name string) (fs.FileInfo, error) {
	if err := m.record("stat", name); err != nil {
		return nil, err
	}
	path := clean(name)
	if f, ok := m.files[path]; ok {
		return &memInfo{name: filepath.Base(path), size: int64(len(f.Data)), mode: f.Perm, modTime: f.ModTime}, nil
	}
	if m.dirs[path] {
		return &memInfo{name: filepath.Base(path), mode: fs.ModeDir | 0o755}, nil
	}
	return nil, notExist(name)
}

// ReadDir implements engine.FS and vm.FileSystem.
func (m *MemFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := m.record("readdir", name); err != nil {
		return nil, err
	}
	path := clean(name)
	if !m.dirs[path] {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	seen := map[string]fs.DirEntry{}
	add := func(child, full string) {
		if filepath.Dir(full) != path || child == "" || child == "/" || full == path {
			return
		}
		if m.dirs[full] {
			seen[child] = &memDirEntry{
				name: child,
				dir:  true,
				info: &memInfo{name: child, mode: fs.ModeDir | 0o755},
			}
			return
		}
		if f, ok := m.files[full]; ok {
			seen[child] = &memDirEntry{
				name: child,
				info: &memInfo{name: child, size: int64(len(f.Data)), mode: f.Perm, modTime: f.ModTime},
			}
		}
	}
	for dir := range m.dirs {
		add(filepath.Base(dir), dir)
	}
	for file := range m.files {
		add(filepath.Base(file), file)
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]fs.DirEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, seen[name])
	}
	return entries, nil
}

// WriteFile implements engine.FS.
func (m *MemFS) WriteFile(name string, data []byte, perm fs.FileMode) error {
	if err := m.record("write", name); err != nil {
		return err
	}
	path := clean(name)
	if !m.dirs[filepath.Dir(path)] {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrNotExist}
	}
	stored := append([]byte(nil), data...)
	if m.CorruptWrites && strings.Contains(path, ".fnvm-tmp") && len(stored) > 0 {
		stored[0] ^= 0xff
	}
	m.files[path] = &MemFile{Data: stored, Perm: perm, ModTime: m.tick()}
	return nil
}

// Chmod implements engine.FS.
func (m *MemFS) Chmod(name string, perm fs.FileMode) error {
	if err := m.record("chmod", name); err != nil {
		return err
	}
	f, ok := m.files[clean(name)]
	if !ok {
		return notExist(name)
	}
	f.Perm = perm
	return nil
}

// Rename implements engine.FS.
func (m *MemFS) Rename(oldpath, newpath string) error {
	if err := m.record("rename", oldpath); err != nil {
		return err
	}
	oldPath, newPath := clean(oldpath), clean(newpath)
	f, ok := m.files[oldPath]
	if !ok {
		return notExist(oldpath)
	}
	if !m.dirs[filepath.Dir(newPath)] {
		return &fs.PathError{Op: "rename", Path: newpath, Err: fs.ErrNotExist}
	}
	delete(m.files, oldPath)
	m.files[newPath] = f
	return nil
}

// Remove implements engine.FS.
func (m *MemFS) Remove(name string) error {
	if err := m.record("remove", name); err != nil {
		return err
	}
	path := clean(name)
	if _, ok := m.files[path]; ok {
		delete(m.files, path)
		return nil
	}
	return notExist(name)
}

// MkdirAll implements engine.FS.
func (m *MemFS) MkdirAll(path string, perm fs.FileMode) error {
	if err := m.record("mkdir", path); err != nil {
		return err
	}
	m.SeedDir(path)
	return nil
}

// HasCall reports whether any recorded call contains substr.
func (m *MemFS) HasCall(substr string) bool {
	for _, call := range m.Calls {
		if strings.Contains(call, substr) {
			return true
		}
	}
	return false
}

type memInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

func (i *memInfo) Name() string       { return i.name }
func (i *memInfo) Size() int64        { return i.size }
func (i *memInfo) Mode() fs.FileMode  { return i.mode }
func (i *memInfo) ModTime() time.Time { return i.modTime }
func (i *memInfo) IsDir() bool        { return i.mode.IsDir() }
func (i *memInfo) Sys() any           { return nil }

type memDirEntry struct {
	name string
	dir  bool
	info fs.FileInfo
}

func (e *memDirEntry) Name() string               { return e.name }
func (e *memDirEntry) IsDir() bool                { return e.dir }
func (e *memDirEntry) Type() fs.FileMode          { return e.info.Mode().Type() }
func (e *memDirEntry) Info() (fs.FileInfo, error) { return e.info, nil }

// OSStat is a tiny helper so tests can read a real file without importing os.
func OSStat(path string) (fs.FileInfo, error) { return os.Stat(path) }
