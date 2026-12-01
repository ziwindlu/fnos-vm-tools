package cli

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ziwindlu/fnos-vm-tools/internal/testenv"
)

// jsonFailureDocument decodes a failed --json payload and returns the raw
// top-level fields. It fails the test when stdout is not exactly one JSON
// object (a failure must never emit two documents or a bare string).
func jsonFailureDocument(t *testing.T, stdout string) map[string]json.RawMessage {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(stdout))
	fields := map[string]json.RawMessage{}
	if err := decoder.Decode(&fields); err != nil {
		t.Fatalf("失败场景 --json 必须是合法 JSON 对象: %v\n%s", err, stdout)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("失败场景 --json 只能输出一个 JSON 文档，实际还有多余内容: %v\n%s", err, stdout)
	}
	return fields
}

// requireUnifiedError asserts the stable failure shape shared by every command:
// an "error" object with code/kind/message. Callers pass the expected code and
// kind, plus whether a partial "result" object is expected.
func requireUnifiedError(t *testing.T, fields map[string]json.RawMessage, wantCode int, wantKind string, wantResult bool) {
	t.Helper()
	raw, ok := fields["error"]
	if !ok {
		t.Fatalf("失败 JSON 缺少 error 字段: %v", fields)
	}
	var payload struct {
		Code    int    `json:"code"`
		Kind    string `json:"kind"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("error 必须是与成功/失败无关的统一对象 {code,kind,message}，实际 %s: %v", raw, err)
	}
	if payload.Code != wantCode || payload.Kind != wantKind {
		t.Errorf("error.code/kind = %d/%q，期望 %d/%q", payload.Code, payload.Kind, wantCode, wantKind)
	}
	if strings.TrimSpace(payload.Message) == "" {
		t.Error("error.message 不能为空")
	}
	_, hasResult := fields["result"]
	if hasResult != wantResult {
		t.Errorf("result 字段存在 = %t，期望 %t: %v", hasResult, wantResult, fields)
	}
	if !wantResult {
		return
	}
	var partial map[string]json.RawMessage
	if err := json.Unmarshal(fields["result"], &partial); err != nil {
		t.Fatalf("result 必须是对象: %v", err)
	}
	if _, ok := partial["steps"]; !ok {
		t.Errorf("部分结果应保留 steps（失败步骤对排查有用）: %v", partial)
	}
}

// TestJSONFailureShapeIsUnified 锁定票 6 的挂账项：无论命令是 list/plan 还是
// apply/rollback/net ensure，失败时 --json 都输出同一个信封——error 对象
// {code,kind,message}，命令已产生的部分结果放在 result 下。
func TestJSONFailureShapeIsUnified(t *testing.T) {
	// list：运行期错误（目录不存在），没有部分结果。
	missing := filepath.Join(t.TempDir(), "missing-root")
	code, stdout, _ := run(t, "list", "--root", missing, "--json")
	if code != 1 {
		t.Fatalf("list exit = %d, want 1", code)
	}
	requireUnifiedError(t, jsonFailureDocument(t, stdout), 1, "runtime", false)

	// plan：用法错误（VM 不存在），没有部分结果。
	code, stdout, _ = run(t, "plan", "no-such-vm", "--root", fakeroot(t), "--no-virsh", "--json")
	if code != 2 {
		t.Fatalf("plan exit = %d, want 2", code)
	}
	requireUnifiedError(t, jsonFailureDocument(t, stdout), 2, "usage", false)

	// apply：运行期错误（define 失败并自动回滚），保留步骤与 rolled_back。
	root := applyRoot(t)
	script := testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{
		FailOnceCommands: map[string]int{"define": 1},
	})
	code, stdout, _ = run(t, "apply", "vm-ovs", "--root", root.Dir, "--virsh", script.Path, "--yes", "--json")
	if code != 1 {
		t.Fatalf("apply exit = %d, want 1", code)
	}
	fields := jsonFailureDocument(t, stdout)
	requireUnifiedError(t, fields, 1, "runtime", true)
	var partial struct {
		RolledBack bool `json:"rolled_back"`
	}
	if err := json.Unmarshal(fields["result"], &partial); err != nil || !partial.RolledBack {
		t.Errorf("apply 失败的部分结果应说明已自动回滚: %+v err=%v", partial, err)
	}

	// apply：状态冲突（exit 4），同样走统一信封。
	root = applyRoot(t)
	code, stdout, _ = run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes",
		"--expect-sha256", strings.Repeat("0", 64), "--json")
	if code != 4 {
		t.Fatalf("apply conflict exit = %d, want 4", code)
	}
	requireUnifiedError(t, jsonFailureDocument(t, stdout), 4, "conflict", true)

	// rollback：没有备份（exit 2），保留结果对象。
	root = applyRoot(t)
	code, stdout, _ = run(t, "rollback", "vm-ovs", "--root", root.Dir, "--no-virsh", "--json")
	if code != 2 {
		t.Fatalf("rollback exit = %d, want 2", code)
	}
	requireUnifiedError(t, jsonFailureDocument(t, stdout), 2, "usage", true)

	// net ensure：default 未定义（exit 3），保留结果对象。
	root = testenv.NewRoot(t)
	script = testenv.NewVirshScript(t, root.Dir, testenv.VirshConfig{NetList: testenv.NetListHeader})
	code, stdout, _ = run(t, "net", "ensure", "--root", root.Dir, "--virsh", script.Path, "--json")
	if code != 3 {
		t.Fatalf("net ensure exit = %d, want 3", code)
	}
	requireUnifiedError(t, jsonFailureDocument(t, stdout), 3, "precondition", true)
}

// TestJSONSuccessShapeUnchanged 保证统一失败信封不会改变成功输出：
// 成功时没有 error 字段，仍然是原有结果对象。
func TestJSONSuccessShapeUnchanged(t *testing.T) {
	root := applyRoot(t)
	code, stdout, stderr := run(t, "apply", "vm-ovs", "--root", root.Dir, "--no-virsh", "--yes", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &fields); err != nil {
		t.Fatalf("成功 --json 必须是合法 JSON 对象: %v\n%s", err, stdout)
	}
	if _, ok := fields["error"]; ok {
		t.Errorf("成功输出不应带 error 字段: %s", stdout)
	}
	for _, key := range []string{"vm", "changed", "steps"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("成功输出缺少稳定字段 %q: %s", key, stdout)
		}
	}
}
