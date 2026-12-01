package libvirtxml

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读取 testdata/%s: %v", name, err)
	}
	return data
}

func TestParseDomain(t *testing.T) {
	dom, err := Parse(readTestdata(t, "ovs.before.xml"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if dom.Name != "vm-ovs" {
		t.Errorf("Name = %q, want vm-ovs", dom.Name)
	}
	if dom.Title != "Windows 11 LTSC" {
		t.Errorf("Title = %q", dom.Title)
	}
	if dom.UUID != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("UUID = %q", dom.UUID)
	}
	if len(dom.Interfaces) != 1 {
		t.Fatalf("Interfaces = %d, want 1", len(dom.Interfaces))
	}
	iface := dom.Interfaces[0]
	if iface.Type != "bridge" {
		t.Errorf("Interface.Type = %q", iface.Type)
	}
	if iface.MAC != "ba:c6:8a:28:bb:f4" {
		t.Errorf("Interface.MAC = %q", iface.MAC)
	}
	if iface.Source != "enp9s0-ovs" || iface.SourceKind != "bridge" {
		t.Errorf("Interface.Source = %q (%q)", iface.Source, iface.SourceKind)
	}
	if iface.Model != "virtio" {
		t.Errorf("Interface.Model = %q", iface.Model)
	}
	if iface.VirtualPort != "openvswitch" {
		t.Errorf("Interface.VirtualPort = %q", iface.VirtualPort)
	}
	if !bytes.Equal(Render(dom), readTestdata(t, "ovs.before.xml")) {
		t.Error("Render 必须返回原始字节")
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse(nil); err == nil {
		t.Error("空文档应报错")
	}
	if _, err := Parse([]byte("<domain><devices>")); err == nil {
		t.Error("非法 XML 应报错")
	}
}

func TestRewriteGolden(t *testing.T) {
	for _, name := range []string{"ovs", "unknown-nodes", "double-quoted", "crlf"} {
		t.Run(name, func(t *testing.T) {
			before := readTestdata(t, name+".before.xml")
			after := readTestdata(t, name+".after.xml")
			dom, err := Parse(before)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(dom.Interfaces) != 1 {
				t.Fatalf("Interfaces = %d, want 1", len(dom.Interfaces))
			}
			res, err := Rewrite(dom, 0)
			if err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			if !res.Changed {
				t.Fatal("期望 changed=true")
			}
			if !bytes.Equal(res.XML, after) {
				t.Fatalf("黄金输出不一致\n--- got ---\n%s\n--- want ---\n%s\n--- diff ---\n%s",
					res.XML, after, Diff(res.XML, after, name))
			}

			// 幂等：对已改写输出再跑一次必须 changed=false 且字节不变。
			dom2, err := Parse(res.XML)
			if err != nil {
				t.Fatalf("Parse(rewritten): %v", err)
			}
			res2, err := Rewrite(dom2, 0)
			if err != nil {
				t.Fatalf("Rewrite(rewritten): %v", err)
			}
			if res2.Changed {
				t.Error("已改写输出再次 Rewrite 应为 changed=false")
			}
			if !bytes.Equal(res2.XML, res.XML) {
				t.Errorf("幂等失败：第二次输出与第一次不同\n%s", Diff(res.XML, res2.XML, name))
			}
		})
	}
}

func TestRewriteKeepsLineEndings(t *testing.T) {
	res, err := rewriteFixture(t, "crlf.before.xml")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ReplaceAll(res, []byte("\r\n"), nil), []byte("\n")) {
		t.Error("CRLF 文件中出现了裸 LF")
	}
	if !bytes.HasSuffix(res, []byte("\r\n")) {
		t.Error("CRLF 文件末尾换行丢失")
	}
}

func TestRewriteAlreadyDefault(t *testing.T) {
	before := readTestdata(t, "already-default.xml")
	dom, err := Parse(before)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Rewrite(dom, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Error("已是 network=default 时不应 changed")
	}
	if !bytes.Equal(res.XML, before) {
		t.Error("no-op 时输出必须与输入逐字节一致")
	}
	if diff := Diff(before, res.XML, "vm-default"); diff != "" {
		t.Errorf("no-op 时 diff 必须为空，got:\n%s", diff)
	}
}

func TestRewriteUnsupportedInterface(t *testing.T) {
	src := []byte(`<domain><devices><interface type='direct'><mac address='52:54:00:11:22:33'/><source dev='enp1s0' mode='bridge'/></interface></devices></domain>`)
	dom, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Rewrite(dom, 0); !errors.Is(err, ErrUnsupportedInterface) {
		t.Errorf("err = %v, want ErrUnsupportedInterface", err)
	}
}

func TestRewriteIndexOutOfRange(t *testing.T) {
	dom, err := Parse(readTestdata(t, "ovs.before.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Rewrite(dom, 3); !errors.Is(err, ErrInterfaceIndex) {
		t.Errorf("err = %v, want ErrInterfaceIndex", err)
	}
}

func TestRewriteMultipleInterfaces(t *testing.T) {
	src := []byte(`<domain><devices>
  <interface type='bridge'><mac address='52:54:00:00:00:01'/><source bridge='br0'/><model type='virtio'/></interface>
  <interface type='bridge'><mac address='52:54:00:00:00:02'/><source bridge='br1'/><model type='virtio'/></interface>
</devices></domain>`)
	dom, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Rewrite(dom, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(res.XML, []byte("bridge='br0'")) {
		t.Error("未选中的网卡不应被修改")
	}
	if bytes.Contains(res.XML, []byte("bridge='br1'")) {
		t.Error("选中的网卡 bridge source 应被移除")
	}
	if got := bytes.Count(res.XML, []byte("network='default'")); got != 1 {
		t.Errorf("network='default' 出现 %d 次, want 1", got)
	}
}

func TestDiff(t *testing.T) {
	a := []byte("line1\nline2\n")
	b := []byte("line1\nline3\n")
	diff := Diff(a, b, "vm.xml")
	if !strings.HasPrefix(diff, "--- a/vm.xml\n+++ b/vm.xml\n") {
		t.Errorf("diff 头不符合预期:\n%s", diff)
	}
	if !strings.Contains(diff, "-line2") || !strings.Contains(diff, "+line3") {
		t.Errorf("diff 内容不符合预期:\n%s", diff)
	}
	if got := Diff(a, a, "vm.xml"); got != "" {
		t.Errorf("相同输入 diff 应为空, got %q", got)
	}
}

func rewriteFixture(t *testing.T, name string) ([]byte, error) {
	t.Helper()
	dom, err := Parse(readTestdata(t, name))
	if err != nil {
		return nil, err
	}
	res, err := Rewrite(dom, 0)
	if err != nil {
		return nil, err
	}
	return res.XML, nil
}

func TestRewriteDoesNotMutateDomain(t *testing.T) {
	before := readTestdata(t, "ovs.before.xml")
	dom, err := Parse(before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Rewrite(dom, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(Render(dom), before) {
		t.Error("Rewrite 不应修改传入的 Domain")
	}
	if dom.Interfaces[0].Type != "bridge" {
		t.Errorf("Rewrite 不应修改 Interface 模型: %q", dom.Interfaces[0].Type)
	}
}

func TestRewriteNetworkDefaultBeforeMacIsNoop(t *testing.T) {
	src := []byte("<domain><devices><interface type='network'><source network='default'/><mac address='52:54:00:00:00:01'/></interface></devices></domain>")
	dom, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Rewrite(dom, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Error("已是 network=default 时不应重排/改写")
	}
	if !bytes.Equal(res.XML, src) {
		t.Errorf("no-op 输出应与输入一致, got %s", res.XML)
	}
}
