// Package engine implements the write path of fnvm: plan, backup, atomic
// rewrite, virsh define, default-network ensure and rollback.
//
// Everything in this package is expressed against two seams: FS (file access)
// and virsh.Runner (process execution). Engine code never calls the os or exec
// packages directly; the real FS lives in realfs.go and tests inject fakes from
// internal/testenv.
package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// Step names. The apply pipeline always reports these six steps, in this order.
const (
	StepPrecheck  = "precheck"
	StepBackup    = "backup"
	StepRewrite   = "rewrite"
	StepDefine    = "define"
	StepNetEnsure = "net-ensure"
	StepVerify    = "verify"
)

// StepStatus is the lifecycle state of one step.
type StepStatus string

const (
	StatusPending StepStatus = "pending"
	StatusRunning StepStatus = "running"
	StatusOK      StepStatus = "ok"
	StatusFail    StepStatus = "fail"
	StatusSkipped StepStatus = "skipped"
)

// Step is one observable stage of an apply or rollback.
type Step struct {
	Name   string     `json:"name"`
	Status StepStatus `json:"status"`
	Detail string     `json:"detail"`
}

// Sentinel errors. The CLI maps them onto the documented exit codes.
var (
	// ErrPrecondition means the operation was refused before touching disk
	// (permission, running VM without --force, unsupported NIC, missing
	// default network without --create-default-network). Exit code 3.
	ErrPrecondition = errors.New("engine: precondition failed")
	// ErrConflict means the file changed between plan and write. Exit code 4.
	ErrConflict = errors.New("engine: file changed after plan")
	// ErrNoBackup means rollback found no backup to restore. Exit code 2.
	ErrNoBackup = errors.New("engine: no backup found")
	// ErrVerify means a post-write integrity check failed. Exit code 1.
	ErrVerify = errors.New("engine: verification failed")
)

// FileIdentity captures the bytes and mode of the file an operation planned
// against, so the write step can refuse to clobber it if it moved.
type FileIdentity struct {
	SHA256  string      `json:"sha256"`
	Size    int64       `json:"size"`
	ModTime time.Time   `json:"mod_time"`
	Mode    fs.FileMode `json:"-"`
}

// VMInfo is the stable, JSON-friendly description of the target domain.
type VMInfo struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	State string `json:"state"`
	File  string `json:"file"`
}

// NetworkStatus is the observed state of the libvirt "default" network.
type NetworkStatus struct {
	Name      string `json:"name"`
	Defined   bool   `json:"defined"`
	Active    bool   `json:"active"`
	Autostart bool   `json:"autostart"`
	Path      string `json:"path"`
}

// Ready reports whether the network is defined, active and autostarted.
func (n NetworkStatus) Ready() bool {
	return n.Defined && n.Active && n.Autostart
}

// Plan is the read-only result of Engine.Plan.
type Plan struct {
	VM        VMInfo               `json:"vm"`
	Interface libvirtxml.Interface `json:"interface"`
	Path      string               `json:"path"`
	Changed   bool                 `json:"changed"`
	Reason    string               `json:"reason"`
	Diff      string               `json:"diff"`
	Backup    string               `json:"backup"`
	SHA256    string               `json:"sha256"`
	Steps     []Step               `json:"steps"`
	Network   NetworkStatus        `json:"network"`
	Warnings  []string             `json:"warnings"`

	// identity is the snapshot the write step validates against. It is not
	// serialised: callers that need to replay it pass ExpectSHA256 instead.
	identity FileIdentity
	before   []byte
	after    []byte
}

// ApplyOptions controls Engine.Apply.
type ApplyOptions struct {
	// Mac selects the interface to rewrite when the VM has several.
	Mac string
	// BackupDir overrides the default <libvirt dir>/fnvm-backups.
	BackupDir string
	// Force allows rewriting a running VM (the change applies on next boot).
	Force bool
	// DryRun computes the plan, prints it and changes nothing.
	DryRun bool
	// CreateDefaultNetwork writes the standard NAT network definition when
	// the default network is missing.
	CreateDefaultNetwork bool
	// ExpectSHA256 is the sha256 the caller saw when it planned. When set and
	// the file no longer matches, Apply refuses with ErrConflict.
	ExpectSHA256 string
}

// ApplyResult is the outcome of Engine.Apply. The embedded Plan keeps the JSON
// shape stable with Plan.
type ApplyResult struct {
	Plan
	RolledBack bool   `json:"rolled_back"`
	Error      string `json:"error,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
}

// RollbackOptions controls Engine.Rollback.
type RollbackOptions struct {
	Backup string
	DryRun bool
}

// RollbackResult is the outcome of Engine.Rollback.
type RollbackResult struct {
	VM       VMInfo   `json:"vm"`
	Path     string   `json:"path"`
	Backup   string   `json:"backup"`
	Changed  bool     `json:"changed"`
	SHA256   string   `json:"sha256"`
	DryRun   bool     `json:"dry_run,omitempty"`
	Steps    []Step   `json:"steps"`
	Warnings []string `json:"warnings"`
	Error    string   `json:"error,omitempty"`
}

// NetworkResult is the outcome of Engine.EnsureNetwork.
type NetworkResult struct {
	Network  NetworkStatus `json:"network"`
	Changed  bool          `json:"changed"`
	Actions  []string      `json:"actions"`
	Steps    []Step        `json:"steps"`
	Warnings []string      `json:"warnings"`
	Error    string        `json:"error,omitempty"`
}

// Engine performs the write path. Zero-value seams are filled with safe
// defaults: FS nil means the real filesystem, Runner nil means "never call
// virsh", Now nil means time.Now.
type Engine struct {
	FS         FS
	Runner     virsh.Runner
	LibvirtDir string
	BackupDir  string
	// Now is the clock used for backup names; tests inject a fixed time.
	Now func() time.Time
	// OnStep, when set, is called whenever a step changes. It is the progress
	// seam for the TUI.
	OnStep func(Step)
}

func (e *Engine) fsys() FS {
	if e.FS == nil {
		return RealFS{}
	}
	return e.FS
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// NetworkPath is the location of the standard default network definition.
func (e *Engine) NetworkPath() string {
	return filepath.Join(e.LibvirtDir, "networks", "default.xml")
}

// BackupDirOrDefault returns the configured backup directory.
func (e *Engine) BackupDirOrDefault() string {
	if strings.TrimSpace(e.BackupDir) != "" {
		return e.BackupDir
	}
	return filepath.Join(e.LibvirtDir, "fnvm-backups")
}

func (e *Engine) scanner(withVirsh bool) *vm.Scanner {
	s := &vm.Scanner{LibvirtDir: e.LibvirtDir, FS: e.fsys()}
	if withVirsh && e.Runner != nil {
		s.Runner = e.Runner
	}
	return s
}

func (e *Engine) resolve(query string, withVirsh bool) (vm.VM, []vm.VM, error) {
	if strings.TrimSpace(e.LibvirtDir) == "" {
		return vm.VM{}, nil, fmt.Errorf("engine: 未指定 libvirt 目录")
	}
	target, candidates, err := e.scanner(withVirsh).Resolve(query)
	if err != nil {
		return vm.VM{}, candidates, err
	}
	return target, nil, nil
}

func (e *Engine) setStep(steps *[]Step, name string, status StepStatus, detail string) {
	for i := range *steps {
		if (*steps)[i].Name != name {
			continue
		}
		(*steps)[i].Status = status
		(*steps)[i].Detail = detail
		if e.OnStep != nil {
			e.OnStep((*steps)[i])
		}
		return
	}
}

func newApplySteps() []Step {
	return []Step{
		{Name: StepPrecheck, Status: StatusPending},
		{Name: StepBackup, Status: StatusPending},
		{Name: StepRewrite, Status: StatusPending},
		{Name: StepDefine, Status: StatusPending},
		{Name: StepNetEnsure, Status: StatusPending},
		{Name: StepVerify, Status: StatusPending},
	}
}

func newRollbackSteps() []Step {
	return []Step{
		{Name: StepPrecheck, Status: StatusPending},
		{Name: StepBackup, Status: StatusPending},
		{Name: StepRestore, Status: StatusPending},
		{Name: StepDefine, Status: StatusPending},
		{Name: StepVerify, Status: StatusPending},
	}
}

// StepRestore is only used by the rollback pipeline.
const StepRestore = "restore"

func isRunning(state string) bool {
	return strings.Contains(strings.ToLower(state), "running")
}
