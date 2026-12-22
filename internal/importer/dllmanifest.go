package importer

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

// DLLManifestForm is the manifest a raw DLL needs before it can be
// installed as a native mod. It matches the on-disk manifest.json shape
// used by the existing mod system (types.ModManifestJson): name, entry,
// version, type and optional author. When a user imports a bare .dll, the
// UI shows this form pre-filled by DefaultDLLManifest and validates the
// result with Validate before anything is written.
type DLLManifestForm struct {
	Name    string `json:"name"`
	Entry   string `json:"entry"`
	Version string `json:"version"`
	Type    string `json:"type"`
	Author  string `json:"author,omitempty"`
}

// Mod types accepted for a native DLL mod. "preload-native" is the
// launcher's own type; "native" is the LeviLamina-style type already
// present in existing installs.
const (
	ModTypePreloadNative = "preload-native"
	ModTypeNative        = "native"
)

// DefaultModType is used when the form leaves Type empty.
const DefaultModType = ModTypePreloadNative

const (
	maxModNameLength    = 128
	maxModAuthorLength  = 128
	maxModVersionLength = 64
)

// FieldError is one invalid field of a DLLManifestForm, so the UI can mark
// every bad field at once instead of failing one at a time.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidationError aggregates every FieldError found in a form.
type ValidationError struct {
	Fields []FieldError `json:"fields"`
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return "importer: invalid DLL manifest: " + strings.Join(parts, "; ")
}

// ErrInvalidDLLManifest matches any *ValidationError via errors.Is.
var ErrInvalidDLLManifest = errors.New("importer: invalid DLL manifest")

func (e *ValidationError) Is(target error) bool { return target == ErrInvalidDLLManifest }

// DefaultDLLManifest pre-fills the form for a raw DLL file: name from the
// file name, entry the file name itself, version 0.0.0, preload-native.
func DefaultDLLManifest(dllFileName string) DLLManifestForm {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(dllFileName), "\\", "/"))
	name := strings.TrimSuffix(base, path.Ext(base))
	return DLLManifestForm{
		Name:    name,
		Entry:   base,
		Version: "0.0.0",
		Type:    DefaultModType,
	}
}

// Normalized returns a copy with whitespace trimmed and an empty Type
// replaced by the default, ready to be written as manifest.json.
func (f DLLManifestForm) Normalized() DLLManifestForm {
	f.Name = strings.TrimSpace(f.Name)
	f.Entry = strings.TrimSpace(f.Entry)
	f.Version = strings.TrimSpace(f.Version)
	f.Author = strings.TrimSpace(f.Author)
	f.Type = strings.ToLower(strings.TrimSpace(f.Type))
	if f.Type == "" {
		f.Type = DefaultModType
	}
	return f
}

// Validate checks the form. When dllFileName is non-empty, Entry must name
// exactly that file (case-insensitively), so the manifest cannot point at
// a different binary than the one the user imported. All problems are
// reported together as a *ValidationError.
func (f DLLManifestForm) Validate(dllFileName string) error {
	f = f.Normalized()
	var fields []FieldError
	add := func(field, msg string) {
		fields = append(fields, FieldError{Field: field, Message: msg})
	}

	switch {
	case f.Name == "":
		add("name", "name is required")
	case len(f.Name) > maxModNameLength:
		add("name", fmt.Sprintf("name is longer than %d characters", maxModNameLength))
	case strings.ContainsAny(f.Name, `/\`) || hasControl(f.Name):
		add("name", "name must not contain path separators or control characters")
	case f.Name == "." || f.Name == "..":
		add("name", "name must not be . or ..")
	}

	switch {
	case f.Entry == "":
		add("entry", "entry is required")
	case strings.ContainsAny(f.Entry, `/\`) || hasControl(f.Entry):
		add("entry", "entry must be a bare file name, not a path")
	case !strings.HasSuffix(strings.ToLower(f.Entry), ".dll"):
		add("entry", "entry must be a .dll file")
	case dllFileName != "" && !strings.EqualFold(f.Entry, path.Base(strings.ReplaceAll(dllFileName, "\\", "/"))):
		add("entry", "entry must match the imported DLL file name")
	}

	switch {
	case f.Version == "":
		add("version", "version is required")
	case len(f.Version) > maxModVersionLength || !validModVersion(f.Version):
		add("version", "version must look like 1.2.3")
	}

	if f.Type != ModTypePreloadNative && f.Type != ModTypeNative {
		add("type", "type must be "+ModTypePreloadNative+" or "+ModTypeNative)
	}

	if len(f.Author) > maxModAuthorLength || hasControl(f.Author) {
		add("author", fmt.Sprintf("author must be at most %d characters without control characters", maxModAuthorLength))
	}

	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// validModVersion accepts dotted numeric versions ("1", "1.2", "1.2.3")
// with an optional leading v and an optional -prerelease/+build suffix.
func validModVersion(v string) bool {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		suffix := v[i+1:]
		if suffix == "" {
			return false
		}
		for _, r := range suffix {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
				return false
			}
		}
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// parseDLLManifest recognizes a native-mod manifest.json: it carries an
// entry (the DLL file name) and a name or type, and no pack header/modules.
func parseDLLManifest(data []byte) (*DLLManifestForm, bool) {
	var form DLLManifestForm
	if err := json.Unmarshal(stripJSONComments(data), &form); err != nil {
		return nil, false
	}
	if strings.TrimSpace(form.Entry) == "" {
		return nil, false
	}
	normalized := form.Normalized()
	return &normalized, true
}
