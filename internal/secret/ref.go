package secret

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

// ErrStdinConsumed means a second stdin: reference was resolved. Standard
// input can only be read once, so a configuration that asks for it twice is
// a configuration error.
var ErrStdinConsumed = errors.New("stdin secret already consumed")

// ErrNoStdin means a stdin: reference was resolved but the store was built
// without a reader.
var ErrNoStdin = errors.New("no stdin reader available for stdin: reference")

// Warning is a non-fatal problem noticed while resolving a reference, such as
// a credential file that other users on the machine can read. It is returned
// alongside the value rather than printed, so the caller decides where
// operator-facing text goes.
type Warning struct {
	// Ref is the reference that produced the warning.
	Ref string
	// Detail says what is wrong, without quoting the secret.
	Detail string
}

// Error implements error, so a Warning can also be returned as one.
func (w *Warning) Error() string { return w.Ref + ": " + w.Detail }

// Resolved is a credential that has been fetched from its source.
//
// It carries the reference it came from, so a caller that reconnects after a
// token rotation can ask for the current value again with [Resolved.Reresolve]
// instead of holding the stale one forever.
type Resolved struct {
	// Name labels the credential for humans and for the redactor. It is
	// the environment variable name, the file path, the keychain
	// service/key, or a short label for cmd: and stdin:.
	Name string
	// Value is the secret itself. Never log it.
	Value string
	// Warning is non-nil when the source is usable but suspect.
	Warning *Warning

	ref   string
	store *Store
}

// Ref returns the reference this value was resolved from.
func (r Resolved) Ref() string { return r.ref }

// Reresolve fetches the value for the same reference again, picking up a
// rotated token. Single-use sources (stdin:) cannot be re-resolved.
func (r Resolved) Reresolve() (Resolved, error) {
	if r.store == nil {
		return Resolved{}, fmt.Errorf("re-resolve %q: value was not produced by a Store", r.ref)
	}
	return r.store.Resolve(r.ref)
}

// Keyringer reads an entry from a secret store. It exists so tests can stand
// in for the OS keychain, which is unavailable on a headless CI machine.
type Keyringer interface {
	Get(service, key string) (string, error)
}

type osKeyring struct{}

func (osKeyring) Get(service, key string) (string, error) { return keyring.Get(service, key) }

// Store resolves credential references, remembering every value it produced so
// they can all be handed to the event redactor at once.
//
// References are "scheme:locator":
//
//	env:NAME              the NAME environment variable (the default scheme)
//	file:PATH             the contents of PATH, trimmed; ~ is expanded
//	cmd:COMMAND           the trimmed stdout of `sh -c COMMAND`
//	keychain:SERVICE/KEY  an OS keychain entry (keyring: is an alias)
//	stdin:                all of the configured reader, read once
//	literal:VALUE         VALUE itself, for tests and throwaway runs
//
// A Store is safe for concurrent use. The zero value works for every scheme
// but stdin:; use [NewStore] to supply a reader.
type Store struct {
	// Keyring overrides the OS keychain. Nil means the real one.
	Keyring Keyringer

	mu        sync.Mutex
	stdin     io.Reader
	stdinDone bool
	resolved  []Resolved
}

// NewStore returns a Store that reads stdin: references from r. r may be nil
// if no stdin: reference is expected.
func NewStore(r io.Reader) *Store { return &Store{stdin: r} }

// Resolve fetches the credential named by ref.
//
// A reference with no scheme is read as env:. Errors wrap [ErrNotFound] when
// the reference was well-formed but the source held no value, and are plain
// configuration errors otherwise.
func (s *Store) Resolve(ref string) (Resolved, error) {
	scheme, locator, ok := strings.Cut(ref, ":")
	if !ok {
		scheme, locator = "env", ref
	}
	if locator == "" && scheme != "stdin" {
		return Resolved{}, fmt.Errorf("secret reference %q has no locator", ref)
	}

	var out Resolved
	var err error
	switch scheme {
	case "literal":
		out = Resolved{Name: "literal", Value: locator}
	case "env":
		out, err = s.resolveEnv(locator)
	case "file":
		out, err = s.resolveFile(locator)
	case "cmd":
		out, err = s.resolveCmd(locator)
	case "keychain", "keyring":
		out, err = s.resolveKeychain(locator)
	case "stdin":
		out, err = s.resolveStdin()
	default:
		return Resolved{}, fmt.Errorf("unknown secret scheme %q in %q", scheme, ref)
	}
	if err != nil {
		return Resolved{}, err
	}

	out.ref = ref
	out.store = s
	s.mu.Lock()
	s.resolved = append(s.resolved, out)
	s.mu.Unlock()
	return out, nil
}

func (s *Store) resolveEnv(name string) (Resolved, error) {
	v, found := os.LookupEnv(name)
	if !found || v == "" {
		return Resolved{}, fmt.Errorf("env %s: %w", name, ErrNotFound)
	}
	return Resolved{Name: name, Value: v}, nil
}

func (s *Store) resolveFile(path string) (Resolved, error) {
	full, err := expandTilde(path)
	if err != nil {
		return Resolved{}, fmt.Errorf("file %s: %w", path, err)
	}
	b, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return Resolved{}, fmt.Errorf("file %s: %w", path, ErrNotFound)
	}
	if err != nil {
		return Resolved{}, fmt.Errorf("file %s: %w", path, err)
	}
	value := strings.TrimSpace(string(b))
	if value == "" {
		return Resolved{}, fmt.Errorf("file %s: %w", path, ErrNotFound)
	}
	out := Resolved{Name: full, Value: value}
	if w := permissionWarning(full); w != "" {
		out.Warning = &Warning{Ref: "file:" + path, Detail: w}
	}
	return out, nil
}

// permissionWarning returns a complaint if other users on this machine can
// read path. Windows has no comparable mode bits, so it is always quiet there.
func permissionWarning(path string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	mode := fi.Mode().Perm()
	switch {
	case mode&0o004 != 0:
		return fmt.Sprintf("credential file is world-readable (mode %#o); run chmod 600 on it", mode)
	case mode&0o040 != 0:
		return fmt.Sprintf("credential file is group-readable (mode %#o); run chmod 600 on it", mode)
	}
	return ""
}

func (s *Store) resolveCmd(command string) (Resolved, error) {
	cmd := exec.Command("sh", "-c", command)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			detail := strings.TrimSpace(string(ee.Stderr))
			if detail != "" {
				return Resolved{}, fmt.Errorf("cmd %q: exit %d: %s", command, ee.ExitCode(), detail)
			}
			return Resolved{}, fmt.Errorf("cmd %q: exit %d", command, ee.ExitCode())
		}
		return Resolved{}, fmt.Errorf("cmd %q: %w", command, err)
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return Resolved{}, fmt.Errorf("cmd %q: %w", command, ErrNotFound)
	}
	return Resolved{Name: "cmd", Value: value}, nil
}

func (s *Store) resolveKeychain(locator string) (Resolved, error) {
	service, key := Service, locator
	if a, b, ok := strings.Cut(locator, "/"); ok {
		if a == "" || b == "" {
			return Resolved{}, fmt.Errorf("keychain reference %q must be service/key", locator)
		}
		service, key = a, b
	}
	kr := s.Keyring
	if kr == nil {
		kr = osKeyring{}
	}
	v, err := kr.Get(service, key)
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return Resolved{}, fmt.Errorf("keychain %s/%s: %w", service, key, ErrNotFound)
	case errors.Is(err, keyring.ErrUnsupportedPlatform):
		return Resolved{}, fmt.Errorf("keychain %s/%s: no OS keychain on %s; use env:, file: or cmd: instead", service, key, runtime.GOOS)
	case err != nil:
		return Resolved{}, fmt.Errorf("keychain %s/%s: %w", service, key, err)
	}
	if v == "" {
		return Resolved{}, fmt.Errorf("keychain %s/%s: %w", service, key, ErrNotFound)
	}
	return Resolved{Name: service + "/" + key, Value: v}, nil
}

func (s *Store) resolveStdin() (Resolved, error) {
	s.mu.Lock()
	if s.stdinDone {
		s.mu.Unlock()
		return Resolved{}, ErrStdinConsumed
	}
	r := s.stdin
	if r == nil {
		s.mu.Unlock()
		return Resolved{}, ErrNoStdin
	}
	s.stdinDone = true
	s.mu.Unlock()

	b, err := io.ReadAll(r)
	if err != nil {
		return Resolved{}, fmt.Errorf("stdin: %w", err)
	}
	value := strings.TrimSpace(string(b))
	if value == "" {
		return Resolved{}, fmt.Errorf("stdin: %w", ErrNotFound)
	}
	return Resolved{Name: "stdin", Value: value}, nil
}

// ResolveAll resolves every reference in refs, keyed by the caller's own name
// for each credential. The returned Resolved values carry that name, so the
// redactor's placeholders read in the caller's terms.
//
// The first failure stops the walk; references are visited in sorted key order
// so the error reported for a broken config is stable.
func (s *Store) ResolveAll(refs map[string]string) (map[string]Resolved, error) {
	out := make(map[string]Resolved, len(refs))
	for _, name := range sortedKeys(refs) {
		got, err := s.Resolve(refs[name])
		if err != nil {
			return nil, fmt.Errorf("secret %q: %w", name, err)
		}
		got.Name = name
		s.rename(got)
		out[name] = got
	}
	return out, nil
}

// rename updates the remembered copy of a value so RegisterWithRedactor uses
// the caller's name for it.
func (s *Store) rename(r Resolved) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.resolved {
		if s.resolved[i].ref == r.ref && s.resolved[i].Value == r.Value {
			s.resolved[i].Name = r.Name
		}
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// Insertion sort: a config has a handful of secrets, not thousands.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// RegisterWithRedactor hands every value this Store has resolved to reg,
// which is normally (*event.Redactor).Register. Call it again after
// re-resolving, so a rotated token's old and new values are both redacted.
func (s *Store) RegisterWithRedactor(reg func(name, secret string)) {
	if reg == nil {
		return
	}
	s.mu.Lock()
	snapshot := make([]Resolved, len(s.resolved))
	copy(snapshot, s.resolved)
	s.mu.Unlock()
	for _, r := range snapshot {
		reg(r.Name, r.Value)
	}
}

// Warnings returns the warnings collected so far, so a command can print them
// all once rather than interleaving them with resolution.
func (s *Store) Warnings() []*Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Warning
	for _, r := range s.resolved {
		if r.Warning != nil {
			out = append(out, r.Warning)
		}
	}
	return out
}

func expandTilde(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

// secretPrefixes are vendor token prefixes that are unmistakable on sight.
var secretPrefixes = []string{
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_",
	"xoxb-", "xoxp-", "xoxa-", "xoxs-", "xapp-",
	"sk-", "sk_live_", "sk_test_", "pk_live_", "rk_live_",
	"AKIA", "ASIA",
	"glpat-", "npm_", "dop_v1_", "shpat_", "AIza",
	"eyJ", // a JWT header, base64 for {"
}

var hexish = regexp.MustCompile(`^[0-9a-fA-F]{32,}$`)

// LooksLikeLiteralSecret reports whether s looks like a credential pasted
// straight into a config file, rather than a reference to one. Config lint
// uses it to tell the operator to move the value into env:, file: or
// keychain:.
//
// It is a heuristic over shape: known vendor prefixes, long hex digests, and
// long high-entropy token-shaped strings. It deliberately stays quiet about
// things that look like references, paths, URLs or prose.
func LooksLikeLiteralSecret(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 16 {
		return false
	}
	for _, p := range secretPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	// A reference, a path, a URL or a sentence is not a literal secret.
	if strings.ContainsAny(s, " \t\n/\\") || strings.Contains(s, "://") {
		return false
	}
	if hexish.MatchString(s) {
		return true
	}
	if len(s) < 24 {
		return false
	}
	var lower, upper, digit, other int
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			lower++
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= '0' && r <= '9':
			digit++
		case r == '-' || r == '_' || r == '.' || r == '+' || r == '=' || r == '~':
			other++
		default:
			// Punctuation or non-ASCII: not token-shaped.
			return false
		}
	}
	// Token-shaped means mixed classes: letters plus digits, and either
	// mixed case or a generous helping of digits.
	if digit == 0 || lower+upper == 0 {
		return false
	}
	if upper > 0 && lower > 0 {
		return true
	}
	return digit >= len(s)/4
}
