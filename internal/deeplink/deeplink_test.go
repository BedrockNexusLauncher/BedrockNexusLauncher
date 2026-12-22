package deeplink

import (
	"errors"
	"strings"
	"testing"
)

func TestParseAddModRawURL(t *testing.T) {
	req, err := Parse("bedrocknexus://addmod/https://example.com/mods/cool.dll?x=1")
	if err != nil {
		t.Fatal(err)
	}
	want := ConfirmRequest{
		Kind: KindAddMod, URL: "https://example.com/mods/cool.dll?x=1",
		Domain: "example.com", Source: SourceBedrockNexus,
	}
	if req != want {
		t.Fatalf("got %+v, want %+v", req, want)
	}
}

func TestParseAddModEncodedURL(t *testing.T) {
	req, err := Parse("bedrocknexus://addmod/https%3A%2F%2Fcdn.Example.COM%3A8443%2Fa%20b.zip")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "https://cdn.example.com:8443/a%20b.zip" || req.Domain != "cdn.example.com" {
		t.Fatalf("unexpected request %+v", req)
	}
}

func TestParseLeviInstall(t *testing.T) {
	req, err := Parse("levimc://install/levilamina_1.2")
	if err != nil {
		t.Fatal(err)
	}
	want := ConfirmRequest{Kind: KindInstall, ID: "levilamina_1.2", Source: SourceLeviMC}
	if req != want {
		t.Fatalf("got %+v, want %+v", req, want)
	}
}

func TestJiayiOnlyWhenPasted(t *testing.T) {
	link := "jiayi://addmod/https://latite.example.com/latite.dll"
	if _, err := Parse(link); !errors.Is(err, ErrPastedOnly) {
		t.Fatalf("Parse jiayi: got %v, want ErrPastedOnly", err)
	}
	req, err := ConvertPasted(link)
	if err != nil {
		t.Fatal(err)
	}
	if req.Source != SourceJiayiPasted || req.Domain != "latite.example.com" || req.Kind != KindAddMod {
		t.Fatalf("unexpected request %+v", req)
	}
	// Native formats also work when pasted.
	if _, err := ConvertPasted("levimc://install/some-mod"); err != nil {
		t.Fatalf("ConvertPasted levimc: %v", err)
	}
}

func TestParseRejects(t *testing.T) {
	cases := []struct {
		link string
		want error
	}{
		{"", ErrEmpty},
		{"   ", ErrEmpty},
		{"bedrocknexus://addmod/" + strings.Repeat("a", MaxLinkLength), ErrTooLong},
		{"bedrocknexus://addmod/https://example.com/" + strings.Repeat("a", MaxURLLength), ErrTooLong},
		{"http://example.com/mod.dll", ErrUnsupportedScheme},
		{"file:///etc/passwd", ErrUnsupportedScheme},
		{"javascript://addmod/https://example.com/x", ErrUnsupportedScheme},
		{"bedrocknexus://install/some-id", ErrUnsupportedAction},
		{"levimc://addmod/https://example.com/x.dll", ErrUnsupportedAction},
		{"bedrocknexus://addmod/http://example.com/x.dll", ErrInsecureURL},
		{"bedrocknexus://addmod/ftp://example.com/x.dll", ErrInvalidURL},
		{"bedrocknexus://addmod/https://user:pass@example.com/x.dll", ErrCredentialsInURL},
		{"bedrocknexus://addmod/https%3A%2F%2Fuser%40example.com%2Fx.dll", ErrCredentialsInURL},
		{"bedrocknexus://addmod/https://localhost/x.dll", ErrInvalidURL},
		{"bedrocknexus://addmod/https:///x.dll", ErrInvalidURL},
		{"bedrocknexus://addmod/https://exa_mple.com/x.dll", ErrInvalidURL},
		{"bedrocknexus://addmod/https://example.com/x.dll#frag", ErrInvalidURL},
		{"bedrocknexus://addmod/", ErrInvalidURL},
		{"bedrocknexus://addmod", ErrInvalidURL},
		{"bedrocknexus://addmod/https://example.com/a b.dll", ErrInvalidURL},
		{"levimc://install/", ErrInvalidID},
		{"levimc://install/..%2F..%2Fetc", ErrInvalidID},
		{"levimc://install/a/b", ErrInvalidID},
		{"levimc://install/-leading-dash", ErrInvalidID},
		{"levimc://install/" + strings.Repeat("a", MaxIDLength+1), ErrInvalidID},
		{"levimc://install/id?token=1", ErrInvalidID},
	}
	for _, tc := range cases {
		if _, err := Parse(tc.link); !errors.Is(err, tc.want) {
			t.Errorf("Parse(%q): got %v, want %v", tc.link, err, tc.want)
		}
	}
}

func TestSHA256Helpers(t *testing.T) {
	data := []byte("hello")
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := SHA256Hex(data); got != want {
		t.Fatalf("SHA256Hex = %s, want %s", got, want)
	}
	got, err := SHA256Reader(strings.NewReader("hello"))
	if err != nil || got != want {
		t.Fatalf("SHA256Reader = %s, %v", got, err)
	}
	if parsed, err := ParseSHA256(" sha256:" + strings.ToUpper(want) + " "); err != nil || parsed != want {
		t.Fatalf("ParseSHA256 = %s, %v", parsed, err)
	}
	for _, bad := range []string{"", "abc", want + "00", strings.Repeat("z", 64)} {
		if _, err := ParseSHA256(bad); !errors.Is(err, ErrInvalidSHA256) {
			t.Errorf("ParseSHA256(%q): got %v", bad, err)
		}
	}
	if !VerifySHA256(data, "sha256:"+want) {
		t.Error("VerifySHA256 should accept matching digest")
	}
	if VerifySHA256(data, SHA256Hex([]byte("other"))) || VerifySHA256(data, "not-a-hash") {
		t.Error("VerifySHA256 must fail closed")
	}
}
