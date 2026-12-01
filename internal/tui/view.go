package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// View renders the current screen. It is a pure function of the model.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(m.theme.title.Render("fnvm · 飞牛虚拟机 NAT 切换"))
	b.WriteString("\n")

	if m.help {
		b.WriteString(m.helpView())
		return b.String()
	}

	switch m.screen {
	case ScreenScanning:
		b.WriteString(m.scanningView())
	case ScreenList:
		b.WriteString(m.listView())
	case ScreenPlan:
		b.WriteString(m.planView())
	case ScreenConfirm:
		b.WriteString(m.confirmView())
	case ScreenExecuting:
		b.WriteString(m.executingView())
	case ScreenResult:
		b.WriteString(m.resultView())
	}
	return b.String()
}

// scanningView --------------------------------------------------------------

func (m Model) scanningView() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("扫描目录: %s\n\n", m.cfg.Dir))
	if m.scanErr != "" {
		b.WriteString(m.theme.fail.Render("✗ "+m.scanErr) + "\n\n")
		b.WriteString("r 重试   q 退出\n")
		return b.String()
	}
	b.WriteString(fmt.Sprintf("%s 正在扫描虚拟机…\n\n", m.spinnerFrameText()))
	b.WriteString(m.theme.dim.Render("q 退出") + "\n")
	return b.String()
}

func (m Model) spinnerFrameText() string {
	if len(spinnerFrames) == 0 {
		return "…"
	}
	return spinnerFrames[m.spinnerFrame%len(spinnerFrames)]
}

// listView ------------------------------------------------------------------

const (
	colTitle     = 22
	colDomain    = 14
	colState     = 10
	colNIC       = 16
	narrowWidth  = 80
	narrowHeight = 24
)

// compact reports whether the terminal is too small for the full table; the
// domain column is then folded away instead of overflowing (contract 8).
func (m Model) compact() bool {
	return m.width > 0 && (m.width < narrowWidth || m.height < narrowHeight)
}

func (m Model) listView() string {
	var b strings.Builder
	header := fmt.Sprintf("扫描目录: %s  ·  共 %d 台虚拟机", m.cfg.Dir, len(m.vms))
	if len(m.warnings) > 0 {
		header += fmt.Sprintf("  ·  %d 条扫描警告", len(m.warnings))
	}
	b.WriteString(header + "\n\n")

	if m.filter != "" && !m.filterInput {
		b.WriteString(m.theme.dim.Render(fmt.Sprintf("筛选: %s（esc 清除）", m.filter)) + "\n\n")
	}

	rows := m.visibleVMs()
	if len(rows) == 0 {
		b.WriteString("没有匹配的虚拟机（esc 清除筛选）\n")
	} else {
		b.WriteString(m.theme.dim.Render(m.tableHeader()) + "\n")
		for i, v := range rows {
			line := m.tableRow(v)
			if i == m.cursor {
				line = m.theme.selected.Render("▸ " + line)
			} else {
				line = "  " + line
			}
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n")
	b.WriteString(m.footer())
	return b.String()
}

func (m Model) tableHeader() string {
	if m.compact() {
		return pad("标题", colTitle) + "  " + pad("状态", colState) + "  " + pad("当前网卡类型", colNIC)
	}
	return pad("标题", colTitle) + "  " + pad("域名称", colDomain) + "  " +
		pad("状态", colState) + "  " + pad("当前网卡类型", colNIC)
}

func (m Model) tableRow(v vm.VM) string {
	title := displayTitle(v)
	state := strings.TrimSpace(v.State)
	if state == "" {
		state = "unknown"
	}
	if m.compact() {
		return pad(title, colTitle) + "  " + pad(state, colState) + "  " + pad(nicLabel(v), colNIC)
	}
	return pad(title, colTitle) + "  " + pad(v.DomainName, colDomain) + "  " +
		pad(state, colState) + "  " + pad(nicLabel(v), colNIC)
}

func (m Model) footer() string {
	var parts []string
	if m.screen == ScreenList {
		if m.filterInput {
			parts = []string{"过滤: " + m.filterBuf + "▌", "enter 应用", "esc 清除"}
		} else {
			parts = []string{"↑↓/jk 选择", "enter 计划", "/ 过滤", "r 重扫", "? 帮助", "q 退出"}
		}
	}
	var b strings.Builder
	if m.hint != "" {
		b.WriteString(m.theme.warn.Render("提示: "+m.hint) + "\n")
	}
	b.WriteString(m.theme.dim.Render(strings.Join(parts, "   ")))
	b.WriteString("\n")
	return b.String()
}

// planView ------------------------------------------------------------------

func (m Model) planView() string {
	var b strings.Builder
	if m.planLoading {
		b.WriteString(fmt.Sprintf("%s 正在生成计划…\n", m.spinnerFrameText()))
		return b.String()
	}
	if m.planErr != nil {
		b.WriteString(m.theme.fail.Render("无法生成计划：") + "\n\n")
		b.WriteString(m.planErr.Error() + "\n\n")
		b.WriteString("esc 返回\n")
		return b.String()
	}

	title := displayName(m.plan.VM.Title, m.plan.VM.Name)
	b.WriteString(fmt.Sprintf("计划: %s (%s)  状态: %s\n", title, m.plan.VM.Name, m.plan.VM.State))
	b.WriteString(fmt.Sprintf("文件: %s\n", m.plan.Path))
	if m.plan.Backup != "" {
		b.WriteString(fmt.Sprintf("备份: %s\n", m.plan.Backup))
	}
	b.WriteString("\n原因: " + m.plan.Reason + "\n\n")

	if m.plan.Changed && m.plan.Diff != "" {
		b.WriteString(m.diffView())
	} else {
		b.WriteString("差异: 无（XML 保持不变）\n")
	}
	b.WriteString("\n动作:\n")
	for i, step := range m.plan.Steps {
		b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, m.stepLine(step)))
	}

	if m.needsRoot {
		b.WriteString("\n" + m.theme.warn.Render(fmt.Sprintf("需要 sudo：当前用户无法写入 %s", m.plan.Path)) + "\n")
		b.WriteString("建议命令: sudo fnvm apply " + m.plan.VM.Name + "\n")
	}
	for _, warning := range m.plan.Warnings {
		b.WriteString(m.theme.warn.Render("警告: "+warning) + "\n")
	}

	b.WriteString("\n")
	if m.needsRoot {
		b.WriteString("需要 root 权限，无法进入确认页；esc 返回\n")
	} else {
		b.WriteString("enter 继续   esc 返回\n")
	}
	if m.hint != "" {
		b.WriteString(m.theme.warn.Render("提示: " + m.hint))
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) stepLine(step engine.Step) string {
	name := pad(step.Name, 11)
	status := stepStatusStyle(m.theme, step.Status).Render(pad(string(step.Status), 8))
	return name + status + " " + step.Detail
}

func (m Model) diffView() string {
	lines := m.diffLines()
	total := len(lines)
	page := m.diffPageSize()
	start := m.diffScroll
	if start > total-page && total > page {
		start = total - page
	}
	if start < 0 {
		start = 0
	}
	end := start + page
	if end > total {
		end = total
	}

	var b strings.Builder
	window := 0
	if total > 0 {
		window = start + 1
	}
	b.WriteString(m.theme.dim.Render(fmt.Sprintf(
		"差异 第 %d-%d 行 / 共 %d 行  ↑↓ 滚动  PgUp/PgDn 翻页  g/G 首尾", window, end, total)) + "\n")
	for _, line := range lines[start:end] {
		b.WriteString(m.styleDiffLine(line) + "\n")
	}
	return b.String()
}

func (m Model) styleDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		return m.theme.dim.Render(line)
	case strings.HasPrefix(line, "+"):
		return m.theme.ok.Render(line)
	case strings.HasPrefix(line, "-"):
		return m.theme.fail.Render(line)
	case strings.HasPrefix(line, "@@"):
		return m.theme.accent.Render(line)
	default:
		return line
	}
}

// confirmView ---------------------------------------------------------------

func (m Model) confirmView() string {
	var b strings.Builder
	title := displayName(m.plan.VM.Title, m.plan.VM.Name)
	b.WriteString(fmt.Sprintf("确认: %s (%s)\n\n", title, m.plan.VM.Name))
	b.WriteString(fmt.Sprintf("目标文件: %s\n", m.plan.Path))
	b.WriteString(fmt.Sprintf("需要 root: %s\n", yesNo(m.needsRoot)))
	running := isRunning(m.plan.VM.State)
	if running {
		b.WriteString("VM 运行中: 是（改动将在下次启动生效）\n")
	} else {
		b.WriteString("VM 运行中: 否\n")
	}
	if m.plan.Backup != "" {
		b.WriteString(fmt.Sprintf("将写入的备份: %s\n", m.plan.Backup))
	} else {
		b.WriteString("将写入的备份: （无需变更，不创建备份）\n")
	}
	if running {
		b.WriteString("\n" + m.theme.warn.Render("警告: 虚拟机当前正在运行，virsh define 后配置在下次启动生效") + "\n")
	}
	if m.plan.Changed {
		b.WriteString("\n将执行: 备份 → 原子写回 → virsh define → 保障 default 网络 → 校验\n")
	} else {
		b.WriteString("\n将执行: 无变更（不会写盘、不会调用 virsh）\n")
	}
	b.WriteString("\ny 执行   n/esc 返回计划\n")
	if m.hint != "" {
		b.WriteString(m.theme.warn.Render("提示: " + m.hint))
		b.WriteString("\n")
	}
	return b.String()
}

// executingView -------------------------------------------------------------

func (m Model) executingView() string {
	var b strings.Builder
	title := displayName(m.plan.VM.Title, m.plan.VM.Name)
	b.WriteString(fmt.Sprintf("执行中: %s (%s)\n", title, m.plan.VM.Name))
	if m.plan.Path != "" {
		b.WriteString(fmt.Sprintf("文件: %s\n", m.plan.Path))
	}
	b.WriteString("\n")
	for i, step := range m.steps {
		b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, m.stepLine(step)))
	}
	b.WriteString("\n")
	b.WriteString(m.theme.dim.Render("执行中，请勿中断（按键已忽略）") + "\n")
	return b.String()
}

// resultView ----------------------------------------------------------------

func (m Model) resultView() string {
	var b strings.Builder
	result := m.result
	title := displayName(result.VM.Title, result.VM.Name)

	b.WriteString("结果: ")
	switch {
	case m.applyErr != nil:
		b.WriteString(m.theme.fail.Render("失败 - "+m.applyErr.Error()) + "\n")
	case result.DryRun:
		b.WriteString("dry-run，未写盘\n")
	case result.Changed:
		b.WriteString(m.theme.ok.Render("已切换为 network=default") + "\n")
	default:
		b.WriteString("无需变更\n")
	}
	if title != "" {
		b.WriteString(fmt.Sprintf("VM: %s (%s)\n", title, result.VM.Name))
	}
	if result.RolledBack {
		b.WriteString(m.theme.warn.Render("已自动回滚：本次备份已恢复，原文件内容未改变") + "\n")
	}
	if result.Backup != "" {
		b.WriteString(fmt.Sprintf("备份: %s\n", result.Backup))
		b.WriteString(fmt.Sprintf("回滚命令: sudo fnvm rollback %s --backup %s\n", result.VM.Name, result.Backup))
	}
	if len(m.steps) > 0 {
		b.WriteString("\n步骤:\n")
		for i, step := range m.steps {
			b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, m.stepLine(step)))
		}
	}
	for _, warning := range result.Warnings {
		b.WriteString(m.theme.warn.Render("警告: "+warning) + "\n")
	}
	b.WriteString("\nr 重扫   q 退出\n")
	return b.String()
}

// helpView ------------------------------------------------------------------

func (m Model) helpView() string {
	lines := []string{
		"帮助",
		"",
		"↑↓/jk     列表移动选择；计划页滚动差异",
		"PgUp/PgDn 计划页整页滚动差异",
		"g/G       计划页跳转开头 / 末尾（g 开头、G 末尾）",
		"enter     进入计划 / 进入确认",
		"/         过滤（实时，enter 应用，esc 清除）",
		"r         重扫；在结果页重扫",
		"?         打开/关闭本帮助",
		"y / n     确认页执行 / 取消",
		"esc       返回上一步",
		"q         退出",
		"",
		"非 root 或目标文件不可写时，计划页只读：不进入确认页，也不发起写操作。",
	}
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// formatting helpers --------------------------------------------------------

func displayTitle(v vm.VM) string {
	if strings.TrimSpace(v.Title) != "" {
		return v.Title
	}
	return v.DomainName
}

func displayName(title, name string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return name
}

func nicLabel(v vm.VM) string {
	if len(v.Interfaces) == 0 {
		return "-"
	}
	types := make([]string, 0, len(v.Interfaces))
	for _, iface := range v.Interfaces {
		kind := iface.Type
		if kind == "" {
			kind = "?"
		}
		if iface.Type == "network" && iface.SourceKind == "network" && iface.Source != "" {
			kind = "network:" + iface.Source
		}
		types = append(types, kind)
	}
	return strings.Join(types, ",")
}

func yesNo(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

// pad renders s left-aligned in width terminal cells, truncating display-safe
// when s is wider than the column.
func pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) > width {
		s = truncate(s, width)
	}
	return s + strings.Repeat(" ", width-lipgloss.Width(s))
}

func truncate(s string, width int) string {
	var b strings.Builder
	used := 0
	for _, r := range s {
		cell := lipgloss.Width(string(r))
		if used+cell > width {
			break
		}
		b.WriteRune(r)
		used += cell
	}
	return b.String()
}
