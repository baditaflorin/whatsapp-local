package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test's folder")
		}
		dir = parent
	}
}

// files lists the module's Go files: test files or the rest.
func files(t *testing.T, root string, tests bool) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "dist", "node_modules", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && strings.HasSuffix(p, "_test.go") == tests {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func rel(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}

// A contributor's `go test` must not read their own chats: every package with
// tests starts with testenv.Run (HOME pointed at an empty temporary folder).
func TestEveryTestPackageIsolatesItsEnvironment(t *testing.T) {
	root := moduleRoot(t)
	isolated := map[string]bool{}
	for _, f := range files(t, root, true) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(f)
		src := string(b)
		if strings.Contains(src, "func TestMain(") && strings.Contains(src, "testenv.Run(") {
			isolated[dir] = true
		} else if _, seen := isolated[dir]; !seen {
			isolated[dir] = false
		}
	}
	if len(isolated) < 5 {
		t.Fatalf("found %d test packages: the walk is broken", len(isolated))
	}
	for dir, ok := range isolated {
		if r := rel(root, dir); !ok && r != "internal/testenv" {
			t.Errorf("%s has tests but no TestMain calling testenv.Run: its tests could read the real snapshot or state", r)
		}
	}
}

// Only the page's own server may use net/http, and nothing may call out: the
// README says wa never talks to WhatsApp or anyone else, and this keeps it true.
var (
	httpFiles = map[string]bool{
		"cmd/wa/admin.go": true, "cmd/wa/admin_acts.go": true, "cmd/wa/admin_demo.go": true,
		"cmd/wa/admin_private.go": true, "cmd/wa/admin_service.go": true,
	}
	// linkkind.go reads a link's host with net (parsing, never connecting).
	netFiles = map[string]bool{"cmd/wa/linkkind.go": true}

	forbiddenImports = []string{"net/smtp", "net/rpc", "crypto/tls", "net/http/httptrace", "net/http/httputil", "golang.org/x/net"}

	callers = map[string][]string{
		"http": {"Get", "Post", "PostForm", "Head", "DefaultClient", "Client", "Transport", "DefaultTransport", "NewRequest", "NewRequestWithContext"},
		"net": {"Dial", "DialTimeout", "Dialer", "DialTCP", "DialUDP", "DialIP", "DialUnix", "LookupHost", "LookupIP", "LookupAddr",
			"LookupCNAME", "LookupMX", "LookupNS", "LookupSRV", "LookupTXT", "LookupPort", "Resolver", "DefaultResolver",
			"ResolveTCPAddr", "ResolveUDPAddr", "ResolveIPAddr"},
	}
	// The page agent proves it is the page by asking 127.0.0.1 (see adminProbe).
	loopbackProbe = map[string]map[string]bool{
		"cmd/wa/admin_service.go": {"http.DefaultClient": true, "http.NewRequestWithContext": true},
	}
	schemeRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>%\x60)]*`)
)

func TestNoOutboundNetwork(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files(t, root, false) {
		r := rel(root, f)
		if strings.HasPrefix(r, "scripts/") {
			continue // maintainer tools run by hand; they are not part of wa or wa-snapshot
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		checked++
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			for _, bad := range forbiddenImports {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("%s imports %s: wa makes no outbound connections", r, path)
				}
			}
			if path == "net/http" && !httpFiles[r] {
				t.Errorf("%s imports net/http: only the page's own server files may", r)
			}
			if path == "net" && !httpFiles[r] && !netFiles[r] {
				t.Errorf("%s imports net: only the page's server files and linkkind.go may", r)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				for _, name := range callers[id.Name] {
					if x.Sel.Name == name {
						q := id.Name + "." + name
						if !loopbackProbe[r][q] {
							t.Errorf("%s uses %s: that can reach another machine", r, q)
						}
					}
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(x.Value)
				if err != nil {
					return true
				}
				for _, u := range schemeRE.FindAllString(s, -1) {
					if !allowedURL(u) {
						t.Errorf("%s has a URL literal %q: only 127.0.0.1, bare http(s):// prefixes, the whatsapp:// link, example names and the plist DTD belong in code", r, u)
					}
				}
			}
			return true
		})
	}
	if checked < 20 {
		t.Fatalf("looked at %d source files: the walk is broken", checked)
	}
}

func allowedURL(u string) bool {
	switch {
	case u == "http://" || u == "https://":
		return true // a prefix compared with or added to user text, never dialled
	case strings.HasPrefix(u, "http://127.0.0.1"):
		return true
	case u == "http://www.apple.com/DTDs/PropertyList-1.0.dtd":
		return true // the DOCTYPE of a launchd plist
	case strings.HasPrefix(u, "whatsapp://send?phone="):
		return true // the link that opens a chat in the WhatsApp app: wa builds it, the system opens it
	}
	// Invented links in the demo world and in test data: reserved example names only.
	if i := strings.Index(u, "://"); i > 0 && (u[:i] == "http" || u[:i] == "https") {
		auth := u[i+3:]
		if j := strings.IndexAny(auth, "/?#"); j >= 0 {
			auth = auth[:j]
		}
		return auth == "example.org" || auth == "example.com" || strings.HasSuffix(auth, ".example") ||
			strings.HasSuffix(auth, ".example.org") || strings.HasSuffix(auth, ".example.com")
	}
	return false
}

// The page itself loads nothing from anywhere else and fetches only its own server.
func TestPageTalksOnlyToItsOwnServer(t *testing.T) {
	root := moduleRoot(t)
	dir := filepath.Join(root, "cmd", "wa", "adminpage")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) < 3 {
		t.Fatalf("page files not found in %s: %v", dir, err)
	}
	allowed := map[string]bool{
		"http://www.w3.org/2000/svg": true, // an XML namespace name, not a request
		"whatsapp://send?phone=":     true, // the link that opens a chat in the app
	}
	fetch := regexp.MustCompile(`fetch\(\s*([^,)]*)`)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range schemeRE.FindAllString(string(b), -1) {
			if !allowed[u] {
				t.Errorf("%s mentions %q: the page may not load or link to other sites", e.Name(), u)
			}
		}
		for _, m := range fetch.FindAllStringSubmatch(string(b), -1) {
			if arg := strings.TrimSpace(m[1]); !strings.HasPrefix(arg, "'/") && !strings.HasPrefix(arg, `"/`) {
				t.Errorf("%s calls fetch(%s: only paths on its own server", e.Name(), arg)
			}
		}
	}
}
