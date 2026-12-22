// Package configschema is the backend logic for a JSON-Schema-driven mod
// config editor: JSONC parsing (comments + trailing commas, positions
// preserved), validation against a practical JSON Schema subset, and field
// descriptors a UI can turn into a form. It is deliberately dependency-free
// and does no file I/O; callers own reading/writing the config file so the
// original comments/formatting on disk are never silently rewritten here.
package configschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// StripComments removes // and /* */ comments and trailing commas from
// JSONC source. Removed bytes are replaced with spaces (newlines kept), so
// byte offsets and line/column numbers in later JSON errors still point at
// the original source. Comment markers inside strings are preserved.
func StripComments(src []byte) ([]byte, error) {
	out := make([]byte, len(src))
	copy(out, src)
	inString := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			if c == '\\' {
				i++ // skip escaped byte
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				out[i] = ' '
				i++
			}
			i-- // let the loop see the newline
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			start := i
			out[i], out[i+1] = ' ', ' '
			i += 2
			closed := false
			for ; i < len(src); i++ {
				if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					out[i], out[i+1] = ' ', ' '
					i++
					closed = true
					break
				}
				if src[i] != '\n' {
					out[i] = ' '
				}
			}
			if !closed {
				return nil, fmt.Errorf("configschema: unterminated block comment at offset %d", start)
			}
		}
	}
	if inString {
		return nil, fmt.Errorf("configschema: unterminated string")
	}
	stripTrailingCommas(out)
	return out, nil
}

// stripTrailingCommas blanks a comma whose next non-space byte is } or ].
func stripTrailingCommas(b []byte) {
	inString := false
	for i := 0; i < len(b); i++ {
		switch {
		case inString:
			if b[i] == '\\' {
				i++
			} else if b[i] == '"' {
				inString = false
			}
		case b[i] == '"':
			inString = true
		case b[i] == ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\r' || b[j] == '\n') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				b[i] = ' '
			}
		}
	}
}

// ParseJSONC parses JSONC into generic values (map[string]any, []any,
// string, bool, nil, json.Number).
func ParseJSONC(src []byte) (any, error) {
	clean, err := StripComments(src)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("configschema: parse: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("configschema: parse: trailing data after top-level value")
	}
	return v, nil
}

// Schema is the supported JSON Schema subset. Unknown keywords are ignored
// (never treated as errors) so real-world mod schemas degrade gracefully.
type Schema struct {
	Title       string             `json:"title,omitempty"`
	Description string             `json:"description,omitempty"`
	Types       []string           `json:"-"` // from "type": string or []string
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Items       *Schema            `json:"items,omitempty"`
	Enum        []any              `json:"enum,omitempty"`
	Default     any                `json:"default,omitempty"`
	Format      string             `json:"format,omitempty"`
	Pattern     string             `json:"pattern,omitempty"`
	Minimum     *float64           `json:"minimum,omitempty"`
	Maximum     *float64           `json:"maximum,omitempty"`
	MinLength   *int               `json:"minLength,omitempty"`
	MaxLength   *int               `json:"maxLength,omitempty"`
	// AdditionalProperties=false rejects keys not listed in Properties.
	AdditionalProperties *bool `json:"additionalProperties,omitempty"`
}

func (s *Schema) UnmarshalJSON(data []byte) error {
	type alias Schema
	aux := &struct {
		*alias
		Type json.RawMessage `json:"type"`
	}{alias: (*alias)(s)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if len(aux.Type) > 0 {
		var one string
		if err := json.Unmarshal(aux.Type, &one); err == nil {
			s.Types = []string{one}
		} else if err := json.Unmarshal(aux.Type, &s.Types); err != nil {
			return fmt.Errorf("configschema: schema \"type\" must be a string or string array")
		}
	}
	return nil
}

// ParseSchema parses a (JSONC) JSON Schema document.
func ParseSchema(src []byte) (*Schema, error) {
	clean, err := StripComments(src)
	if err != nil {
		return nil, err
	}
	var s Schema
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.UseNumber()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("configschema: schema: %w", err)
	}
	return &s, nil
}

// Issue is one validation problem. Path is dotted ("video.fov", "items[2]"),
// empty for the root value. Code is stable for UI/i18n mapping.
type Issue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number, float64, float32, int, int64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func matchesType(want string, v any) bool {
	if want == "integer" {
		f, ok := asFloat(v)
		return ok && f == math.Trunc(f) && !math.IsInf(f, 0)
	}
	return typeName(v) == want
}

func equalValue(a, b any) bool {
	if af, ok := asFloat(a); ok {
		bf, ok2 := asFloat(b)
		return ok2 && af == bf
	}
	return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
}

// Validate checks value against schema and returns all issues (empty = valid).
func Validate(s *Schema, value any) []Issue {
	if s == nil {
		return nil
	}
	var issues []Issue
	validate(s, value, "", &issues)
	return issues
}

// ValidateJSONC parses src as JSONC and validates it.
func ValidateJSONC(s *Schema, src []byte) (any, []Issue, error) {
	v, err := ParseJSONC(src)
	if err != nil {
		return nil, nil, err
	}
	return v, Validate(s, v), nil
}

func validate(s *Schema, v any, path string, out *[]Issue) {
	add := func(code, msg string) {
		*out = append(*out, Issue{Path: path, Code: code, Message: msg})
	}
	if len(s.Types) > 0 {
		ok := false
		for _, t := range s.Types {
			if matchesType(t, v) {
				ok = true
				break
			}
		}
		if !ok {
			add("type", fmt.Sprintf("expected %s, got %s", strings.Join(s.Types, " or "), typeName(v)))
			return // deeper checks would only add noise
		}
	}
	if len(s.Enum) > 0 {
		ok := false
		for _, e := range s.Enum {
			if equalValue(e, v) {
				ok = true
				break
			}
		}
		if !ok {
			add("enum", fmt.Sprintf("value %v is not one of the allowed values", v))
		}
	}
	switch val := v.(type) {
	case map[string]any:
		for _, req := range s.Required {
			if _, present := val[req]; !present {
				p := joinPath(path, req)
				*out = append(*out, Issue{Path: p, Code: "required", Message: "required property is missing"})
			}
		}
		keys := sortedKeys(val)
		for _, k := range keys {
			sub, known := s.Properties[k]
			if !known {
				if s.AdditionalProperties != nil && !*s.AdditionalProperties {
					*out = append(*out, Issue{Path: joinPath(path, k), Code: "additionalProperties", Message: "unknown property"})
				}
				continue
			}
			validate(sub, val[k], joinPath(path, k), out)
		}
	case []any:
		if s.Items != nil {
			for i, item := range val {
				validate(s.Items, item, fmt.Sprintf("%s[%d]", path, i), out)
			}
		}
	case string:
		n := utf8.RuneCountInString(val)
		if s.MinLength != nil && n < *s.MinLength {
			add("minLength", fmt.Sprintf("must be at least %d characters", *s.MinLength))
		}
		if s.MaxLength != nil && n > *s.MaxLength {
			add("maxLength", fmt.Sprintf("must be at most %d characters", *s.MaxLength))
		}
		if s.Pattern != "" {
			re, err := regexp.Compile(s.Pattern)
			if err != nil {
				add("pattern", "schema pattern is invalid: "+err.Error())
			} else if !re.MatchString(val) {
				add("pattern", "does not match the required pattern")
			}
		}
	default:
		if f, ok := asFloat(v); ok {
			if s.Minimum != nil && f < *s.Minimum {
				add("minimum", fmt.Sprintf("must be >= %v", *s.Minimum))
			}
			if s.Maximum != nil && f > *s.Maximum {
				add("maximum", fmt.Sprintf("must be <= %v", *s.Maximum))
			}
		}
	}
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FieldDescriptor describes one editable field for form generation.
type FieldDescriptor struct {
	Path        string   `json:"path"`
	Key         string   `json:"key"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Default     any      `json:"default,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Format      string   `json:"format,omitempty"`
	// Widget is a UI hint: group|select|switch|slider|number|text|color|list.
	Widget string `json:"widget"`
}

// Descriptors flattens schema properties (nested objects included, parent
// emitted as a "group" first) in deterministic key order. Property order
// from the source document is not retained by encoding/json maps; callers
// needing author order should sort by a schema "propertyOrder" extension
// in a follow-up.
func Descriptors(s *Schema) []FieldDescriptor {
	if s == nil {
		return nil
	}
	var out []FieldDescriptor
	describe(s, "", &out)
	return out
}

func describe(s *Schema, path string, out *[]FieldDescriptor) {
	required := map[string]bool{}
	for _, r := range s.Required {
		required[r] = true
	}
	for _, key := range sortedKeys(s.Properties) {
		sub := s.Properties[key]
		p := joinPath(path, key)
		typ := ""
		if len(sub.Types) > 0 {
			typ = sub.Types[0]
		}
		*out = append(*out, FieldDescriptor{
			Path: p, Key: key, Title: sub.Title, Description: sub.Description,
			Type: typ, Required: required[key], Enum: sub.Enum,
			Default: sub.Default, Minimum: sub.Minimum, Maximum: sub.Maximum,
			Format: sub.Format, Widget: widgetFor(sub, typ),
		})
		if len(sub.Properties) > 0 {
			describe(sub, p, out)
		}
	}
}

func widgetFor(s *Schema, typ string) string {
	switch {
	case len(s.Properties) > 0 || typ == "object":
		return "group"
	case len(s.Enum) > 0:
		return "select"
	case typ == "boolean":
		return "switch"
	case (typ == "number" || typ == "integer") && s.Minimum != nil && s.Maximum != nil:
		return "slider"
	case typ == "number" || typ == "integer":
		return "number"
	case typ == "array":
		return "list"
	case s.Format == "color":
		return "color"
	default:
		return "text"
	}
}
