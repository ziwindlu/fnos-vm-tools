package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/ziwindlu/fnos-vm-tools/internal/libvirtxml"
)

// Apply executes the write pipeline:
//
//	precheck → backup → rewrite → define → net-ensure → verify
//
// A dry run computes the plan and stops before touching anything. A failure in
// define or net-ensure automatically restores the file from this run's backup
// and re-defines the previous XML. The returned ApplyResult is populated even on
// error so callers (and --json) can show which step failed and whether the
// rollback succeeded.
func (e *Engine) Apply(query string, opts ApplyOptions) (ApplyResult, error) {
	result := ApplyResult{
		Plan:   Plan{Steps: newApplySteps(), Warnings: []string{}},
		DryRun: opts.DryRun,
	}
	withVirsh := e.Runner != nil && !opts.DryRun

	plan, err := e.buildPlan(query, opts.Mac, withVirsh, opts.BackupDir)
	if err != nil {
		return result, err
	}
	result.Plan = plan

	e.setStep(&result.Plan.Steps, StepPrecheck, StatusRunning, "检查前置条件")

	// --- preconditions -----------------------------------------------------
	// A dry run never writes, so write-related refusals downgrade to warnings so
	// that --dry-run always exits 0 (the spec's preview contract).
	if plan.Changed {
		if isRunning(plan.VM.State) {
			switch {
			case opts.DryRun:
				result.Warnings = append(result.Warnings,
					fmt.Sprintf("虚拟机 %s 正在运行：实际执行需要 --force，改动将在下次启动生效", plan.VM.Name))
			case !opts.Force:
				msg := fmt.Sprintf("虚拟机 %s 正在运行；修改会在下次启动生效，请加 --force 确认", plan.VM.Name)
				e.setStep(&result.Plan.Steps, StepPrecheck, StatusFail, msg)
				return result, fmt.Errorf("%w: %s", ErrPrecondition, msg)
			default:
				result.Warnings = append(result.Warnings, fmt.Sprintf("虚拟机 %s 正在运行：改动将在下次启动生效", plan.VM.Name))
			}
		}
		if plan.identity.Mode&0o200 == 0 {
			msg := fmt.Sprintf("文件 %s 不可写（权限 %04o）：请检查属主或 chmod 后再试", plan.Path, plan.identity.Mode)
			if opts.DryRun {
				result.Warnings = append(result.Warnings, msg)
			} else {
				e.setStep(&result.Plan.Steps, StepPrecheck, StatusFail, msg)
				return result, fmt.Errorf("%w: %s", ErrPrecondition, msg)
			}
		}
		if opts.ExpectSHA256 != "" && !strings.EqualFold(opts.ExpectSHA256, plan.SHA256) {
			msg := fmt.Sprintf("文件 %s 在 plan 之后已被改动（期望 sha256 %s，当前 %s），拒绝覆盖",
				plan.Path, opts.ExpectSHA256, plan.SHA256)
			if opts.DryRun {
				result.Warnings = append(result.Warnings, msg)
			} else {
				e.setStep(&result.Plan.Steps, StepPrecheck, StatusFail, msg)
				return result, fmt.Errorf("%w: %s", ErrConflict, msg)
			}
		}
	}
	if withVirsh && !plan.Network.Defined && !opts.CreateDefaultNetwork {
		msg := fmt.Sprintf("libvirt 网络 default 未定义（%s）；请加 --create-default-network，或先执行:\n"+
			"  virsh net-define %s\n  virsh net-start default\n  virsh net-autostart default",
			plan.Network.Path, plan.Network.Path)
		e.setStep(&result.Plan.Steps, StepPrecheck, StatusFail, msg)
		return result, fmt.Errorf("%w: %s", ErrPrecondition, msg)
	}
	if e.Runner == nil {
		result.Warnings = append(result.Warnings, "--no-virsh：跳过 virsh define 与网络保障")
	}
	e.setStep(&result.Plan.Steps, StepPrecheck, StatusOK, "前置条件通过")

	if opts.DryRun {
		if e.Runner != nil && plan.Changed {
			e.setStep(&result.Plan.Steps, StepDefine, StatusPending, "（dry-run 预览）virsh define "+plan.Path)
		}
		if e.Runner != nil {
			e.setStep(&result.Plan.Steps, StepNetEnsure, StatusPending,
				fmt.Sprintf("（dry-run 预览）检查并启用 default 网络（%s）", e.NetworkPath()))
		}
		result.Warnings = append(result.Warnings, "dry-run：未写盘、未调用 virsh")
		return result, nil
	}

	// Idempotent no-op: XML already targets network=default and the network is
	// ready. Nothing is written and no backup is created.
	if !plan.Changed && (!withVirsh || plan.Network.Ready()) {
		e.setStep(&result.Plan.Steps, StepBackup, StatusSkipped, "无需变更，不创建备份")
		e.setStep(&result.Plan.Steps, StepRewrite, StatusSkipped, "无需变更，XML 保持不变")
		e.setStep(&result.Plan.Steps, StepDefine, StatusSkipped, "无需变更，不调用 virsh")
		e.setStep(&result.Plan.Steps, StepNetEnsure, StatusSkipped, "无需变更且 default 网络已就绪")
		e.setStep(&result.Plan.Steps, StepVerify, StatusSkipped, "无需变更，跳过校验")
		return result, nil
	}

	// --- backup ------------------------------------------------------------
	backupPath := ""
	if plan.Changed {
		e.setStep(&result.Plan.Steps, StepBackup, StatusRunning, "备份 "+plan.Path)
		backupPath, err = e.createBackup(plan, opts.BackupDir)
		if err != nil {
			err = permissionError(err, plan.VM.Name, "创建备份")
			e.setStep(&result.Plan.Steps, StepBackup, StatusFail, err.Error())
			return result, err
		}
		result.Backup = backupPath
		e.setStep(&result.Plan.Steps, StepBackup, StatusOK, "已备份到 "+backupPath)
	} else {
		e.setStep(&result.Plan.Steps, StepBackup, StatusSkipped, "无需变更，不创建备份")
	}

	// --- conflict re-check (after backup, right before the atomic write) ----
	// Re-read immediately before writeAtomic so the window includes the backup
	// write: an external edit that lands while the backup is being written is
	// still detected. When the check conflicts, this run's backup is removed,
	// because otherwise it would become the "latest backup" a later plain
	// `fnvm rollback` restores over the externally edited file.
	if plan.Changed {
		current, readErr := e.fsys().ReadFile(plan.Path)
		if readErr != nil {
			readErr = permissionError(readErr, plan.VM.Name, fmt.Sprintf("写入前复读 %s", plan.Path))
			e.setStep(&result.Plan.Steps, StepRewrite, StatusFail, readErr.Error())
			return result, readErr
		}
		if got := sha256Hex(current); got != plan.identity.SHA256 {
			if backupPath != "" {
				// Removing the fresh backup is best-effort, but a failure must
				// not be silent: the leftover file would still be a candidate
				// for "latest backup" in a later plain `fnvm rollback`.
				if rmErr := e.fsys().Remove(backupPath); rmErr != nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf(
						"冲突时删除本次备份失败: %v（残留文件 %s 可能被后续 fnvm rollback 当作最新备份，请人工确认）",
						rmErr, backupPath))
					e.setStep(&result.Plan.Steps, StepBackup, StatusSkipped,
						"检测到外部改动：本次备份删除失败，残留 "+backupPath)
				} else {
					backupPath = ""
					result.Backup = ""
					e.setStep(&result.Plan.Steps, StepBackup, StatusSkipped,
						"检测到外部改动：本次备份已删除，不覆盖目标文件")
				}
			}
			msg := fmt.Sprintf("文件 %s 在 plan 之后已被改动（plan 时 sha256 %s，现在 %s），拒绝覆盖",
				plan.Path, plan.identity.SHA256, got)
			e.setStep(&result.Plan.Steps, StepRewrite, StatusFail, msg)
			return result, fmt.Errorf("%w: %s", ErrConflict, msg)
		}
	}

	// --- rewrite (atomic) --------------------------------------------------
	if plan.Changed {
		e.setStep(&result.Plan.Steps, StepRewrite, StatusRunning, "原子写回 "+plan.Path)
		perm := filePermOr(plan.identity.Mode, 0o600)
		if err := writeAtomic(e.fsys(), plan.Path, plan.after, perm); err != nil {
			err = permissionError(err, plan.VM.Name, "原子写回")
			e.setStep(&result.Plan.Steps, StepRewrite, StatusFail, err.Error())
			return result, err
		}
		e.setStep(&result.Plan.Steps, StepRewrite, StatusOK, "已原子写回 "+plan.Path)
	} else {
		e.setStep(&result.Plan.Steps, StepRewrite, StatusSkipped, "无需变更，XML 保持不变")
	}

	// --- define ------------------------------------------------------------
	if plan.Changed {
		if withVirsh {
			e.setStep(&result.Plan.Steps, StepDefine, StatusRunning, "virsh define "+plan.Path)
			if _, runErr := e.Runner.Run("define", plan.Path); runErr != nil {
				note, rolledBack, rbErr := e.rollbackNote(result.Plan, backupPath)
				result.RolledBack = rolledBack
				e.setStep(&result.Plan.Steps, StepDefine, StatusFail,
					"virsh define 失败: "+runErr.Error()+"；"+note)
				return result, fmt.Errorf("步骤 define 失败: %w；%s%s", runErr, note, suffix(rbErr))
			}
			e.setStep(&result.Plan.Steps, StepDefine, StatusOK, "virsh define "+plan.Path)
		} else {
			e.setStep(&result.Plan.Steps, StepDefine, StatusSkipped, "--no-virsh：跳过 virsh define")
		}
	} else {
		e.setStep(&result.Plan.Steps, StepDefine, StatusSkipped, "无需变更，不调用 virsh")
	}

	// --- net-ensure --------------------------------------------------------
	if withVirsh {
		e.setStep(&result.Plan.Steps, StepNetEnsure, StatusRunning, "保障 default 网络")
		netResult, netErr := e.EnsureNetwork(NetworkOptions{CreateDefaultNetwork: opts.CreateDefaultNetwork})
		if netErr != nil {
			note, rolledBack, rbErr := e.rollbackNote(result.Plan, backupPath)
			result.RolledBack = rolledBack
			e.setStep(&result.Plan.Steps, StepNetEnsure, StatusFail,
				"网络保障失败: "+netErr.Error()+"；"+note)
			return result, fmt.Errorf("步骤 net-ensure 失败: %w；%s%s", netErr, note, suffix(rbErr))
		}
		result.Network = netResult.Network
		result.Warnings = append(result.Warnings, netResult.Warnings...)
		if len(netResult.Steps) == 1 {
			e.setStep(&result.Plan.Steps, StepNetEnsure, netResult.Steps[0].Status, netResult.Steps[0].Detail)
		} else {
			e.setStep(&result.Plan.Steps, StepNetEnsure, StatusOK, strings.Join(netResult.Actions, " → "))
		}
	} else {
		e.setStep(&result.Plan.Steps, StepNetEnsure, StatusSkipped, "--no-virsh：跳过网络保障")
	}

	// --- verify ------------------------------------------------------------
	if plan.Changed {
		e.setStep(&result.Plan.Steps, StepVerify, StatusRunning, "校验写回结果")
		if verifyErr := e.verifyRewritten(plan); verifyErr != nil {
			e.setStep(&result.Plan.Steps, StepVerify, StatusFail, verifyErr.Error())
			return result, verifyErr
		}
		e.setStep(&result.Plan.Steps, StepVerify, StatusOK, "写回内容与计划一致，网卡已为 network=default")
	} else {
		e.setStep(&result.Plan.Steps, StepVerify, StatusSkipped, "无需变更，跳过校验")
	}

	return result, nil
}

// rollbackNote restores the previous XML after a failed define/net-ensure and
// returns a human readable note, whether the file was restored, and any
// rollback error.
func (e *Engine) rollbackNote(plan Plan, backupPath string) (string, bool, error) {
	if backupPath == "" {
		return "本次没有文件变更，无需回滚", false, nil
	}
	if err := e.restoreFromBackup(plan, backupPath); err != nil {
		return "自动回滚失败: " + err.Error(), false, err
	}
	return "已自动回滚到 " + backupPath, true, nil
}

func (e *Engine) restoreFromBackup(plan Plan, backupPath string) error {
	data, err := e.fsys().ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("读取备份 %s: %w", backupPath, err)
	}
	perm := filePermOr(plan.identity.Mode, 0o600)
	if err := writeAtomic(e.fsys(), plan.Path, data, perm); err != nil {
		return fmt.Errorf("恢复文件 %s: %w", plan.Path, err)
	}
	if e.Runner != nil {
		if _, err := e.Runner.Run("define", plan.Path); err != nil {
			return fmt.Errorf("恢复后 virsh define %s: %w", plan.Path, err)
		}
	}
	return nil
}

func (e *Engine) createBackup(plan Plan, dirOverride string) (string, error) {
	dir := strings.TrimSpace(dirOverride)
	if dir == "" {
		dir = e.BackupDirOrDefault()
	}
	if err := e.fsys().MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建备份目录 %s: %w", dir, err)
	}
	perm := filePermOr(plan.identity.Mode, 0o600)
	base := filepath.Join(dir, fmt.Sprintf("%s.%s", plan.VM.Name, e.now().UTC().Format("20060102T150405Z")))
	path := base + ".xml"
	for i := 1; ; i++ {
		_, statErr := e.fsys().Stat(path)
		if statErr == nil {
			path = fmt.Sprintf("%s-%d.xml", base, i)
			continue
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return "", fmt.Errorf("检查备份路径 %s: %w", path, statErr)
		}
		break
	}
	if err := e.fsys().WriteFile(path, plan.before, perm); err != nil {
		return "", fmt.Errorf("写入备份 %s: %w", path, err)
	}
	if err := e.fsys().Chmod(path, perm); err != nil {
		_ = e.fsys().Remove(path)
		return "", fmt.Errorf("设置备份权限 %s（%04o）: %w", path, perm, err)
	}
	got, err := e.fsys().ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("校验备份 %s: %w", path, err)
	}
	if sha256Hex(got) != plan.identity.SHA256 {
		_ = e.fsys().Remove(path)
		return "", fmt.Errorf("备份 %s 与源文件不一致（sha256 校验失败）", path)
	}
	return path, nil
}

func (e *Engine) verifyRewritten(plan Plan) error {
	data, err := e.fsys().ReadFile(plan.Path)
	if err != nil {
		return fmt.Errorf("%w: 读取写回后的 %s: %v", ErrVerify, plan.Path, err)
	}
	if got := sha256Hex(data); got != sha256Hex(plan.after) {
		return fmt.Errorf("%w: %s 写回后内容与计划不一致", ErrVerify, plan.Path)
	}
	dom, err := libvirtxml.Parse(data)
	if err != nil {
		return fmt.Errorf("%w: 写回后的 XML 无法解析: %v", ErrVerify, err)
	}
	for _, iface := range dom.Interfaces {
		if iface.Index != plan.Interface.Index {
			continue
		}
		if iface.Type == "network" && iface.SourceKind == "network" && iface.Source == "default" {
			return nil
		}
		return fmt.Errorf("%w: 写回后网卡不是 network=default（type=%q source=%q）",
			ErrVerify, iface.Type, iface.Source)
	}
	return fmt.Errorf("%w: 写回后找不到第 %d 块网卡", ErrVerify, plan.Interface.Index)
}

func suffix(err error) string {
	if err == nil {
		return ""
	}
	return "；回滚错误: " + err.Error()
}

// permissionError classifies a failed write. A permission failure (EACCES /
// EPERM, checked on the effective filesystem error rather than the mode bits)
// is a precondition: it exits 3 and tells the user the exact root command to
// run (spec decision A5). Any other error keeps the runtime exit code 1, so a
// genuine IO failure is never silently downgraded.
func permissionError(err error, vmName, context string) error {
	if isPermission(err) {
		return fmt.Errorf("%w: %s: %v；需要 root 权限，请执行: sudo fnvm apply %s",
			ErrPrecondition, context, err, vmName)
	}
	return fmt.Errorf("%s: %w", context, err)
}

func isPermission(err error) bool {
	return errors.Is(err, fs.ErrPermission)
}
