//go:build ignore

// notices regenerates THIRD_PARTY_NOTICES.md from go.mod and the licence
// files each module ships. Run it from the repository root after changing a
// dependency, with the modules in your module cache:
//
//	go mod download && go run scripts/notices.go
//
// Review the diff: the licences of everything linked into wa and wa-snapshot
// must travel with copies of them.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

const header = `# Third-party notices

whatsapp-local is built from its own source plus the Go standard library and the
modules below. Their licences require that these notices travel with copies of
the compiled programs, so release archives include this file.

This file is generated from ` + "`go.mod`" + ` and the licence files each module ships:
after changing a dependency run ` + "`go mod download && go run scripts/notices.go`" + `
and review the diff.
`

var licenceName = regexp.MustCompile(`(?i)^(licen[cs]e|copying)`)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run() error {
	mods, err := requirements("go.mod")
	if err != nil {
		return err
	}
	cache, err := goenv("GOMODCACHE")
	if err != nil {
		return err
	}
	goroot, err := goenv("GOROOT")
	if err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString(header)

	std, err := os.ReadFile(filepath.Join(goroot, "LICENSE"))
	if err != nil {
		return fmt.Errorf("the Go licence: %w", err)
	}
	fmt.Fprintf(&b, "\n---\n\n## The Go standard library and runtime\n\nhttps://go.dev/LICENSE\n\n```text\n%s\n```\n", strings.TrimRight(string(std), "\n"))

	for _, m := range mods {
		dir := filepath.Join(cache, escape(m.path)+"@"+m.version)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("%s@%s is not in the module cache (go mod download): %w", m.path, m.version, err)
		}
		fmt.Fprintf(&b, "\n---\n\n## %s %s\n", m.path, m.version)
		found := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !licenceName.MatchString(name) || strings.EqualFold(name, "LICENSE-LOGO") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			text := strings.TrimRight(string(body), "\n")
			if strings.HasSuffix(name, ".md") {
				fmt.Fprintf(&b, "\n### %s\n\n%s\n", name, text)
			} else {
				fmt.Fprintf(&b, "\n### %s\n\n```text\n%s\n```\n", name, text)
			}
			found++
		}
		if found == 0 {
			return fmt.Errorf("%s@%s ships no licence file: decide by hand", m.path, m.version)
		}
	}
	return os.WriteFile("THIRD_PARTY_NOTICES.md", []byte(b.String()), 0o644)
}

type module struct{ path, version string }

// requirements reads the module lines of go.mod (direct and indirect).
func requirements(file string) ([]module, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var mods []module
	inBlock := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		switch {
		case line == "require (":
			inBlock = true
			continue
		case line == ")":
			inBlock = false
			continue
		case strings.HasPrefix(line, "require "):
			line = strings.TrimPrefix(line, "require ")
		case !inBlock:
			continue
		}
		f := strings.Fields(line)
		if len(f) == 2 {
			mods = append(mods, module{f[0], f[1]})
		}
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].path < mods[j].path })
	return mods, nil
}

// escape is the module cache's directory spelling: a capital becomes !lower.
func escape(p string) string {
	var b strings.Builder
	for _, r := range p {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func goenv(name string) (string, error) {
	out, err := exec.Command("go", "env", name).Output()
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}
