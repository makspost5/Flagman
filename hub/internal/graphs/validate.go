package graphs

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// fieldsJSON is the snapshot allow-list. It is a copy of docs/hub/fixtures/snapshot-fields.json
// (a Go module cannot embed files outside its directory); a test keeps the two equal.
//
//go:embed snapshot-fields.json
var fieldsJSON []byte

// node is one rule of the allow-list (docs/hub/fixtures/README.md, "Rules").
type node struct {
	Type      string           `json:"type"`
	Ref       string           `json:"$ref"`
	Fields    map[string]*node `json:"fields"`
	Required  []string         `json:"required"`
	Of        *node            `json:"of"`
	Min       *int64           `json:"min"`
	Max       *int64           `json:"max"`
	Unique    bool             `json:"unique"`
	UniqueKey string           `json:"unique_key"`
	Enum      []any            `json:"enum"`
	URL       bool             `json:"url"`
	Format    string           `json:"format"`
	RefList   string           `json:"ref"`
	Stage     string           `json:"stage"`
	Cut       bool             `json:"cut"`
	order     []string         // field names in the file's order
}

type allowList struct {
	Snapshot    *node            `json:"snapshot"`
	Definitions map[string]*node `json:"definitions"`
}

var fields = mustAllowList()

func mustAllowList() allowList {
	var a allowList
	if err := json.Unmarshal(fieldsJSON, &a); err != nil {
		panic("snapshot-fields.json: " + err.Error())
	}
	// Problems are reported in a fixed order: keep each object's fields in file order.
	var raw struct {
		Snapshot    json.RawMessage            `json:"snapshot"`
		Definitions map[string]json.RawMessage `json:"definitions"`
	}
	if err := json.Unmarshal(fieldsJSON, &raw); err != nil {
		panic(err)
	}
	setOrder(a.Snapshot, raw.Snapshot)
	for k, n := range a.Definitions {
		setOrder(n, raw.Definitions[k])
	}
	return a
}

// setOrder records the order of the keys of "fields" as they appear in the file.
func setOrder(n *node, raw json.RawMessage) {
	if n == nil {
		return
	}
	var r struct {
		Fields json.RawMessage `json:"fields"`
		Of     json.RawMessage `json:"of"`
	}
	_ = json.Unmarshal(raw, &r)
	if len(r.Fields) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(r.Fields)))
		_, _ = dec.Token() // {
		subs := map[string]json.RawMessage{}
		_ = json.Unmarshal(r.Fields, &subs)
		for dec.More() {
			t, _ := dec.Token()
			key := t.(string)
			var skip json.RawMessage
			_ = dec.Decode(&skip)
			n.order = append(n.order, key)
			setOrder(n.Fields[key], subs[key])
		}
	}
	if n.Of != nil {
		setOrder(n.Of, r.Of)
	}
}

func (n *node) resolve() *node {
	if n.Ref != "" {
		return fields.Definitions[n.Ref]
	}
	return n
}

// Problem is the first thing wrong with a request: an error code of the protocol, the
// field's path and, for limits, the limit.
type Problem struct {
	Code  string
	Field string
	Max   int64 // too_long and too_many
}

func (p *Problem) Error() string { return p.Code + " " + p.Field }

// control are the characters strings must not contain (protocol "Conventions").
func control(r rune) bool {
	return r <= 0x08 || (r >= 0x0b && r <= 0x1f) || (r >= 0x7f && r <= 0x9f) ||
		(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func hasControl(s string) bool { return strings.IndexFunc(s, control) >= 0 }

// urlForm is the URL grammar of docs/hub/fixtures/README.md: http or https, an ASCII host
// name or a bracketed IPv6 address, an optional numeric port, then a path, query or fragment
// without ASCII white space and with every % followed by two hex digits.
// The scheme is spelled out in ASCII: (?i) would fold with Unicode rules and take U+017F (long s) for "s".
var urlForm = regexp.MustCompile(`^[Hh][Tt][Tt][Pp][Ss]?://` +
	`(?:[A-Za-z0-9][A-Za-z0-9.-]*|\[([0-9A-Fa-f:.]+)\])` +
	`(?::[0-9]{1,5})?` +
	`(?:[/?#](?:[^\t\n\v\f\r %]|%[0-9A-Fa-f]{2})*)?$`)

func isURL(s string) bool {
	m := urlForm.FindStringSubmatch(s)
	if m == nil || hasControl(s) {
		return false
	}
	if m[1] != "" {
		a, err := netip.ParseAddr(m[1])
		if err != nil || !a.Is6() || a.Zone() != "" {
			return false
		}
	}
	return true
}

// decode parses a JSON value keeping numbers as written, so that 1.0 is not taken for 1.
func decode(raw []byte) (any, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// asInt reports a JSON number without a fraction or exponent that fits in 64 bits.
func asInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE") {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	return i, err == nil
}

// validateSnapshot checks a snapshot against the allow-list. prefix is the path of the
// snapshot in the request ("snapshot"). It returns the first problem, or nil.
func validateSnapshot(snap any, prefix string) *Problem {
	obj, ok := snap.(map[string]any)
	if !ok {
		return &Problem{Code: "invalid", Field: prefix}
	}
	var stages []any
	if s, ok := obj["stages"].([]any); ok {
		stages = s
	}
	ids := map[string]map[string]bool{}
	for _, key := range []string{"items", "groups", "sessions"} {
		list, ok := obj[key].([]any)
		if !ok {
			continue
		}
		ids[key] = map[string]bool{}
		for _, r := range list {
			if m, ok := r.(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					ids[key][id] = true
				}
			}
		}
	}
	v := validator{stages: len(stages), ids: ids}
	v.check(fields.Snapshot, snap, prefix)
	return v.problem
}

type validator struct {
	stages  int
	ids     map[string]map[string]bool
	problem *Problem
}

func (v *validator) fail(code, path string, max int64) {
	if v.problem == nil {
		v.problem = &Problem{Code: code, Field: path, Max: max}
	}
}

func (v *validator) check(n *node, value any, path string) {
	if v.problem != nil {
		return
	}
	n = n.resolve()
	switch n.Type {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			v.fail("invalid", path, 0)
			return
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, ok := n.Fields[k]; !ok {
				v.fail("unknown_field", path+"."+k, 0)
				return
			}
		}
		for _, k := range n.Required {
			if obj[k] == nil {
				v.fail("invalid", path+"."+k, 0)
				return
			}
		}
		for _, k := range n.order {
			if obj[k] != nil {
				v.check(n.Fields[k], obj[k], path+"."+k)
			}
		}
	case "list":
		list, ok := value.([]any)
		if !ok {
			v.fail("invalid", path, 0)
			return
		}
		if n.Max != nil && int64(len(list)) > *n.Max {
			v.fail("too_many", path, *n.Max)
			return
		}
		if n.Min != nil && int64(len(list)) < *n.Min {
			v.fail("invalid", path, 0)
			return
		}
		seen := map[string]bool{}
		for i, e := range list {
			at := fmt.Sprintf("%s[%d]", path, i)
			v.check(n.Of, e, at)
			if v.problem != nil {
				return
			}
			var mark string
			var has bool
			switch {
			case n.UniqueKey != "":
				if m, ok := e.(map[string]any); ok {
					mark, has = markOf(m[n.UniqueKey])
				}
				at += "." + n.UniqueKey
			case n.Unique:
				mark, has = markOf(e)
			}
			if has {
				if seen[mark] {
					v.fail("invalid", at, 0)
					return
				}
				seen[mark] = true
			}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			v.fail("invalid", path, 0)
			return
		}
		length := int64(utf8.RuneCountInString(s))
		switch {
		case hasControl(s):
			v.fail("invalid", path, 0)
		case n.Enum != nil && !inEnum(n.Enum, s):
			v.fail("invalid", path, 0)
		case n.Max != nil && length > *n.Max:
			v.fail("too_long", path, *n.Max)
		case n.Min != nil && length < *n.Min:
			v.fail("invalid", path, 0)
		case n.URL && !isURL(s):
			v.fail("invalid", path, 0)
		case n.Format == "graph-id" && !ValidID(s):
			v.fail("invalid", path, 0)
		case n.RefList != "" && !v.ids[n.RefList][s]:
			v.fail("invalid", path, 0)
		}
	case "int":
		i, ok := asInt(value)
		if !ok {
			v.fail("invalid", path, 0)
			return
		}
		low, high := n.Min, n.Max
		if n.Stage != "" {
			l, h := int64(0), int64(v.stages-1)
			if n.Stage == "item" {
				l = -1
			}
			low, high = &l, &h
		}
		if (n.Enum != nil && !inEnum(n.Enum, i)) || (low != nil && i < *low) || (high != nil && i > *high) {
			v.fail("invalid", path, 0)
		}
	default:
		panic("snapshot-fields.json: unknown type " + n.Type)
	}
}

// markOf is the value a unique rule compares: strings and integers, kept apart by type.
func markOf(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return "s" + x, true
	case json.Number:
		if i, ok := asInt(x); ok {
			return "i" + strconv.FormatInt(i, 10), true
		}
	}
	return "", false
}

func inEnum(enum []any, v any) bool {
	for _, e := range enum {
		switch x := v.(type) {
		case string:
			if s, ok := e.(string); ok && s == x {
				return true
			}
		case int64:
			if f, ok := e.(float64); ok && f == float64(x) {
				return true
			}
		}
	}
	return false
}

// canonical is the stored form of a snapshot: null fields dropped, object keys sorted,
// integers in plain form, compact, non-ASCII characters as they are. Two snapshots are equal
// by content (protocol "GET snapshot") when their canonical forms are equal.
func canonical(v any) []byte {
	var b strings.Builder
	writeCanonical(&b, v)
	return []byte(b.String())
}

func writeCanonical(b *strings.Builder, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k, val := range x {
			if val != nil {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k)
			b.WriteByte(':')
			writeCanonical(b, x[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonical(b, e)
		}
		b.WriteByte(']')
	case string:
		writeString(b, x)
	case json.Number:
		if i, ok := asInt(x); ok {
			b.WriteString(strconv.FormatInt(i, 10))
		} else {
			b.WriteString(string(x))
		}
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case nil:
		b.WriteString("null")
	}
}

// writeString writes a JSON string escaping only what JSON requires.
func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}
