package libvirtxml

import "bytes"

// element is one XML element located in the raw document. Offsets are byte
// offsets into the buffer that was scanned, so callers can perform surgical
// text edits without re-serialising the whole document.
type element struct {
	name     string
	start    int // first byte of '<'
	end      int // one past the final '>'
	openEnd  int // one past the '>' of the opening tag
	parent   int // index into the scan result, -1 for the root
	children []int
}

// scanElements returns every element in document order. It understands
// comments, processing instructions, CDATA sections and DOCTYPE declarations,
// and tracks each element's byte range, including descendants (end).
func scanElements(raw []byte) []element {
	var out []element
	var stack []int
	for i := 0; i < len(raw); {
		if raw[i] != '<' {
			i++
			continue
		}
		rest := raw[i:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			if j := bytes.Index(rest[4:], []byte("-->")); j >= 0 {
				i += 4 + j + 3
				continue
			}
			return out
		case bytes.HasPrefix(rest, []byte("<![CDATA[")):
			if j := bytes.Index(rest[9:], []byte("]]>")); j >= 0 {
				i += 9 + j + 3
				continue
			}
			return out
		case bytes.HasPrefix(rest, []byte("<?")):
			if j := bytes.Index(rest[2:], []byte("?>")); j >= 0 {
				i += 2 + j + 2
				continue
			}
			return out
		case bytes.HasPrefix(rest, []byte("<!")):
			j := bytes.IndexByte(rest, '>')
			if j < 0 {
				return out
			}
			i += j + 1
			continue
		}

		j := i + 1
		closing := false
		if j < len(raw) && raw[j] == '/' {
			closing = true
			j++
		}
		nameStart := j
		for j < len(raw) && !isXMLSpace(raw[j]) && raw[j] != '>' && raw[j] != '/' {
			j++
		}
		name := string(raw[nameStart:j])
		if name == "" {
			i++
			continue
		}
		tagEnd := findTagEnd(raw, j)
		if tagEnd < 0 {
			return out
		}
		if closing {
			if len(stack) > 0 {
				idx := stack[len(stack)-1]
				out[idx].end = tagEnd + 1
				stack = stack[:len(stack)-1]
			}
			i = tagEnd + 1
			continue
		}

		selfClosing := raw[tagEnd-1] == '/'
		el := element{name: name, start: i, openEnd: tagEnd + 1, parent: -1}
		if len(stack) > 0 {
			el.parent = stack[len(stack)-1]
			out[el.parent].children = append(out[el.parent].children, len(out))
		}
		out = append(out, el)
		if selfClosing {
			out[len(out)-1].end = tagEnd + 1
		} else {
			stack = append(stack, len(out)-1)
		}
		i = tagEnd + 1
	}
	for _, idx := range stack {
		if out[idx].end == 0 {
			out[idx].end = len(raw)
		}
	}
	return out
}

func findTagEnd(raw []byte, from int) int {
	var quote byte
	for i := from; i < len(raw); i++ {
		c := raw[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '>':
			return i
		}
	}
	return -1
}

func isXMLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// attr is one attribute inside an opening tag. valueStart/valueEnd index the
// tag slice the attribute was scanned from (i.e. the value bytes only).
type attr struct {
	name       string
	value      string
	valueStart int
	valueEnd   int
}

// scanAttrs parses the attributes of a single opening tag (starting at '<').
func scanAttrs(tag []byte) []attr {
	var attrs []attr
	i := 1
	// Skip the element name.
	for i < len(tag) && !isXMLSpace(tag[i]) && tag[i] != '>' && tag[i] != '/' {
		i++
	}
	for i < len(tag) {
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] == '>' || tag[i] == '/' {
			break
		}
		nameStart := i
		for i < len(tag) && tag[i] != '=' && !isXMLSpace(tag[i]) && tag[i] != '>' && tag[i] != '/' {
			i++
		}
		name := string(tag[nameStart:i])
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] != '=' {
			continue
		}
		i++
		for i < len(tag) && isXMLSpace(tag[i]) {
			i++
		}
		if i >= len(tag) {
			break
		}
		q := tag[i]
		if q != '\'' && q != '"' {
			valueStart := i
			for i < len(tag) && !isXMLSpace(tag[i]) && tag[i] != '>' {
				i++
			}
			attrs = append(attrs, attr{name: name, value: string(tag[valueStart:i]), valueStart: valueStart, valueEnd: i})
			continue
		}
		i++
		valueStart := i
		for i < len(tag) && tag[i] != q {
			i++
		}
		attrs = append(attrs, attr{name: name, value: string(tag[valueStart:i]), valueStart: valueStart, valueEnd: i})
		if i < len(tag) {
			i++
		}
	}
	return attrs
}

func findAttr(attrs []attr, name string) *attr {
	for i := range attrs {
		if attrs[i].name == name {
			return &attrs[i]
		}
	}
	return nil
}

func replaceRange(b []byte, start, end int, repl []byte) []byte {
	out := make([]byte, 0, len(b)-(end-start)+len(repl))
	out = append(out, b[:start]...)
	out = append(out, repl...)
	out = append(out, b[end:]...)
	return out
}

// lineIndent returns the leading whitespace of the line pos is on, or "" when
// the text before pos is not pure whitespace.
func lineIndent(data []byte, pos int) string {
	start := bytes.LastIndexByte(data[:pos], '\n') + 1
	indent := data[start:pos]
	for _, b := range indent {
		if b != ' ' && b != '\t' {
			return ""
		}
	}
	return string(indent)
}
