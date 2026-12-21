package config

import (
	"fmt"
	"net/url"
	"strings"
)

// GitHub proxy / mirror-source settings, ported from LeviLauncher v1.1.0.
// Unlike upstream, mirrors are OFF by default in Bedrock Nexus: they only
// apply when the user turns the mirror switch on or configures a proxy
// explicitly. No China-user auto-detection promotes a third-party mirror.

const DefaultGithubProxy = "https://gh-proxy.org/https://github.com"

const githubOrigin = "https://github.com"

// GithubProxyPresets are the proxy choices offered in Settings. The
// full-URL proxies end in "/https://github.com" (see CompleteGithubProxy).
var GithubProxyPresets = []string{
	"https://gh.bibk.top/https://github.com",
	"https://gh-proxy.org/https://github.com",
	"https://v4.gh-proxy.org/https://github.com",
	"https://v6.gh-proxy.org/https://github.com",
	"https://cdn.gh-proxy.org/https://github.com",
	"https://axisnow.gh-proxy.org/https://github.com",
	"https://ghproxy.vip/https://github.com",
}

// fullURLProxyHosts are GitHub proxies that take the whole GitHub URL after
// their own (https://gh-proxy.org/https://github.com/owner/repo). Consumers
// only append a request's path to the proxy, so these must be configured
// with "/https://github.com"; without it they answer 404 (gh-proxy.org) or
// 400 (ghproxy.vip).
var fullURLProxyHosts = []string{"gh-proxy.org", "ghproxy.vip", "gh.bibk.top"}

// CompleteGithubProxy adds "/https://github.com" to a bare full-URL proxy
// (such as "https://gh-proxy.org", the form earlier versions offered and
// saved) so path rewriting reaches GitHub through it. Any other proxy is
// returned unchanged.
func CompleteGithubProxy(proxy string) string {
	parsed, err := url.Parse(proxy)
	if err != nil || parsed.Host == "" || strings.Trim(parsed.Path, "/") != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return proxy
	}
	host := strings.ToLower(parsed.Hostname())
	for _, h := range fullURLProxyHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return strings.TrimRight(proxy, "/") + "/" + githubOrigin
		}
	}
	return proxy
}

// NormalizeGithubProxy validates a user-entered proxy and completes the
// old bare form. An empty value means the built-in default.
func NormalizeGithubProxy(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultGithubProxy, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return "", fmt.Errorf("ERR_INVALID_GITHUB_PROXY")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("ERR_INVALID_GITHUB_PROXY")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return CompleteGithubProxy(parsed.String()), nil
}

// GetMirrorSourceOverride returns the user-saved global mirror switch
// value; ok is false until the user flips it.
func GetMirrorSourceOverride() (bool, bool) {
	configMutex.RLock()
	if isLoaded {
		v := cachedConfig.MirrorSourceEnabled
		configMutex.RUnlock()
		if v == nil {
			return false, false
		}
		return *v, true
	}
	configMutex.RUnlock()
	c, _ := Load()
	if c.MirrorSourceEnabled == nil {
		return false, false
	}
	return *c.MirrorSourceEnabled, true
}

// IsMirrorEnabled reports whether mirror sources may be used. Bedrock
// default is OFF: only an explicit user switch turns mirrors on.
func IsMirrorEnabled() bool {
	enabled, ok := GetMirrorSourceOverride()
	return ok && enabled
}

// GetLipGithubProxyOverride returns the user-configured GitHub proxy
// (old bare forms are completed on read), or "" when none is configured.
func GetLipGithubProxyOverride() string {
	configMutex.RLock()
	if isLoaded {
		v := strings.TrimSpace(cachedConfig.LipGithubProxy)
		configMutex.RUnlock()
		return CompleteGithubProxy(v)
	}
	configMutex.RUnlock()
	c, _ := Load()
	return CompleteGithubProxy(strings.TrimSpace(c.LipGithubProxy))
}

// GithubProxy returns the proxy shown in Settings: the configured proxy,
// otherwise the built-in default.
func GithubProxy() string {
	if proxy := GetLipGithubProxyOverride(); proxy != "" {
		return proxy
	}
	return DefaultGithubProxy
}

// EffectiveGithubProxy returns the proxy consumers use for GitHub URLs:
// the configured proxy, then the built-in default when mirrors are
// enabled. Otherwise GitHub is reached directly.
func EffectiveGithubProxy() string {
	if proxy := GetLipGithubProxyOverride(); proxy != "" {
		return proxy
	}
	if IsMirrorEnabled() {
		return DefaultGithubProxy
	}
	return ""
}

// ApplyGithubProxy rewrites a github.com or raw.githubusercontent.com URL
// through the effective proxy. Other URLs, and all URLs when no proxy is
// effective, are returned unchanged.
func ApplyGithubProxy(rawURL string) string {
	proxy := EffectiveGithubProxy()
	if proxy == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return rawURL
	}
	suffix := parsed.EscapedPath()
	if parsed.RawQuery != "" {
		suffix += "?" + parsed.RawQuery
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "github.com":
		return strings.TrimRight(proxy, "/") + suffix
	case "raw.githubusercontent.com":
		// /owner/repo/<ref>/<path> -> /owner/repo/raw/<ref>/<path>
		parts := strings.SplitN(strings.TrimPrefix(parsed.EscapedPath(), "/"), "/", 3)
		if len(parts) < 3 {
			return rawURL
		}
		out := strings.TrimRight(proxy, "/") + "/" + parts[0] + "/" + parts[1] + "/raw/" + parts[2]
		if parsed.RawQuery != "" {
			out += "?" + parsed.RawQuery
		}
		return out
	}
	return rawURL
}

// Update loads the config, applies mutate and saves it.
func Update(mutate func(*AppConfig)) error {
	c, err := Load()
	if err != nil {
		return err
	}
	mutate(&c)
	return Save(c)
}
