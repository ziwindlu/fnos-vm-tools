package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var backupStampPattern = regexp.MustCompile(`^(\d{8}T\d{6}Z)(?:-(\d+))?$`)

// Rollback restores a VM's libvirt XML from a backup and re-defines it. The
// restored file is written atomically, and the bytes after the write are
// compared with the backup (sha256) before virsh define is called.
func (e *Engine) Rollback(query string, opts RollbackOptions) (RollbackResult, error) {
	result := RollbackResult{
		Steps:    newRollbackSteps(),
		Warnings: []string{},
		DryRun:   opts.DryRun,
	}
	withVirsh := e.Runner != nil && !opts.DryRun

	target, _, err := e.resolve(query, false)
	if err != nil {
		return result, err
	}
	result.VM = VMInfo{
		Name:  target.DomainName,
		Title: target.Title,
		State: target.State,
		File:  target.FilePath,
	}
	result.Path = target.FilePath

	backupPath := strings.TrimSpace(opts.Backup)
	if backupPath == "" {
		backupPath, err = e.latestBackup(target.DomainName)
		if err != nil {
			e.setStep(&result.Steps, StepPrecheck, StatusFail, err.Error())
			return result, err
		}
	} else {
		if _, statErr := e.fsys().Stat(backupPath); statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				msg := fmt.Sprintf("指定的备份文件 %s 不存在", backupPath)
				e.setStep(&result.Steps, StepPrecheck, StatusFail, msg)
				return result, fmt.Errorf("%w: %s", ErrNoBackup, msg)
			}
			return result, fmt.Errorf("检查备份 %s: %w", backupPath, statErr)
		}
	}
	result.Backup = backupPath
	e.setStep(&result.Steps, StepPrecheck, StatusOK, "目标 "+result.Path)
	e.setStep(&result.Steps, StepBackup, StatusOK, "使用备份 "+backupPath)

	data, err := e.fsys().ReadFile(backupPath)
	if err != nil {
		e.setStep(&result.Steps, StepBackup, StatusFail, err.Error())
		return result, fmt.Errorf("读取备份 %s: %w", backupPath, err)
	}
	result.SHA256 = sha256Hex(data)

	if opts.DryRun {
		result.Warnings = append(result.Warnings, "dry-run：仅预览，未写盘、未调用 virsh")
		e.setStep(&result.Steps, StepRestore, StatusPending, "将恢复 "+result.Path)
		if withVirsh {
			e.setStep(&result.Steps, StepDefine, StatusPending, "virsh define "+result.Path)
		} else {
			e.setStep(&result.Steps, StepDefine, StatusSkipped, "--no-virsh：跳过 virsh define")
		}
		e.setStep(&result.Steps, StepVerify, StatusSkipped, "dry-run：跳过校验")
		return result, nil
	}

	perm := fs.FileMode(0o600)
	if info, statErr := e.fsys().Stat(result.Path); statErr == nil {
		perm = info.Mode().Perm()
	}

	e.setStep(&result.Steps, StepRestore, StatusRunning, "从备份恢复 "+result.Path)
	if err := writeAtomic(e.fsys(), result.Path, data, perm); err != nil {
		e.setStep(&result.Steps, StepRestore, StatusFail, err.Error())
		return result, fmt.Errorf("恢复文件 %s: %w", result.Path, err)
	}
	written, err := e.fsys().ReadFile(result.Path)
	if err != nil {
		e.setStep(&result.Steps, StepRestore, StatusFail, err.Error())
		return result, fmt.Errorf("%w: 读取恢复后的 %s: %v", ErrVerify, result.Path, err)
	}
	if sha256Hex(written) != result.SHA256 {
		e.setStep(&result.Steps, StepRestore, StatusFail, "恢复后 sha256 与备份不一致")
		return result, fmt.Errorf("%w: %s 恢复后 sha256 与备份不一致", ErrVerify, result.Path)
	}
	e.setStep(&result.Steps, StepRestore, StatusOK, "已恢复（sha256 "+result.SHA256+"）")
	result.Changed = true

	if withVirsh {
		e.setStep(&result.Steps, StepDefine, StatusRunning, "virsh define "+result.Path)
		if _, runErr := e.Runner.Run("define", result.Path); runErr != nil {
			e.setStep(&result.Steps, StepDefine, StatusFail, runErr.Error())
			return result, fmt.Errorf("步骤 define 失败: %w", runErr)
		}
		e.setStep(&result.Steps, StepDefine, StatusOK, "virsh define "+result.Path)
	} else {
		result.Warnings = append(result.Warnings, "--no-virsh：跳过 virsh define")
		e.setStep(&result.Steps, StepDefine, StatusSkipped, "--no-virsh：跳过 virsh define")
	}

	e.setStep(&result.Steps, StepVerify, StatusOK, "恢复内容与备份一致，sha256 "+result.SHA256)
	return result, nil
}

// latestBackup finds the newest <domain>.<timestamp>.xml in the backup
// directory. Timestamps sort lexicographically because they are fixed-width UTC.
func (e *Engine) latestBackup(domainName string) (string, error) {
	dir := e.BackupDirOrDefault()
	entries, err := e.fsys().ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: 备份目录 %s 不存在，还没有可回滚的备份", ErrNoBackup, dir)
		}
		return "", fmt.Errorf("读取备份目录 %s: %w", dir, err)
	}
	prefix := domainName + "."
	var bestName string
	var bestStamp string
	bestIndex := -1
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".xml") {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".xml")
		m := backupStampPattern.FindStringSubmatch(rest)
		if m == nil {
			continue
		}
		index := 0
		if m[2] != "" {
			index, err = strconv.Atoi(m[2])
			if err != nil {
				continue
			}
		}
		if m[1] > bestStamp || (m[1] == bestStamp && index > bestIndex) {
			bestStamp = m[1]
			bestIndex = index
			bestName = name
		}
	}
	if bestName == "" {
		return "", fmt.Errorf("%w: 在 %s 中没有域 %s 的备份", ErrNoBackup, dir, domainName)
	}
	return filepath.Join(dir, bestName), nil
}
