// Package hookverify gates user/mod-supplied hook commands (pre/post-launch
// style) behind explicit confirmation and injection checks, LeviLauncher
// "confirm hook command before execution" style.
//
// Model: the UI shows the exact command and calls IssueConfirmToken; only
// when the user explicitly confirms does it pass that token back to Verify.
// The token is bound to the exact command text, so a command swapped after
// confirmation does not verify. Verify never executes anything; the caller
// must run Parsed.Executable/Args directly (no shell) only when OK.
package hookverify

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"path"
	"strings"
)

// Policy controls Verify. Fail-closed: with no AllowedExecutables and
// AllowAnyExecutable=false, every command is rejected.
type Policy struct {
	// AllowedExecutables are executable base names, case-insensitive,
	// with or without a ".exe" suffix (e.g. "mytool", "helper.exe").
	AllowedExecutables []string
	AllowAnyExecutable bool
	// MaxArgs caps argument count (0 = default 64).
	MaxArgs int
}

// Issue is one verification problem; Code is stable for UI/i18n mapping.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Parsed is the tokenized command (quotes resolved, no shell involved).
type Parsed struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// Result is the verdict. OK is true only with zero issues.
type Result struct {
	OK     bool    `json:"ok"`
	Parsed Parsed  `json:"parsed"`
	Issues []Issue `json:"issues,omitempty"`
}

// shellExecutables are always blocked, even if allowlisted: a hook that
// needs a shell is exactly the injection surface this package removes.
var shellExecutables = map[string]bool{
	"cmd": true, "powershell": true, "pwsh": true, "bash": true, "sh": true,
	"zsh": true, "fish": true, "wscript": true, "cscript": true,
	"mshta": true, "rundll32": true, "regsvr32": true, "conhost": true,
}

// IssueConfirmToken returns the token the UI must hand back after the user
// explicitly confirms this exact command. It is not a secret; its job is to
// prove the confirmed text is the text being run.
func IssueConfirmToken(command string) string {
	sum := sha256.Sum256([]byte("bedrock-nexus-hook-confirm\x00" + command))
	return hex.EncodeToString(sum[:16])
}

// Verify checks command + confirmToken against policy.
func Verify(command, confirmToken string, policy Policy) Result {
	var issues []Issue
	add := func(code, msg string) { issues = append(issues, Issue{code, msg}) }

	if strings.TrimSpace(command) == "" {
		add("empty", "hook command is empty")
		return Result{Issues: issues}
	}
	if strings.ContainsAny(command, "\r\n\x00") {
		add("newline", "hook command must be a single line")
	}
	expected := IssueConfirmToken(command)
	if confirmToken == "" {
		add("confirm_required", "hook command requires explicit user confirmation")
	} else if subtle.ConstantTimeCompare([]byte(confirmToken), []byte(expected)) != 1 {
		add("confirm_mismatch", "confirmation does not match this exact command")
	}

	tokens, tokIssues := tokenize(command)
	issues = append(issues, tokIssues...)
	if len(tokens) == 0 {
		return Result{Issues: issues}
	}
	parsed := Parsed{Executable: tokens[0], Args: tokens[1:]}

	base := executableBase(parsed.Executable)
	if base == "" {
		add("executable", "hook executable is missing")
	}
	if shellExecutables[base] {
		add("shell_blocked", "shell/interpreter executables are not allowed as hooks")
	}
	if hasTraversal(parsed.Executable) {
		add("path_traversal", "hook executable path must not contain '..'")
	}
	if !policy.AllowAnyExecutable {
		if len(policy.AllowedExecutables) == 0 {
			add("allowlist_empty", "no hook executables are allowlisted")
		} else if !allowlisted(base, policy.AllowedExecutables) {
			add("not_allowlisted", "hook executable is not in the allowlist")
		}
	}
	maxArgs := policy.MaxArgs
	if maxArgs <= 0 {
		maxArgs = 64
	}
	if len(parsed.Args) > maxArgs {
		add("too_many_args", "hook command has too many arguments")
	}
	for _, a := range parsed.Args {
		if strings.Contains(a, "$(") || strings.ContainsRune(a, '`') {
			add("injection", "argument contains a command-substitution pattern")
			break
		}
	}
	return Result{OK: len(issues) == 0, Parsed: parsed, Issues: issues}
}

func executableBase(exe string) string {
	b := path.Base(strings.ReplaceAll(strings.TrimSpace(exe), "\\", "/"))
	b = strings.ToLower(b)
	return strings.TrimSuffix(b, ".exe")
}

func allowlisted(base string, allowed []string) bool {
	for _, a := range allowed {
		if executableBase(a) == base && base != "" {
			return true
		}
	}
	return false
}

func hasTraversal(exe string) bool {
	for _, seg := range strings.FieldsFunc(exe, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// tokenize splits on whitespace honoring single/double quotes (quotes are
// removed, quoted text is one argument). Backslash is a literal character
// (Windows paths), except \" inside double quotes. Shell metacharacters
// outside quotes are rejected rather than interpreted.
func tokenize(command string) ([]string, []Issue) {
	var tokens []string
	var cur strings.Builder
	var issues []Issue
	inToken := false
	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == ' ' || c == '\t':
			flush()
		case c == '\'' || c == '"':
			quote := c
			inToken = true
			closed := false
			for i++; i < len(runes); i++ {
				if quote == '"' && runes[i] == '\\' && i+1 < len(runes) && runes[i+1] == '"' {
					cur.WriteRune('"')
					i++
					continue
				}
				if runes[i] == quote {
					closed = true
					break
				}
				cur.WriteRune(runes[i])
			}
			if !closed {
				issues = append(issues, Issue{"unterminated_quote", "hook command has an unterminated quote"})
			}
		case strings.ContainsRune(";&|<>`$(){}^%*?~#", c):
			// %VAR% (cmd), $VAR/$(...) (posix), chaining, redirection,
			// globbing and comment starts are all shell features; a hook
			// argv must not smuggle them in unquoted.
			issues = append(issues, Issue{"shell_metacharacter",
				"unquoted shell metacharacter '" + string(c) + "' is not allowed"})
			inToken = true
			cur.WriteRune(c)
		default:
			inToken = true
			cur.WriteRune(c)
		}
	}
	flush()
	return tokens, issues
}
