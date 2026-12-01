// Package tui implements the fnvm interactive interface: scan, VM list, plan,
// confirm, execution progress and result.
//
// The package never touches the filesystem or starts a process itself. It talks
// to the engine through two narrow seams, Scanner (read-only discovery) and
// Applier (plan/apply), and renders with bubbletea/lipgloss. That keeps the
// whole Elm loop testable without a terminal and guarantees that the TUI goes
// through exactly the same code path as the CLI (spec §5, §6).
package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
	"github.com/ziwindlu/fnos-vm-tools/internal/vm"
)

// Scanner is the read-only discovery seam. *vm.Scanner implements it.
type Scanner interface {
	Scan() (vm.ScanResult, error)
}

// Applier is the write-path seam. *engine.Engine implements it.
type Applier interface {
	Plan(query string, opts engine.PlanOptions) (engine.Plan, error)
	Apply(query string, opts engine.ApplyOptions) (engine.ApplyResult, error)
}

// Config wires the TUI to its seams and presentation options.
type Config struct {
	// Scanner discovers VMs. Nil means scanning always fails.
	Scanner Scanner
	// Applier plans and applies the write path. Nil means the TUI is read-only.
	Applier Applier
	// Dir is the scanned libvirt directory, shown on the scanning screen.
	Dir string
	// Steps receives live step updates from the engine (engine.OnStep). Nil
	// disables progress streaming; the result page still shows the final steps.
	Steps <-chan engine.Step
	// WriteProbe reports whether the current user may write path. It is called
	// once per plan; a false answer degrades the plan to a read-only view
	// (spec decision A5). Nil means "always writable".
	WriteProbe func(path string) bool
	// NoColor disables every ANSI attribute (--no-color / NO_COLOR).
	NoColor bool
}

// Screen identifies the active screen.
type Screen int

const (
	// ScreenScanning is the entry screen: a loading indicator, then either the
	// list or a readable error with r/q.
	ScreenScanning Screen = iota
	// ScreenList is the VM table with filtering and help.
	ScreenList
	// ScreenPlan shows the reason, the scrollable unified diff and the steps.
	ScreenPlan
	// ScreenConfirm summarises what will be written and asks for y/n.
	ScreenConfirm
	// ScreenExecuting streams step statuses.
	ScreenExecuting
	// ScreenResult shows the outcome, the backup and the rollback command.
	ScreenResult
)

// Model is the bubbletea Elm state. It is a value type: Update returns a new
// value, which makes state transitions directly unit testable.
type Model struct {
	cfg   Config
	theme *theme

	screen Screen
	width  int
	height int

	spinnerFrame int

	// scanning / list
	scanErr  string
	vms      []vm.VM
	warnings []string
	cursor   int
	filter   string

	// filterInput is true while '/' is capturing keystrokes.
	filterInput bool
	filterBuf   string
	help        bool
	hint        string

	// plan (ScreenPlan / ScreenConfirm)
	selected    vm.VM
	plan        engine.Plan
	planErr     error
	planLoading bool
	needsRoot   bool
	diffScroll  int
	// planSeq tags every plan request. A planDoneMsg carrying an older seq is
	// discarded: without it, a slow plan for a previously selected VM would
	// overwrite the plan of the VM selected afterwards (regression 3-1).
	planSeq int

	// execution / result
	steps    []engine.Step
	result   engine.ApplyResult
	applyErr error
	// runID tags every apply run (and its step messages) so a leftover
	// stepMsg from a previous run can never land on the next execution screen
	// (regression 3-2).
	runID int
}

// New builds the initial model on the scanning screen.
func New(cfg Config) Model {
	return Model{
		cfg:    cfg,
		theme:  newTheme(cfg.NoColor),
		screen: ScreenScanning,
		width:  100,
		height: 30,
	}
}

// messages ------------------------------------------------------------------

type scanTickMsg struct{}

type scanDoneMsg struct {
	result vm.ScanResult
	err    error
}

type planDoneMsg struct {
	seq  int
	plan engine.Plan
	err  error
}

type stepMsg struct {
	runID int
	step  engine.Step
}

type applyDoneMsg struct {
	runID  int
	result engine.ApplyResult
	err    error
}

// spinnerInterval and spinnerFrame control the loading indicator.
const spinnerInterval = 120 * time.Millisecond

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Init starts the initial scan and the loading animation.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.scanCmd(), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return scanTickMsg{} })
}

func (m Model) scanCmd() tea.Cmd {
	scanner := m.cfg.Scanner
	return func() tea.Msg {
		if scanner == nil {
			return scanDoneMsg{err: fmt.Errorf("未配置扫描器")}
		}
		result, err := scanner.Scan()
		return scanDoneMsg{result: result, err: err}
	}
}

// planCmd plans the selected VM off the update loop, so scanning and planning
// never block keystrokes. seq is the generation of this request; the answer is
// dropped when a newer request has been issued in the meantime.
func (m Model) planCmd(seq int) tea.Cmd {
	query := m.selected.DomainName
	applier := m.cfg.Applier
	return func() tea.Msg {
		if applier == nil {
			return planDoneMsg{seq: seq, err: fmt.Errorf("未配置引擎，无法生成计划")}
		}
		plan, err := applier.Plan(query, engine.PlanOptions{})
		return planDoneMsg{seq: seq, plan: plan, err: err}
	}
}

// applyCmd runs the write path off the update loop. Force is always set: the
// confirm screen is the interactive confirmation that stands in for --force,
// and the engine still refuses when no confirmation screen was shown.
func (m Model) applyCmd(runID int) tea.Cmd {
	query := m.selected.DomainName
	applier := m.cfg.Applier
	sha := m.plan.SHA256
	return func() tea.Msg {
		if applier == nil {
			return applyDoneMsg{runID: runID, err: fmt.Errorf("未配置引擎，无法执行")}
		}
		result, err := applier.Apply(query, engine.ApplyOptions{
			Force:        true,
			ExpectSHA256: sha,
		})
		return applyDoneMsg{runID: runID, result: result, err: err}
	}
}

// waitStepCmd waits for one engine step. The update loop re-issues it after
// every step, so progress keeps flowing while execution continues.
func waitStepCmd(steps <-chan engine.Step, runID int) tea.Cmd {
	if steps == nil {
		return nil
	}
	return func() tea.Msg {
		step, ok := <-steps
		if !ok {
			return nil
		}
		return stepMsg{runID: runID, step: step}
	}
}

// Update --------------------------------------------------------------------

// Update handles one bubbletea message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampDiffScroll()
		return m, nil

	case scanTickMsg:
		if m.screen == ScreenScanning {
			m.spinnerFrame++
			return m, tickCmd()
		}
		return m, nil

	case scanDoneMsg:
		return m.handleScanDone(msg)

	case planDoneMsg:
		return m.handlePlanDone(msg)

	case stepMsg:
		if msg.runID != m.runID {
			// A step left over from an earlier apply run: drop it, but keep
			// waiting for this run's own progress.
			if m.screen == ScreenExecuting {
				return m, waitStepCmd(m.cfg.Steps, m.runID)
			}
			return m, nil
		}
		m.applyStep(msg.step)
		if m.screen == ScreenExecuting {
			return m, waitStepCmd(m.cfg.Steps, m.runID)
		}
		return m, nil

	case applyDoneMsg:
		if msg.runID != m.runID {
			return m, nil
		}
		m.result = msg.result
		m.applyErr = msg.err
		if len(msg.result.Steps) > 0 {
			m.steps = msg.result.Steps
		}
		m.screen = ScreenResult
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleScanDone(msg scanDoneMsg) (tea.Model, tea.Cmd) {
	m.scanErr = ""
	m.vms = nil
	m.warnings = nil
	if msg.err != nil {
		m.scanErr = msg.err.Error()
		m.screen = ScreenScanning
		return m, nil
	}
	m.vms = msg.result.VMs
	m.warnings = msg.result.Warnings
	if len(m.vms) == 0 {
		m.scanErr = fmt.Sprintf("在 %s 下未发现任何虚拟机（*.xml）", m.cfg.Dir)
		m.screen = ScreenScanning
		return m, nil
	}
	m.screen = ScreenList
	m.cursor = 0
	m.filter = ""
	m.filterBuf = ""
	m.filterInput = false
	m.help = false
	m.hint = ""
	m.diffScroll = 0
	m.spinnerFrame = 0
	return m, nil
}

func (m Model) handlePlanDone(msg planDoneMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.planSeq {
		// The selected VM changed after this request was issued; the newer
		// request owns the plan screen.
		return m, nil
	}
	m.planLoading = false
	if msg.err != nil {
		m.planErr = msg.err
		m.screen = ScreenPlan
		return m, nil
	}
	m.plan = msg.plan
	m.planErr = nil
	m.diffScroll = 0
	m.needsRoot = false
	if m.plan.Changed && m.cfg.WriteProbe != nil && !m.cfg.WriteProbe(m.plan.Path) {
		m.needsRoot = true
	}
	return m, nil
}

func (m *Model) applyStep(step engine.Step) {
	for i := range m.steps {
		if m.steps[i].Name == step.Name {
			m.steps[i] = step
			return
		}
	}
	m.steps = append(m.steps, step)
}

// keys ----------------------------------------------------------------------

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.help {
		m.help = false
		return m, nil
	}
	switch m.screen {
	case ScreenScanning:
		return m.handleScanKey(msg)
	case ScreenList:
		return m.handleListKey(msg)
	case ScreenPlan:
		return m.handlePlanKey(msg)
	case ScreenConfirm:
		return m.handleConfirmKey(msg)
	case ScreenExecuting:
		// Writes are in flight: keys must not interrupt them (contract 9).
		return m, nil
	case ScreenResult:
		return m.handleResultKey(msg)
	}
	return m, nil
}

func (m Model) handleScanKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "r":
		m.scanErr = ""
		m.vms = nil
		return m, tea.Batch(m.scanCmd(), tickCmd())
	}
	return m, nil
}

func (m Model) handleListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.filterInput {
		return m.handleFilterKey(msg)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.moveCursor(-1)
	case "down", "j":
		m.moveCursor(1)
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(m.visibleVMs()) - 1
		m.clampCursor()
	case "enter":
		rows := m.visibleVMs()
		if len(rows) == 0 {
			m.hint = "没有匹配的虚拟机"
			return m, nil
		}
		m.selected = rows[m.cursor]
		m.plan = engine.Plan{}
		m.planErr = nil
		m.planLoading = true
		m.needsRoot = false
		m.hint = ""
		m.screen = ScreenPlan
		m.planSeq++
		return m, m.planCmd(m.planSeq)
	case "/":
		m.filterInput = true
		m.filterBuf = m.filter
		m.hint = ""
	case "?":
		m.help = true
	case "r":
		m.scanErr = ""
		m.vms = nil
		m.filter = ""
		m.filterBuf = ""
		m.filterInput = false
		m.hint = ""
		m.screen = ScreenScanning
		return m, tea.Batch(m.scanCmd(), tickCmd())
	}
	return m, nil
}

func (m Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		m.filter = m.filterBuf
		m.filterInput = false
		m.cursor = 0
	case tea.KeyEsc:
		m.filter = ""
		m.filterBuf = ""
		m.filterInput = false
		m.cursor = 0
	case tea.KeyBackspace:
		runes := []rune(m.filterBuf)
		if len(runes) > 0 {
			m.filterBuf = string(runes[:len(runes)-1])
		}
		m.filter = m.filterBuf
		m.cursor = 0
	case tea.KeyRunes, tea.KeySpace:
		m.filterBuf += msg.String()
		m.filter = m.filterBuf
		m.cursor = 0
	case tea.KeyCtrlC:
		return m, tea.Quit
	}
	m.clampCursor()
	return m, nil
}

func (m Model) handlePlanKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.backToList()
	case "up", "k":
		m.scrollDiff(-1)
	case "down", "j":
		m.scrollDiff(1)
	case "pgup":
		m.scrollDiff(-m.diffPageSize())
	case "pgdown":
		m.scrollDiff(m.diffPageSize())
	case "g", "home":
		m.diffScroll = 0
	case "G", "end":
		m.diffScroll = m.maxDiffScroll()
	case "enter":
		if m.planLoading {
			m.hint = "正在生成计划…"
			return m, nil
		}
		if m.planErr != nil {
			m.hint = "计划失败，esc 返回列表"
			return m, nil
		}
		if m.needsRoot {
			m.hint = fmt.Sprintf("需要 root 权限：sudo fnvm apply %s", m.selected.DomainName)
			return m, nil
		}
		m.hint = ""
		m.screen = ScreenConfirm
	}
	return m, nil
}

func (m Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		m.steps = pendingSteps(m.plan.Steps)
		m.applyErr = nil
		m.result = engine.ApplyResult{}
		m.hint = ""
		m.screen = ScreenExecuting
		m.runID++
		return m, tea.Batch(m.applyCmd(m.runID), waitStepCmd(m.cfg.Steps, m.runID))
	case "n", "esc", "ctrl+c":
		m.screen = ScreenPlan
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) handleResultKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c", "esc":
		return m, tea.Quit
	case "r":
		m.scanErr = ""
		m.vms = nil
		m.filter = ""
		m.filterBuf = ""
		m.screen = ScreenScanning
		return m, tea.Batch(m.scanCmd(), tickCmd())
	}
	return m, nil
}

func (m *Model) backToList() {
	m.screen = ScreenList
	m.plan = engine.Plan{}
	m.planErr = nil
	m.planLoading = false
	m.needsRoot = false
	m.diffScroll = 0
	m.hint = ""
}

// list helpers --------------------------------------------------------------

func (m Model) visibleVMs() []vm.VM {
	query := strings.ToLower(strings.TrimSpace(m.filter))
	if query == "" {
		return m.vms
	}
	rows := make([]vm.VM, 0, len(m.vms))
	for _, v := range m.vms {
		haystack := strings.ToLower(strings.Join([]string{
			v.Title, v.DomainName, v.State, nicLabel(v),
		}, " "))
		if strings.Contains(haystack, query) {
			rows = append(rows, v)
		}
	}
	return rows
}

func (m *Model) moveCursor(delta int) {
	m.cursor += delta
	m.clampCursor()
}

func (m *Model) clampCursor() {
	n := len(m.visibleVMs())
	switch {
	case n == 0:
		m.cursor = 0
	case m.cursor >= n:
		m.cursor = n - 1
	case m.cursor < 0:
		m.cursor = 0
	}
}

func pendingSteps(plan []engine.Step) []engine.Step {
	steps := make([]engine.Step, 0, len(plan))
	for _, step := range plan {
		steps = append(steps, engine.Step{Name: step.Name, Status: engine.StatusPending})
	}
	return steps
}

// diff helpers --------------------------------------------------------------

// diffPageSize is the number of diff lines that fit on screen. The plan screen
// reserves a fixed header plus the step list, and never shows fewer than three
// lines so tiny terminals still scroll instead of crashing.
func (m Model) diffPageSize() int {
	size := m.height - 16
	if size < 3 {
		size = 3
	}
	return size
}

func (m Model) diffLines() []string {
	if strings.TrimSpace(m.plan.Diff) == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(m.plan.Diff, "\n"), "\n")
}

func (m Model) maxDiffScroll() int {
	max := len(m.diffLines()) - m.diffPageSize()
	if max < 0 {
		return 0
	}
	return max
}

func (m *Model) scrollDiff(delta int) {
	m.diffScroll += delta
	m.clampDiffScroll()
}

func (m *Model) clampDiffScroll() {
	if m.diffScroll > m.maxDiffScroll() {
		m.diffScroll = m.maxDiffScroll()
	}
	if m.diffScroll < 0 {
		m.diffScroll = 0
	}
}

func isRunning(state string) bool {
	return strings.Contains(strings.ToLower(state), "running")
}
