// Package deeplink parses launcher deep links into an explicit-confirmation
// request. Parsing never downloads or installs anything: the caller must
// show the request (including the download domain) to the user and only act
// after an explicit confirmation.
//
// Supported links:
//
//	bedrocknexus://addmod/<https-url>   (OS-registered scheme)
//	levimc://install/<catalog-id>       (OS-registered scheme, Levi format)
//	jiayi://addmod/<https-url>          (pasted links only, see ConvertPasted)
//
// The jiayi:// scheme is deliberately not treated as an OS deep link: it
// belongs to Jiayi Launcher. Links in that format are only converted when
// the user pastes one into the launcher themselves.
package deeplink

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"
)

// Kind is the action a ConfirmRequest asks the user to confirm.
type Kind string

const (
	// KindAddMod asks to download and install a mod from a URL.
	KindAddMod Kind = "addmod"
	// KindInstall asks to install a catalog entry by ID.
	KindInstall Kind = "install"
)

// Source records which link format produced a ConfirmRequest, so the
// confirmation dialog can tell the user where the request came from.
type Source string

const (
	SourceBedrockNexus Source = "bedrocknexus"
	SourceLeviMC       Source = "levimc"
	// SourceJiayiPasted marks a jiayi:// link the user pasted manually.
	SourceJiayiPasted Source = "jiayi-pasted"
)

// ConfirmRequest is a parsed deep link awaiting explicit user confirmation.
// Exactly one of URL (KindAddMod) or ID (KindInstall) is set. Domain is the
// download host for KindAddMod and must be shown in the confirmation dialog.
type ConfirmRequest struct {
	Kind   Kind   `json:"kind"`
	URL    string `json:"url,omitempty"`
	Domain string `json:"domain,omitempty"`
	ID     string `json:"id,omitempty"`
	Source Source `json:"source"`
}

const (
	// MaxLinkLength bounds the whole deep link; anything longer is rejected
	// before parsing so a hostile link cannot smuggle an oversized payload.
	MaxLinkLength = 4096
	// MaxURLLength bounds the embedded download URL.
	MaxURLLength = 2048
	// MaxIDLength bounds a catalog install ID.
	MaxIDLength = 128
)

var (
	ErrEmpty             = errors.New("deeplink: empty link")
	ErrTooLong           = errors.New("deeplink: link too long")
	ErrUnsupportedScheme = errors.New("deeplink: unsupported scheme")
	ErrUnsupportedAction = errors.New("deeplink: unsupported action for scheme")
	ErrInvalidURL        = errors.New("deeplink: invalid download URL")
	ErrInsecureURL       = errors.New("deeplink: download URL must use https")
	ErrCredentialsInURL  = errors.New("deeplink: download URL must not contain credentials")
	ErrInvalidID         = errors.New("deeplink: invalid install id")
	// ErrPastedOnly is returned by Parse for jiayi:// links: that scheme is
	// Jiayi Launcher's and must not be claimed as an OS deep link. Use
	// ConvertPasted for links the user pasted into the UI.
	ErrPastedOnly = errors.New("deeplink: jiayi:// links are only accepted when pasted by the user")
)

// Parse parses a deep link delivered by the operating system
// (bedrocknexus:// or levimc://). A jiayi:// link is rejected with
// ErrPastedOnly. The result still requires explicit user confirmation;
// Parse itself performs no network or install action.
func Parse(raw string) (ConfirmRequest, error) {
	return parse(raw, false)
}

// ConvertPasted converts a link the user pasted into the launcher. It
// accepts the jiayi://addmod/<url> format (so existing Jiayi/Latite links
// keep working when pasted) as well as the native bedrocknexus:// and
// levimc:// formats. The same strict validation as Parse applies.
func ConvertPasted(raw string) (ConfirmRequest, error) {
	return parse(raw, true)
}

func parse(raw string, pasted bool) (ConfirmRequest, error) {
	link := strings.TrimSpace(raw)
	if link == "" {
		return ConfirmRequest{}, ErrEmpty
	}
	if len(link) > MaxLinkLength {
		return ConfirmRequest{}, fmt.Errorf("%w: %d bytes (max %d)", ErrTooLong, len(link), MaxLinkLength)
	}
	for _, r := range link {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ConfirmRequest{}, fmt.Errorf("%w: whitespace or control character in link", ErrInvalidURL)
		}
	}

	scheme, rest, ok := strings.Cut(link, "://")
	if !ok || scheme == "" {
		return ConfirmRequest{}, fmt.Errorf("%w: %q", ErrUnsupportedScheme, link)
	}
	scheme = strings.ToLower(scheme)

	action, payload, _ := strings.Cut(rest, "/")
	action = strings.ToLower(action)

	switch scheme {
	case "bedrocknexus":
		if action != "addmod" {
			return ConfirmRequest{}, fmt.Errorf("%w: bedrocknexus://%s", ErrUnsupportedAction, action)
		}
		return addModRequest(payload, SourceBedrockNexus)
	case "levimc":
		if action != "install" {
			return ConfirmRequest{}, fmt.Errorf("%w: levimc://%s", ErrUnsupportedAction, action)
		}
		return installRequest(payload)
	case "jiayi":
		if !pasted {
			return ConfirmRequest{}, ErrPastedOnly
		}
		if action != "addmod" {
			return ConfirmRequest{}, fmt.Errorf("%w: jiayi://%s", ErrUnsupportedAction, action)
		}
		return addModRequest(payload, SourceJiayiPasted)
	default:
		return ConfirmRequest{}, fmt.Errorf("%w: %s://", ErrUnsupportedScheme, scheme)
	}
}

func addModRequest(payload string, source Source) (ConfirmRequest, error) {
	rawURL, err := decodePayload(payload)
	if err != nil {
		return ConfirmRequest{}, err
	}
	download, domain, err := ValidateDownloadURL(rawURL)
	if err != nil {
		return ConfirmRequest{}, err
	}
	return ConfirmRequest{Kind: KindAddMod, URL: download, Domain: domain, Source: source}, nil
}

func installRequest(payload string) (ConfirmRequest, error) {
	id, err := decodePayload(payload)
	if err != nil {
		return ConfirmRequest{}, fmt.Errorf("%w: %v", ErrInvalidID, err)
	}
	if err := ValidateInstallID(id); err != nil {
		return ConfirmRequest{}, err
	}
	return ConfirmRequest{Kind: KindInstall, ID: id, Source: SourceLeviMC}, nil
}

// decodePayload unwraps the payload after "scheme://action/". The embedded
// URL may be percent-encoded as a whole (https%3A%2F%2F...) or written raw
// (https://...). A single decoding pass is applied only when the payload
// does not already start with a scheme, so a raw URL containing legitimate
// percent-escapes in its path is preserved verbatim.
func decodePayload(payload string) (string, error) {
	if payload == "" {
		return "", fmt.Errorf("%w: missing payload", ErrInvalidURL)
	}
	if strings.Contains(payload, "://") {
		return payload, nil
	}
	decoded, err := url.PathUnescape(payload)
	if err != nil {
		return "", fmt.Errorf("%w: bad percent-encoding", ErrInvalidURL)
	}
	return decoded, nil
}

// ValidateDownloadURL strictly validates a mod download URL and returns it
// normalized (lowercase scheme/host) together with the host to display in
// the confirmation dialog. Only https URLs without embedded credentials,
// fragments, or a missing/invalid host are accepted.
func ValidateDownloadURL(raw string) (normalized string, domain string, err error) {
	if len(raw) > MaxURLLength {
		return "", "", fmt.Errorf("%w: %d bytes (max %d)", ErrTooLong, len(raw), MaxURLLength)
	}
	u, parseErr := url.Parse(raw)
	if parseErr != nil {
		return "", "", fmt.Errorf("%w: %v", ErrInvalidURL, parseErr)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		return "", "", fmt.Errorf("%w: %s", ErrInsecureURL, raw)
	default:
		return "", "", fmt.Errorf("%w: scheme %q", ErrInvalidURL, u.Scheme)
	}
	if u.User != nil {
		return "", "", ErrCredentialsInURL
	}
	if u.Fragment != "" {
		return "", "", fmt.Errorf("%w: fragments are not allowed", ErrInvalidURL)
	}
	host := u.Hostname()
	if host == "" {
		return "", "", fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if !validHost(host) {
		return "", "", fmt.Errorf("%w: invalid host %q", ErrInvalidURL, host)
	}
	if port := u.Port(); port != "" {
		if _, portErr := net.LookupPort("tcp", port); portErr != nil {
			return "", "", fmt.Errorf("%w: invalid port %q", ErrInvalidURL, port)
		}
	}
	u.Scheme = "https"
	u.Host = strings.ToLower(u.Host)
	return u.String(), strings.ToLower(host), nil
}

// validHost accepts DNS names and IP literals (v4 or v6). Single-label
// names such as "localhost" are rejected: a public download link must name
// a real domain, which is also what the confirmation dialog shows.
func validHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return true
	}
	if !strings.Contains(host, ".") || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// ValidateInstallID checks a catalog install ID: 1-128 characters of
// letters, digits, '.', '_' or '-', starting alphanumeric, with no ".."
// sequence. Slashes and other path characters are rejected so an ID can
// never escape into a filesystem path or a nested URL.
func ValidateInstallID(id string) error {
	if id == "" || len(id) > MaxIDLength {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	for i, r := range id {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
		case i > 0 && (r == '.' || r == '_' || r == '-'):
		default:
			return fmt.Errorf("%w: %q", ErrInvalidID, id)
		}
	}
	return nil
}
