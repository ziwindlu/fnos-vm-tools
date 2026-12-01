// Package vm discovers libvirt domains from the qemu XML directory and resolves
// user supplied names to a concrete domain.
package vm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
)

var (
	// ErrNotFound means no domain matched the query.
	ErrNotFound = errors.New("vm: not found")
	// ErrAmbiguous means the query matched more than one domain.
	ErrAmbiguous = errors.New("vm: ambiguous")
)

// VM is one discovered libvirt domain.
type VM struct {
	DomainName string
	Title      string
	UUID       string
	FilePath   string
	State      string
	Interfaces []libvirtxml.Interface
	Domain     *libvirtxml.Domain
}

// FileSystem is the file access seam used by Scanner. It is the subset of the
// engine filesystem abstraction needed for discovery, so callers that already
// own an abstract filesystem (for example the engine, which must not call os.*)
// can scan the same fake root they write to.
//
// The zero value (nil FS) means the real operating system.
type FileSystem interface {
	ReadDir(name string) ([]fs.DirEntry, error)
	ReadFile(name string) ([]byte, error)
}

// Scanner discovers domains in one libvirt qemu directory.
type Scanner struct {
	LibvirtDir string
	// Runner reads live state via virsh. Nil means the state is "unknown".
	Runner virsh.Runner
	// FS reads the XML files. Nil means the real operating system.
	FS FileSystem
}

func (s *Scanner) readDir() ([]fs.DirEntry, error) {
	if s.FS != nil {
		return s.FS.ReadDir(s.LibvirtDir)
	}
	return os.ReadDir(s.LibvirtDir)
}

func (s *Scanner) readFile(path string) ([]byte, error) {
	if s.FS != nil {
		return s.FS.ReadFile(path)
	}
	return os.ReadFile(path)
}

// ScanResult is the set of discovered domains plus non-fatal diagnostics.
type ScanResult struct {
	VMs      []VM
	Warnings []string
}

// Scan reads every *.xml file in the libvirt directory. Files that cannot be
// read or parsed are skipped and reported as warnings.
func (s *Scanner) Scan() (ScanResult, error) {
	if strings.TrimSpace(s.LibvirtDir) == "" {
		return ScanResult{}, errors.New("vm: 未指定 libvirt 目录")
	}
	entries, err := s.readDir()
	if err != nil {
		return ScanResult{}, fmt.Errorf("vm: 读取目录 %s: %w", s.LibvirtDir, err)
	}
	var result ScanResult
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".xml") {
			continue
		}
		path, err := filepath.Abs(filepath.Join(s.LibvirtDir, entry.Name()))
		if err != nil {
			path = filepath.Join(s.LibvirtDir, entry.Name())
		}
		data, err := s.readFile(path)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: 读取失败: %v", path, err))
			continue
		}
		dom, err := libvirtxml.Parse(data)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: 解析失败: %v", path, err))
			continue
		}
		domainName := dom.Name
		if domainName == "" {
			domainName = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		}
		state := "unknown"
		if s.Runner != nil {
			out, runErr := s.Runner.Run("domstate", domainName)
			if runErr != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s: 读取运行状态失败: %v", domainName, runErr))
			} else {
				state = virsh.ParseDomState(out)
			}
		}
		result.VMs = append(result.VMs, VM{
			DomainName: domainName,
			Title:      dom.Title,
			UUID:       dom.UUID,
			FilePath:   path,
			State:      state,
			Interfaces: dom.Interfaces,
			Domain:     dom,
		})
	}
	sort.Slice(result.VMs, func(i, j int) bool {
		return result.VMs[i].DomainName < result.VMs[j].DomainName
	})
	return result, nil
}

// Resolve finds a single VM by libvirt domain name first, then by <title>.
// When the query is ambiguous it returns ErrAmbiguous and the candidates; when
// nothing matches it returns ErrNotFound and all known domains.
func (s *Scanner) Resolve(query string) (VM, []VM, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return VM{}, nil, ErrNotFound
	}
	result, err := s.Scan()
	if err != nil {
		return VM{}, nil, err
	}
	var nameMatches []VM
	for _, v := range result.VMs {
		if strings.EqualFold(v.DomainName, query) {
			nameMatches = append(nameMatches, v)
		}
	}
	switch len(nameMatches) {
	case 1:
		return nameMatches[0], nil, nil
	case 0:
		// fall through to title matching
	default:
		return VM{}, nameMatches, ErrAmbiguous
	}

	var titleMatches []VM
	for _, v := range result.VMs {
		if v.Title != "" && strings.EqualFold(v.Title, query) {
			titleMatches = append(titleMatches, v)
		}
	}
	switch len(titleMatches) {
	case 1:
		return titleMatches[0], nil, nil
	case 0:
		return VM{}, result.VMs, ErrNotFound
	default:
		return VM{}, titleMatches, ErrAmbiguous
	}
}
