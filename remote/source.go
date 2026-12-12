package remote

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// SourceSpec is the normalized representation of a <source-spec> argument passed to skl add.
type SourceSpec struct {
	RepoURL  string // Cloneable Git URL (https://..., git@..., file://...)
	Owner    string // Inferred repository owner (empty for local repos without owner)
	RepoName string // Inferred repository name (stripped of .git)
	Ref      string // Optional tracked branch or tag (empty means remote default HEAD)
	Subpath  string // Optional slash-separated subpath from GitHub /tree/<ref>/<subpath>
}

// ParseSource parses a <source-spec> (GitHub shorthand, GitHub /tree/ URL, Git URL,
// or local Git repository path) and applies an optional refOverride.
func ParseSource(raw, refOverride string) (SourceSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SourceSpec{}, errors.New("source spec cannot be empty")
	}
	if strings.HasPrefix(s, "-") {
		return SourceSpec{}, fmt.Errorf("invalid source spec %q: must not start with '-'", raw)
	}
	if hasControlChar(s) {
		return SourceSpec{}, fmt.Errorf("invalid source spec %q: must not contain control characters", raw)
	}
	refOverride = strings.TrimSpace(refOverride)
	if err := ValidateRef(refOverride); err != nil {
		return SourceSpec{}, fmt.Errorf("invalid --ref %q: %w", refOverride, err)
	}

	var spec SourceSpec
	var err error

	switch {
	case strings.Contains(s, "://"):
		spec, err = parseURLSource(s)
	case isSCPGitURL(s):
		spec, err = parseSCPSource(s)
	case looksLikeLocalPath(s) || isGitRepoDir(s):
		spec, err = parseLocalPathSource(s)
	default:
		spec, err = parseGitHubShorthand(s)
	}
	if err != nil {
		return SourceSpec{}, err
	}

	if refOverride != "" {
		spec.Ref = refOverride
	}
	if err := ValidateRef(spec.Ref); err != nil {
		return SourceSpec{}, fmt.Errorf("invalid ref %q: %w", spec.Ref, err)
	}
	if spec.Subpath != "" {
		if err := ValidateSubpath(spec.Subpath); err != nil {
			return SourceSpec{}, fmt.Errorf("invalid subpath %q: %w", spec.Subpath, err)
		}
	}
	return spec, nil
}

// ParseRemoteSource parses a remote Git repository spec (URL, SCP SSH URL, or GitHub owner/repo)
// without inspecting the local filesystem. Useful for validating lock metadata.
func ParseRemoteSource(raw string) (SourceSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SourceSpec{}, errors.New("source spec cannot be empty")
	}
	if strings.HasPrefix(s, "-") {
		return SourceSpec{}, fmt.Errorf("invalid source spec %q: must not start with '-'", raw)
	}
	if hasControlChar(s) {
		return SourceSpec{}, fmt.Errorf("invalid source spec %q: must not contain control characters", raw)
	}

	switch {
	case strings.Contains(s, "://"):
		return parseURLSource(s)
	case isSCPGitURL(s):
		return parseSCPSource(s)
	case looksLikeLocalPath(s):
		return SourceSpec{}, fmt.Errorf("local filesystem path %q is not a remote source URL", raw)
	default:
		return parseGitHubShorthand(s)
	}
}

// ValidateRepoURL validates that repo is a safe, cloneable Git repository URL
// (https://, http://, ssh://, git://, file://, or SCP user@host:owner/repo),
// rejecting credentials in HTTP/HTTPS URLs, passwords, flag-like hosts, control characters,
// and Git remote-helper syntax (such as ext::).
func ValidateRepoURL(repo string) error {
	s := strings.TrimSpace(repo)
	if s == "" {
		return errors.New("repository URL cannot be empty")
	}
	if s != repo {
		return fmt.Errorf("repository URL %q must not have leading or trailing whitespace", repo)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid repository URL %q: must not start with '-'", repo)
	}
	if hasControlChar(s) {
		return fmt.Errorf("invalid repository URL %q: must not contain control characters", repo)
	}

	if schemeIdx := strings.Index(s, "://"); schemeIdx != -1 {
		if helperIdx := strings.Index(s[:schemeIdx], "::"); helperIdx != -1 {
			return fmt.Errorf("invalid repository URL %q: remote helper syntax is not allowed", repo)
		}
		u, err := url.Parse(s)
		if err != nil {
			return fmt.Errorf("parsing URL %q: %w", repo, err)
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
			return fmt.Errorf("repository URL %q must not contain query or fragment components", redactURLString(s))
		}
		spec, err := parseURLSource(s)
		if err != nil {
			return err
		}
		if spec.Ref != "" || spec.Subpath != "" {
			return fmt.Errorf("repository URL %q must be a cloneable repository URL, not a tree URL", redactURLString(s))
		}
		return nil
	}

	if strings.Contains(s, "::") {
		return fmt.Errorf("invalid repository URL %q: remote helper syntax is not allowed", repo)
	}
	if isSCPGitURL(s) {
		_, err := parseSCPSource(s)
		return err
	}
	return fmt.Errorf("unsupported repository URL %q: expected https://, http://, ssh://, git://, file://, or user@host:owner/repo", repo)
}

// ValidateRef rejects unsafe Git ref values (flag injection, traversal, glob/ref-disallowed characters, control characters).
func ValidateRef(ref string) error {
	if ref == "" {
		return nil
	}
	if strings.HasPrefix(ref, "-") {
		return errors.New("ref must not start with '-'")
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, `\`) || strings.Contains(ref, "@{") {
		return errors.New("ref must not contain '..', backslashes, or '@{'")
	}
	if strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") {
		return errors.New("ref must not start or end with '/'")
	}
	if strings.ContainsAny(ref, "*?[~^:") {
		return errors.New("ref contains invalid git ref characters")
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("ref must not contain whitespace or control characters")
		}
	}
	return nil
}

// ValidateSubpath verifies subpath is empty, ".", or a clean relative slash path without traversal or control characters.
func ValidateSubpath(subpath string) error {
	if subpath == "" || subpath == "." {
		return nil
	}
	if strings.HasPrefix(subpath, "/") || strings.HasSuffix(subpath, "/") {
		return errors.New("subpath must be relative without leading or trailing '/'")
	}
	if strings.Contains(subpath, `\`) {
		return errors.New("subpath must not contain backslashes")
	}
	if hasControlChar(subpath) {
		return errors.New("subpath must not contain control characters")
	}
	for _, seg := range strings.Split(subpath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("invalid subpath segment %q", seg)
		}
	}
	return nil
}

// SameRepo reports whether two Git repository URLs refer to the same upstream repository,
// normalizing .git suffixes, trailing slashes, host casing, and HTTPS/SSH GitHub equivalents.
func SameRepo(a, b string) bool {
	na := normalizeRepoIdentity(a)
	nb := normalizeRepoIdentity(b)
	return na != "" && na == nb
}

func normalizeRepoIdentity(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")

	if strings.HasPrefix(strings.ToLower(s), "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return s
		}
		p := strings.TrimRight(u.Path, "/")
		p = strings.TrimSuffix(p, ".git")
		return formatFileURL(p)
	}

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return s
		}
		host := strings.ToLower(u.Hostname())
		p := strings.Trim(u.Path, "/")
		p = strings.TrimSuffix(p, ".git")
		if host == "" || p == "" {
			return s
		}
		if port := u.Port(); port != "" {
			host = host + ":" + port
		}
		return host + "/" + p
	}

	if isSCPGitURL(s) {
		colon := strings.Index(s, ":")
		hostPart := s[:colon]
		if at := strings.LastIndex(hostPart, "@"); at != -1 {
			hostPart = hostPart[at+1:]
		}
		p := strings.Trim(s[colon+1:], "/")
		p = strings.TrimSuffix(p, ".git")
		return strings.ToLower(hostPart) + "/" + p
	}

	return s
}

func formatFileURL(p string) string {
	return (&url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(filepath.Clean(p)),
	}).String()
}

func parseURLSource(s string) (SourceSpec, error) {
	u, err := url.Parse(s)
	if err != nil {
		return SourceSpec{}, fmt.Errorf("parsing URL %q: %w", redactURLString(s), err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "file":
		if u.User != nil {
			return SourceSpec{}, fmt.Errorf("file URL %q must not embed credentials", redactURLString(s))
		}
		if u.Host != "" {
			return SourceSpec{}, fmt.Errorf("file URL %q must not specify a remote host", s)
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
			return SourceSpec{}, fmt.Errorf("file URL %q contains unencoded query or fragment characters (percent-encode '?' and '#')", s)
		}
		if u.Path == "" {
			return SourceSpec{}, fmt.Errorf("file URL %q has empty path", s)
		}
		if hasControlChar(u.Path) {
			return SourceSpec{}, fmt.Errorf("file URL %q must not contain control characters", s)
		}
		cleanPath := filepath.Clean(u.Path)
		repoName := cleanSegment(strings.TrimSuffix(filepath.Base(cleanPath), ".git"))
		if repoName == "" {
			return SourceSpec{}, fmt.Errorf("could not infer repository name from %q", s)
		}
		return SourceSpec{
			RepoURL:  formatFileURL(cleanPath),
			RepoName: repoName,
		}, nil

	case "https", "http", "ssh", "git":
		if u.User != nil {
			if scheme == "https" || scheme == "http" || scheme == "git" {
				return SourceSpec{}, fmt.Errorf("URL %q must not embed credentials (use Git credential helpers or SSH keys instead of storing secrets in lock.toml)", redactURLString(s))
			}
			if _, hasPass := u.User.Password(); hasPass {
				return SourceSpec{}, fmt.Errorf("URL %q must not embed a password (use SSH keys or Git credential helpers instead)", redactURLString(s))
			}
			if err := validateSCPUser(u.User.Username()); err != nil {
				return SourceSpec{}, fmt.Errorf("URL %q has invalid username: %w", redactURLString(s), err)
			}
		}
		if err := validateHost(u.Hostname()); err != nil {
			return SourceSpec{}, fmt.Errorf("URL %q: %w", redactURLString(s), err)
		}
		rawPath := strings.Trim(u.Path, "/")
		if rawPath == "" {
			return SourceSpec{}, fmt.Errorf("URL %q missing repository path", redactURLString(s))
		}
		segments := strings.Split(rawPath, "/")
		for _, seg := range segments {
			if seg == "" || seg == "." || seg == ".." || hasControlChar(seg) {
				return SourceSpec{}, fmt.Errorf("URL %q contains invalid path segment %q", redactURLString(s), seg)
			}
		}

		// GitHub HTTPS/HTTP handling (including /tree/<ref>[/<subpath>]).
		if strings.EqualFold(u.Hostname(), "github.com") && (scheme == "https" || scheme == "http") {
			if len(segments) < 2 {
				return SourceSpec{}, fmt.Errorf("GitHub URL %q must include <owner>/<repo>", redactURLString(s))
			}
			owner := cleanGitHubSegment(segments[0])
			repo := cleanGitHubSegment(strings.TrimSuffix(segments[1], ".git"))
			if owner == "" || repo == "" {
				return SourceSpec{}, fmt.Errorf("invalid GitHub owner/repo in %q", redactURLString(s))
			}
			spec := SourceSpec{
				RepoURL:  fmt.Sprintf("https://github.com/%s/%s.git", owner, repo),
				Owner:    owner,
				RepoName: repo,
			}
			if len(segments) == 2 {
				return spec, nil
			}
			if segments[2] != "tree" || len(segments) < 4 {
				return SourceSpec{}, fmt.Errorf("unsupported GitHub URL path in %q (expected /<owner>/<repo> or /<owner>/<repo>/tree/<ref>[/<subpath>])", redactURLString(s))
			}
			spec.Ref = segments[3]
			if len(segments) > 4 {
				spec.Subpath = strings.Join(segments[4:], "/")
			}
			return spec, nil
		}

		if len(segments) < 2 {
			return SourceSpec{}, fmt.Errorf("repository URL %q must include at least two path segments", redactURLString(s))
		}
		repoName := cleanSegment(strings.TrimSuffix(segments[len(segments)-1], ".git"))
		owner := cleanSegment(segments[len(segments)-2])
		if repoName == "" {
			return SourceSpec{}, fmt.Errorf("invalid repository name in %q", redactURLString(s))
		}

		cleanURL := *u
		cleanURL.RawQuery = ""
		cleanURL.ForceQuery = false
		cleanURL.Fragment = ""
		cleanURL.RawFragment = ""
		cleanURL.Path = strings.TrimRight(cleanURL.Path, "/")
		cleanURL.RawPath = ""

		return SourceSpec{
			RepoURL:  cleanURL.String(),
			Owner:    owner,
			RepoName: repoName,
		}, nil

	default:
		return SourceSpec{}, fmt.Errorf("unsupported URL scheme %q in %q", u.Scheme, redactURLString(s))
	}
}

func isSCPGitURL(s string) bool {
	if strings.Contains(s, "://") {
		return false
	}
	at := strings.Index(s, "@")
	colon := strings.Index(s, ":")
	if at <= 0 || colon <= at+1 {
		return false
	}
	// Ensure no slash before colon (distinguishes SCP from owner/repo@ref:...).
	return !strings.Contains(s[:colon], "/")
}

func parseSCPSource(s string) (SourceSpec, error) {
	if strings.Contains(s, "::") {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q must not contain '::'", s)
	}
	at := strings.Index(s, "@")
	colon := strings.Index(s, ":")
	if at <= 0 || colon <= at+1 {
		return SourceSpec{}, fmt.Errorf("invalid SSH Git URL %q", s)
	}
	user := s[:at]
	host := s[at+1 : colon]
	if err := validateSCPUser(user); err != nil {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q: %w", s, err)
	}
	if err := validateHost(host); err != nil {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q: %w", s, err)
	}
	if strings.ContainsAny(host, "@:") {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q contains invalid host %q", s, host)
	}

	pathPart := strings.Trim(s[colon+1:], "/")
	if pathPart == "" {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q missing repository path", s)
	}
	segments := strings.Split(pathPart, "/")
	if len(segments) < 2 {
		return SourceSpec{}, fmt.Errorf("SSH Git URL %q must include <owner>/<repo>", s)
	}
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || hasControlChar(seg) {
			return SourceSpec{}, fmt.Errorf("SSH Git URL %q contains invalid path segment %q", s, seg)
		}
	}
	repoName := cleanSegment(strings.TrimSuffix(segments[len(segments)-1], ".git"))
	owner := cleanSegment(segments[len(segments)-2])
	if owner == "" || repoName == "" {
		return SourceSpec{}, fmt.Errorf("invalid owner/repo in SSH URL %q", s)
	}
	return SourceSpec{
		RepoURL:  strings.TrimRight(s, "/"),
		Owner:    owner,
		RepoName: repoName,
	}, nil
}

func looksLikeLocalPath(s string) bool {
	return s == "." || s == ".." ||
		strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../") ||
		strings.HasPrefix(s, "~/")
}

func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

func isGitRepoDir(p string) bool {
	expanded, err := expandHome(p)
	if err != nil {
		return false
	}
	info, err := os.Stat(expanded)
	if err != nil || !info.IsDir() {
		return false
	}
	if _, err := os.Stat(filepath.Join(expanded, ".git")); err == nil {
		return true
	}
	// Bare repository heuristic: HEAD file + objects directory.
	headInfo, headErr := os.Stat(filepath.Join(expanded, "HEAD"))
	objInfo, objErr := os.Stat(filepath.Join(expanded, "objects"))
	return headErr == nil && !headInfo.IsDir() && objErr == nil && objInfo.IsDir()
}

func parseLocalPathSource(s string) (SourceSpec, error) {
	expanded, err := expandHome(s)
	if err != nil {
		return SourceSpec{}, fmt.Errorf("expanding path %q: %w", s, err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return SourceSpec{}, fmt.Errorf("resolving path %q: %w", s, err)
	}
	if !isGitRepoDir(abs) {
		return SourceSpec{}, fmt.Errorf("local path %q is not a git repository", s)
	}
	repoName := cleanSegment(strings.TrimSuffix(filepath.Base(abs), ".git"))
	if repoName == "" {
		return SourceSpec{}, fmt.Errorf("could not infer repository name from %q", s)
	}
	return SourceSpec{
		RepoURL:  formatFileURL(abs),
		RepoName: repoName,
	}, nil
}

func parseGitHubShorthand(s string) (SourceSpec, error) {
	var ref string
	if at := strings.Index(s, "@"); at != -1 {
		ref = s[at+1:]
		s = s[:at]
		if ref == "" {
			return SourceSpec{}, fmt.Errorf("empty ref after '@' in %q", s+"@")
		}
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return SourceSpec{}, fmt.Errorf("invalid source spec %q: expected <owner>/<repo>[@<ref>], Git URL, or local Git repository path", s)
	}
	owner := cleanGitHubSegment(parts[0])
	repo := cleanGitHubSegment(strings.TrimSuffix(parts[1], ".git"))
	if owner == "" || repo == "" {
		return SourceSpec{}, fmt.Errorf("invalid owner or repo in %q", s)
	}
	return SourceSpec{
		RepoURL:  fmt.Sprintf("https://github.com/%s/%s.git", owner, repo),
		Owner:    owner,
		RepoName: repo,
		Ref:      ref,
	}, nil
}

func cleanSegment(seg string) string {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "-") {
		return ""
	}
	if strings.ContainsAny(seg, `/\`) {
		return ""
	}
	if hasControlChar(seg) || strings.TrimSpace(seg) == "" {
		return ""
	}
	return seg
}

func cleanGitHubSegment(seg string) string {
	seg = cleanSegment(seg)
	if seg == "" {
		return ""
	}
	for _, r := range seg {
		if unicode.IsSpace(r) {
			return ""
		}
	}
	return seg
}

func validateHost(host string) error {
	if host == "" {
		return errors.New("missing host")
	}
	if strings.HasPrefix(host, "-") {
		return fmt.Errorf("invalid host %q: must not start with '-'", host)
	}
	for _, r := range host {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("invalid host %q: must not contain whitespace or control characters", host)
		}
	}
	return nil
}

func validateSCPUser(user string) error {
	if user == "" {
		return errors.New("username cannot be empty")
	}
	if strings.HasPrefix(user, "-") {
		return fmt.Errorf("invalid username %q: must not start with '-'", user)
	}
	if strings.ContainsAny(user, "@:") {
		return fmt.Errorf("invalid username %q", user)
	}
	for _, r := range user {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("invalid username %q: must not contain whitespace or control characters", user)
		}
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func redactURLString(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	redacted := *u
	redacted.User = url.User("REDACTED")
	return redacted.String()
}
