package configschema

import "testing"

const testSchema = `{
  // mod config schema
  "type": "object",
  "required": ["enabled", "fov"],
  "additionalProperties": false,
  "properties": {
    "enabled": {"type": "boolean", "default": true, "title": "Enabled"},
    "fov": {"type": "number", "minimum": 30, "maximum": 120, "default": 70},
    "mode": {"type": "string", "enum": ["fast", "pretty"]},
    "name": {"type": "string", "minLength": 1, "maxLength": 4, "pattern": "^[a-z]+$"},
    "count": {"type": "integer"},
    "video": {"type": "object", "properties": {
      "vsync": {"type": "boolean"}
    }},
    "tags": {"type": "array", "items": {"type": "string"}},
  }
}`

func TestParseJSONCKeepsStringsAndPositions(t *testing.T) {
	src := []byte("{\n  // comment\n  \"url\": \"https://x//y\", /* block\nline */ \"a\": 1,\n}")
	clean, err := StripComments(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(clean) != len(src) {
		t.Fatalf("length changed: %d != %d", len(clean), len(src))
	}
	v, err := ParseJSONC(src)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	if m["url"] != "https://x//y" {
		t.Fatalf("string mangled: %v", m["url"])
	}
	if _, err := StripComments([]byte("{ /* open")); err == nil {
		t.Fatal("unterminated block comment accepted")
	}
}

func TestValidate(t *testing.T) {
	s, err := ParseSchema([]byte(testSchema))
	if err != nil {
		t.Fatal(err)
	}
	_, issues, err := ValidateJSONC(s, []byte(`{"enabled": true, "fov": 70, "mode": "fast", "name": "abc", "count": 2, "video": {"vsync": false}, "tags": ["a"]}`))
	if err != nil || len(issues) != 0 {
		t.Fatalf("valid config rejected: err=%v issues=%v", err, issues)
	}
	_, issues, _ = ValidateJSONC(s, []byte(`{"fov": 200, "mode": "slow", "name": "ABCDE", "count": 1.5, "video": {"vsync": "yes"}, "tags": [1], "zzz": 1}`))
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Path+"/"+i.Code] = true
	}
	for _, want := range []string{
		"enabled/required", "fov/maximum", "mode/enum", "name/maxLength",
		"name/pattern", "count/type", "video.vsync/type", "tags[0]/type",
		"zzz/additionalProperties",
	} {
		if !codes[want] {
			t.Errorf("missing issue %s in %v", want, issues)
		}
	}
}

func TestDescriptors(t *testing.T) {
	s, err := ParseSchema([]byte(testSchema))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FieldDescriptor{}
	for _, d := range Descriptors(s) {
		byPath[d.Path] = d
	}
	if byPath["fov"].Widget != "slider" || !byPath["fov"].Required {
		t.Errorf("fov descriptor wrong: %+v", byPath["fov"])
	}
	if byPath["mode"].Widget != "select" || byPath["enabled"].Widget != "switch" {
		t.Errorf("widget inference wrong: %+v %+v", byPath["mode"], byPath["enabled"])
	}
	if byPath["video"].Widget != "group" || byPath["video.vsync"].Type != "boolean" {
		t.Errorf("nested descriptors wrong: %+v", byPath)
	}
}
