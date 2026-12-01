package virsh

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDomState(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"running\n", "running"},
		{"  shut off  \n\n", "shut off"},
		{"paused", "paused"},
		{"", "unknown"},
		{"\n\n", "unknown"},
	}
	for _, tc := range cases {
		if got := ParseDomState([]byte(tc.in)); got != tc.want {
			t.Errorf("ParseDomState(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseNetList(t *testing.T) {
	out := []byte(` Name      State    Autostart   Persistent
-------------------------------------------------
 default   active   yes         yes
 isolated  inactive no          no
`)
	nets := ParseNetList(out)
	if len(nets) != 2 {
		t.Fatalf("got %d networks, want 2: %+v", len(nets), nets)
	}
	if nets[0].Name != "default" || nets[0].State != "active" || nets[0].Autostart != "yes" || nets[0].Persistent != "yes" {
		t.Errorf("default 行解析错误: %+v", nets[0])
	}
	if nets[1].Name != "isolated" || nets[1].State != "inactive" || nets[1].Autostart != "no" {
		t.Errorf("isolated 行解析错误: %+v", nets[1])
	}
}

func TestParseNetListTolerant(t *testing.T) {
	// 列名大小写不同、列顺序不同、多空白、缺 Persistent 列、夹杂空行都必须容忍。
	out := []byte(`AUTOSTART   NAME       STATE

yes         default    active
no          foo        inactive

`)
	nets := ParseNetList(out)
	if len(nets) != 2 {
		t.Fatalf("got %d networks: %+v", len(nets), nets)
	}
	if nets[0].Name != "default" || nets[0].Autostart != "yes" || nets[0].State != "active" {
		t.Errorf("nets[0] = %+v", nets[0])
	}
	if nets[1].Name != "foo" || nets[1].State != "inactive" {
		t.Errorf("nets[1] = %+v", nets[1])
	}
	if got := ParseNetList(nil); len(got) != 0 {
		t.Errorf("空输入应返回空, got %+v", got)
	}
}

func TestExecRunner(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-virsh")
	script := "#!/bin/sh\necho \"running\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := ExecRunner{Bin: bin}
	out, err := r.Run("domstate", "vm-ovs")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(out) != "running\n" {
		t.Errorf("stdout = %q", out)
	}

	binFail := filepath.Join(dir, "fake-virsh-fail")
	if err := os.WriteFile(binFail, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = ExecRunner{Bin: binFail}.Run("net-list", "--all")
	if err == nil {
		t.Fatal("非零退出应报错")
	}
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("err 类型 = %T, want *CommandError", err)
	}
	if cmdErr.Stderr != "boom" {
		t.Errorf("Stderr = %q", cmdErr.Stderr)
	}
}
