// Package libvirtxml parses libvirt domain XML and rewrites a network
// interface from a bridge/OVS setup to the libvirt "default" NAT network.
//
// Everything in this package is pure: no file IO, no process execution. The
// rewrite is surgical — only the affected <interface> element is re-rendered,
// every other byte of the document (including unknown nodes, attribute order,
// indentation and line endings) is preserved.
package libvirtxml

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/beevik/etree"
	"github.com/pmezard/go-difflib/difflib"
)

var (
	// ErrInvalidDomain means the input is not a parsable libvirt domain document.
	ErrInvalidDomain = errors.New("libvirtxml: invalid domain document")
	// ErrUnsupportedInterface means the interface cannot be converted to
	// network=default by this tool.
	ErrUnsupportedInterface = errors.New("libvirtxml: unsupported interface type")
	// ErrInterfaceIndex is returned when the requested interface does not exist.
	ErrInterfaceIndex = errors.New("libvirtxml: interface index out of range")
)

// Interface is the part of a domain <interface> element the tool cares about.
type Interface struct {
	Index       int    `json:"index"`
	Type        string `json:"type"`
	MAC         string `json:"mac"`
	Source      string `json:"source"`
	SourceKind  string `json:"source_kind"` // bridge, network, dev
	Model       string `json:"model"`
	VirtualPort string `json:"virtualport"`
}

// Domain is a parsed libvirt domain document.
type Domain struct {
	Name       string      `json:"name"`
	Title      string      `json:"title"`
	UUID       string      `json:"uuid"`
	Interfaces []Interface `json:"interfaces"`

	raw     []byte
	spans   []span
	newline string
	quote   byte
}

type span struct{ start, end int }

// Parse reads a libvirt domain document. The original bytes are retained so
// Render can return them unchanged.
func Parse(data []byte) (*Domain, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty document", ErrInvalidDomain)
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(data); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDomain, err)
	}
	root := doc.Root()
	if root == nil || root.Tag != "domain" {
		return nil, fmt.Errorf("%w: root element is not <domain>", ErrInvalidDomain)
	}

	dom := &Domain{
		raw:     append([]byte(nil), data...),
		newline: detectNewline(data),
		quote:   detectQuote(data),
	}
	if el := root.SelectElement("name"); el != nil {
		dom.Name = strings.TrimSpace(el.Text())
	}
	if el := root.SelectElement("title"); el != nil {
		dom.Title = strings.TrimSpace(el.Text())
	}
	if el := root.SelectElement("uuid"); el != nil {
		dom.UUID = strings.TrimSpace(el.Text())
	}

	elements := scanElements(data)
	var interfaceIndexes []int
	for i := range elements {
		if elements[i].name != "interface" {
			continue
		}
		if p := elements[i].parent; p >= 0 && elements[p].name == "devices" {
			interfaceIndexes = append(interfaceIndexes, i)
		}
	}
	if len(interfaceIndexes) == 0 {
		for i := range elements {
			if elements[i].name == "interface" && elements[i].parent >= 0 {
				interfaceIndexes = append(interfaceIndexes, i)
			}
		}
	}
	for n, idx := range interfaceIndexes {
		el := elements[idx]
		iface, err := parseInterface(data[el.start:el.end], n)
		if err != nil {
			return nil, err
		}
		dom.Interfaces = append(dom.Interfaces, iface)
		dom.spans = append(dom.spans, span{start: el.start, end: el.end})
	}
	return dom, nil
}

// Render returns a copy of the original document bytes.
func Render(d *Domain) []byte {
	if d == nil {
		return nil
	}
	return append([]byte(nil), d.raw...)
}

// Render is the method form of the package-level Render.
func (d *Domain) Render() []byte { return Render(d) }

// Result is the outcome of a Rewrite.
type Result struct {
	XML     []byte
	Changed bool
}

// Rewrite converts interface interfaceIndex to <interface type='network'> with
// <source network='default'/>. It is a pure function: the input Domain is not
// modified. Rewriting an already-converted document returns Changed=false and
// bytes identical to the input.
func Rewrite(d *Domain, interfaceIndex int) (Result, error) {
	if d == nil {
		return Result{}, fmt.Errorf("%w: nil domain", ErrInvalidDomain)
	}
	if interfaceIndex < 0 || interfaceIndex >= len(d.Interfaces) {
		return Result{}, fmt.Errorf("%w: %d (document has %d interfaces)", ErrInterfaceIndex, interfaceIndex, len(d.Interfaces))
	}
	iface := d.Interfaces[interfaceIndex]
	switch iface.Type {
	case "bridge":
		// convertible
	case "network":
		if iface.SourceKind != "network" || iface.Source != "default" {
			return Result{}, fmt.Errorf("%w: interface %d is network=%q, only network=default is supported", ErrUnsupportedInterface, interfaceIndex, iface.Source)
		}
	default:
		return Result{}, fmt.Errorf("%w: interface %d has type %q, only bridge and network=default are supported", ErrUnsupportedInterface, interfaceIndex, iface.Type)
	}

	sp := d.spans[interfaceIndex]
	block := d.raw[sp.start:sp.end]
	indent := lineIndent(d.raw, sp.start)
	newBlock, err := rewriteBlock(block, indent, d.newline, d.quote)
	if err != nil {
		return Result{}, err
	}

	out := make([]byte, 0, len(d.raw)-len(block)+len(newBlock))
	out = append(out, d.raw[:sp.start]...)
	out = append(out, newBlock...)
	out = append(out, d.raw[sp.end:]...)

	// Never hand back a document we cannot parse again.
	if err := validateXML(out); err != nil {
		return Result{}, fmt.Errorf("%w: rewrite produced invalid XML: %v", ErrInvalidDomain, err)
	}
	return Result{XML: out, Changed: !bytes.Equal(out, d.raw)}, nil
}

// Rewrite is the method form of the package-level Rewrite.
func (d *Domain) Rewrite(interfaceIndex int) (Result, error) {
	return Rewrite(d, interfaceIndex)
}

// Diff renders a unified diff between two XML documents. It returns "" when the
// inputs are identical.
func Diff(before, after []byte, name string) string {
	if bytes.Equal(before, after) {
		return ""
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(before)),
		B:        difflib.SplitLines(string(after)),
		FromFile: "a/" + name,
		ToFile:   "b/" + name,
		Context:  3,
	})
	if err != nil {
		return ""
	}
	return diff
}

func rewriteBlock(block []byte, indent, newline string, quote byte) ([]byte, error) {
	elements := scanElements(block)
	if len(elements) == 0 || elements[0].name != "interface" {
		return nil, fmt.Errorf("%w: <interface> element not found in block", ErrInvalidDomain)
	}
	root := elements[0]
	if root.end == 0 {
		root.end = len(block)
	}
	origOpen := block[:root.openEnd]
	selfClosing := len(origOpen) >= 2 && origOpen[len(origOpen)-2] == '/'

	open := append([]byte(nil), origOpen...)
	if selfClosing {
		open = append(open[:len(open)-2], '>')
	}

	attrs := scanAttrs(origOpen)
	typeAttr := findAttr(attrs, "type")
	typeChanged := typeAttr == nil || typeAttr.value != "network"

	var children []element
	if !selfClosing {
		for _, idx := range root.children {
			children = append(children, elements[idx])
		}
	}

	macIndex := -1
	var sourceIndexes, virtualPortIndexes []int
	for i, child := range children {
		switch child.name {
		case "mac":
			if macIndex < 0 {
				macIndex = i
			}
		case "source":
			sourceIndexes = append(sourceIndexes, i)
		case "virtualport":
			virtualPortIndexes = append(virtualPortIndexes, i)
		}
	}

	// A document that is already type='network' with a single
	// <source network='default'/> and no leftover virtualport is a no-op,
	// even if the source element is not in the canonical position.
	alreadyTarget := !typeChanged && !selfClosing && len(virtualPortIndexes) == 0 &&
		len(sourceIndexes) == 1 && isDefaultNetworkSource(block, children[sourceIndexes[0]])
	if alreadyTarget {
		return block, nil
	}

	// Rewrite the interface type in place, preserving attribute order/quoting.
	if typeAttr != nil {
		open = replaceRange(open, typeAttr.valueStart, typeAttr.valueEnd, []byte("network"))
	} else {
		pos := len(open) - 1
		if pos > 0 && open[pos-1] == '/' {
			pos--
		}
		insert := []byte(" type=" + string(quote) + "network" + string(quote))
		open = append(append(append([]byte(nil), open[:pos]...), insert...), open[pos:]...)
	}

	// Work out child indentation. The first child normally sits one level
	// deeper than <interface>; fall back to two spaces.
	unit := "  "
	baseChildIndent := ""
	if len(children) > 0 {
		baseChildIndent = lineIndent(block, children[0].start)
	}
	if baseChildIndent == "" {
		baseChildIndent = indent + unit
	} else if strings.HasPrefix(baseChildIndent, indent) && len(baseChildIndent) > len(indent) {
		unit = baseChildIndent[len(indent):]
	}

	type renderedChild struct {
		raw    []byte
		indent string
	}
	var retained []renderedChild
	macRetained := -1
	for _, child := range children {
		if child.name == "source" || child.name == "virtualport" {
			continue
		}
		if macIndex >= 0 && child.start == children[macIndex].start {
			macRetained = len(retained)
		}
		childIndent := lineIndent(block, child.start)
		if childIndent == "" {
			childIndent = baseChildIndent
		}
		retained = append(retained, renderedChild{raw: block[child.start:child.end], indent: childIndent})
	}

	sourceIndent := baseChildIndent
	if macIndex >= 0 {
		if macIndent := lineIndent(block, children[macIndex].start); macIndent != "" {
			sourceIndent = macIndent
		}
	}
	source := renderedChild{
		raw:    []byte("<source network=" + string(quote) + "default" + string(quote) + "/>"),
		indent: sourceIndent,
	}
	insertAt := 0
	if macRetained >= 0 {
		insertAt = macRetained + 1
	}
	retained = append(retained, renderedChild{})
	copy(retained[insertAt+1:], retained[insertAt:])
	retained[insertAt] = source

	closing := closingTag(block, root)

	var buf bytes.Buffer
	buf.Write(open)
	if bytes.Contains(block, []byte("\n")) {
		buf.WriteString(newline)
		for _, child := range retained {
			buf.WriteString(child.indent)
			buf.Write(child.raw)
			buf.WriteString(newline)
		}
		buf.WriteString(indent)
		buf.Write(closing)
	} else {
		for _, child := range retained {
			buf.Write(child.raw)
		}
		buf.Write(closing)
	}
	return buf.Bytes(), nil
}

func isDefaultNetworkSource(block []byte, source element) bool {
	attrs := scanAttrs(block[source.start:source.openEnd])
	if len(attrs) != 1 {
		return false
	}
	return attrs[0].name == "network" && attrs[0].value == "default"
}

func closingTag(block []byte, root element) []byte {
	if root.end <= root.openEnd {
		return []byte("</interface>")
	}
	start := bytes.LastIndexByte(block[:root.end], '<')
	if start < root.openEnd {
		return []byte("</interface>")
	}
	return block[start:root.end]
}

func parseInterface(chunk []byte, index int) (Interface, error) {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(chunk); err != nil {
		return Interface{}, fmt.Errorf("%w: interface %d: %v", ErrInvalidDomain, index, err)
	}
	root := doc.Root()
	if root == nil {
		return Interface{}, fmt.Errorf("%w: interface %d is empty", ErrInvalidDomain, index)
	}
	iface := Interface{Index: index, Type: attrValue(root, "type")}
	if el := root.SelectElement("mac"); el != nil {
		iface.MAC = attrValue(el, "address")
	}
	if el := root.SelectElement("model"); el != nil {
		iface.Model = attrValue(el, "type")
	}
	if el := root.SelectElement("virtualport"); el != nil {
		iface.VirtualPort = attrValue(el, "type")
	}
	if el := root.SelectElement("source"); el != nil {
		for _, kind := range []string{"bridge", "network", "dev"} {
			if value := attrValue(el, kind); value != "" {
				iface.Source = value
				iface.SourceKind = kind
				break
			}
		}
	}
	return iface, nil
}

func attrValue(el *etree.Element, name string) string {
	return strings.TrimSpace(el.SelectAttrValue(name, ""))
}

func detectNewline(data []byte) string {
	if bytes.Contains(data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func detectQuote(data []byte) byte {
	for i := 0; i < len(data); i++ {
		if data[i] != '=' {
			continue
		}
		j := i + 1
		for j < len(data) && isXMLSpace(data[j]) {
			j++
		}
		if j < len(data) && (data[j] == '\'' || data[j] == '"') {
			return data[j]
		}
		return '\''
	}
	return '\''
}

func validateXML(data []byte) error {
	doc := etree.NewDocument()
	return doc.ReadFromBytes(data)
}
