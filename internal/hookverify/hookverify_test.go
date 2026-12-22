package hookverify

import "testing"

func ok(cmd string, p Policy) Result { return Verify(cmd, IssueConfirmToken(cmd), p) }

func hasCode(r Result, code string) bool {
	for _, i := range r.Issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestVerifyHappyPath(t *testing.T) {
	p := Policy{AllowedExecutables: []string{"mytool.exe"}}
	r := ok(`C:\tools\mytool.exe --mode fast "two words"`, p)
	if !r.OK {
		t.Fatalf("rejected: %+v", r.Issues)
	}
	if len(r.Parsed.Args) != 3 || r.Parsed.Args[2] != "two words" {
		t.Fatalf("args wrong: %+v", r.Parsed)
	}
}

func TestVerifyRequiresExactConfirm(t *testing.T) {
	p := Policy{AllowedExecutables: []string{"mytool"}}
	if r := Verify("mytool --x", "", p); r.OK || !hasCode(r, "confirm_required") {
		t.Fatalf("missing confirm accepted: %+v", r)
	}
	// Token issued for a different command must not verify this one.
	if r := Verify("mytool --evil", IssueConfirmToken("mytool --x"), p); r.OK || !hasCode(r, "confirm_mismatch") {
		t.Fatalf("swapped command accepted: %+v", r)
	}
}

func TestVerifyBlocksInjectionAndShells(t *testing.T) {
	p := Policy{AllowAnyExecutable: true}
	for _, cmd := range []string{
		"mytool; rm -rf x",
		"mytool && evil",
		"mytool | evil",
		"mytool $(evil)",
		"mytool `evil`",
		"mytool %PATH%",
		"mytool > out.txt",
		"cmd /c evil",
		"powershell -Command evil",
		`..\evil.exe --x`,
		"mytool \"$(evil)\"",
	} {
		if r := ok(cmd, p); r.OK {
			t.Errorf("injection accepted: %q", cmd)
		}
	}
	// Shell stays blocked even when explicitly allowlisted.
	r := ok("cmd /c x", Policy{AllowedExecutables: []string{"cmd"}})
	if r.OK || !hasCode(r, "shell_blocked") {
		t.Fatalf("allowlisted shell accepted: %+v", r)
	}
}

func TestVerifyFailClosedAllowlist(t *testing.T) {
	if r := ok("mytool --x", Policy{}); r.OK || !hasCode(r, "allowlist_empty") {
		t.Fatalf("empty allowlist not fail-closed: %+v", r)
	}
	if r := ok("other --x", Policy{AllowedExecutables: []string{"mytool"}}); r.OK || !hasCode(r, "not_allowlisted") {
		t.Fatalf("non-allowlisted accepted: %+v", r)
	}
	if r := ok("mytool \"unterminated", Policy{AllowAnyExecutable: true}); r.OK {
		t.Fatalf("unterminated quote accepted: %+v", r)
	}
}
