package vm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ziwindlu/fnos-vm-tools/internal/virsh"
)

const testFakeroot = "../../testdata/fakeroot"

func fakeRunner(states map[string]string) virsh.Runner {
	return runnerFunc(func(args ...string) ([]byte, error) {
		if len(args) == 2 && args[0] == "domstate" {
			if s, ok := states[args[1]]; ok {
				return []byte(s + "\n"), nil
			}
			return nil, errors.New("domain not found")
		}
		return nil, errors.New("unexpected command")
	})
}

type runnerFunc func(args ...string) ([]byte, error)

func (f runnerFunc) Run(args ...string) ([]byte, error) { return f(args...) }

func TestScan(t *testing.T) {
	s := Scanner{LibvirtDir: filepath.Join(testFakeroot, "etc/libvirt/qemu")}
	res, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.VMs) != 6 {
		t.Fatalf("got %d VMs, want 6: %+v", len(res.VMs), res.VMs)
	}
	// 按域名称排序，输出稳定。
	want := []string{"vm-default", "vm-direct", "vm-dup-title", "vm-multi", "vm-ovs", "vm-unknown"}
	for i, name := range want {
		if res.VMs[i].DomainName != name {
			t.Errorf("VMs[%d].DomainName = %q, want %q", i, res.VMs[i].DomainName, name)
		}
		if res.VMs[i].State != "unknown" {
			t.Errorf("无 runner 时 State = %q, want unknown", res.VMs[i].State)
		}
	}
	if res.VMs[4].Title != "Windows 11 LTSC" {
		t.Errorf("vm-ovs Title = %q", res.VMs[4].Title)
	}
	if !filepath.IsAbs(res.VMs[0].FilePath) {
		t.Errorf("FilePath 应为绝对路径: %q", res.VMs[0].FilePath)
	}
	if len(res.VMs[4].Interfaces) != 1 {
		t.Errorf("vm-ovs Interfaces = %d", len(res.VMs[4].Interfaces))
	}
}

func TestScanWithRunner(t *testing.T) {
	s := Scanner{
		LibvirtDir: filepath.Join(testFakeroot, "etc/libvirt/qemu"),
		Runner: fakeRunner(map[string]string{
			"vm-ovs":     "shut off",
			"vm-multi":   "running",
			"vm-default": "paused",
		}),
	}
	res, err := s.Scan()
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, v := range res.VMs {
		states[v.DomainName] = v.State
	}
	if states["vm-ovs"] != "shut off" || states["vm-multi"] != "running" || states["vm-default"] != "paused" {
		t.Errorf("状态合并不正确: %+v", states)
	}
	if states["vm-direct"] != "unknown" {
		t.Errorf("domstate 失败时应为 unknown, got %q", states["vm-direct"])
	}
	if len(res.Warnings) == 0 {
		t.Error("domstate 失败应记录 warning")
	}
}

func TestScanSkipsBrokenXML(t *testing.T) {
	dir := t.TempDir()
	good, err := os.ReadFile(filepath.Join(testFakeroot, "etc/libvirt/qemu/vm-ovs.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vm-ovs.xml"), good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.xml"), []byte("<domain><devices>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignore me"), 0o600); err != nil {
		t.Fatal(err)
	}
	scanner := Scanner{LibvirtDir: dir}
	res, err := scanner.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VMs) != 1 || res.VMs[0].DomainName != "vm-ovs" {
		t.Errorf("应只保留可解析的 vm-ovs: %+v", res.VMs)
	}
	if len(res.Warnings) == 0 {
		t.Error("坏 XML 应产生 warning")
	}
}

func TestScanMissingDir(t *testing.T) {
	s := Scanner{LibvirtDir: filepath.Join(t.TempDir(), "does-not-exist")}
	if _, err := s.Scan(); err == nil {
		t.Error("目录不存在应报错")
	}
}

func TestResolve(t *testing.T) {
	s := Scanner{LibvirtDir: filepath.Join(testFakeroot, "etc/libvirt/qemu")}

	t.Run("by domain name", func(t *testing.T) {
		v, _, err := s.Resolve("vm-ovs")
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if v.DomainName != "vm-ovs" {
			t.Errorf("DomainName = %q", v.DomainName)
		}
	})

	t.Run("by title", func(t *testing.T) {
		v, _, err := s.Resolve("Debian NAT")
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if v.DomainName != "vm-default" {
			t.Errorf("DomainName = %q", v.DomainName)
		}
	})

	t.Run("ambiguous title", func(t *testing.T) {
		_, candidates, err := s.Resolve("Windows 11 LTSC")
		if !errors.Is(err, ErrAmbiguous) {
			t.Fatalf("err = %v, want ErrAmbiguous", err)
		}
		if len(candidates) != 2 {
			t.Errorf("candidates = %d, want 2: %+v", len(candidates), candidates)
		}
	})

	t.Run("not found", func(t *testing.T) {
		_, candidates, err := s.Resolve("nope")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if len(candidates) != 6 {
			t.Errorf("not found 时也应返回候选列表, got %d", len(candidates))
		}
	})
}
