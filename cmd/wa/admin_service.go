package main

// wa admin install: keep the page running, so that it is one click away and
// the notices (notify.go) happen without a terminal. It is one more launchd
// agent next to the snapshot job: it runs `wa admin --service`, on 127.0.0.1
// only, with the same key file and the same read-only routes. The log of the
// agent never holds the key: in service mode wa prints no link.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
)

const adminLabel = "com.baditaflorin.whatsapp-local.admin"

// adminProbeParam asks the page for a proof that it holds a key, without the
// key crossing the connection: the answer is a keyed hash of the nonce.
const adminProbeParam = "probe"

var adminNonceRE = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

// adminInstallTries is how many times (200 ms apart) wa admin install asks the new
// agent whether it answers; tests lower it.
var adminInstallTries = 25

func adminProof(token, nonce string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("wa-admin-proof:" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

// adminProbe is whether what answers on the port is the page of this key.
// Tests replace it.
var adminProbe = func(ctx context.Context, port int, token string) bool {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return false
	}
	nonce := hex.EncodeToString(raw)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/?%s=%s", port, adminProbeParam, nonce), nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent && hmac.Equal([]byte(resp.Header.Get("X-Wa-Proof")), []byte(adminProof(token, nonce)))
}

// adminBinary is the wa the agent runs: the installed one, else this one.
func adminBinary() string {
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, ".local", "bin", "wa"); fileExists(p) {
			return p
		}
	}
	if p, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return "wa"
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func adminLogPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, "Library", "Logs", "whatsapp-local", "admin.log")
}

// adminPlist is the launchd agent of the always-on page. A port that is busy
// ends the program, and launchd tries again a minute later.
func adminPlist(bin string, port int, quiet bool) string {
	args := []string{bin, "admin", "--service", "--port", strconv.Itoa(port)}
	if quiet {
		args = append(args, "--quiet")
	}
	list := ""
	for _, a := range args {
		list += "\t\t<string>" + xmlEscape(a) + "</string>\n"
	}
	// ProcessType is Standard, not Background: this agent answers a page that a
	// person is waiting on. Under Background and a busy Mac (load about 16) the
	// same six page calls took 10 to 60 s and one timed out; at normal priority
	// they took 3 s. The snapshot agent stays Background: nobody waits on it.
	log := xmlEscape(adminLogPath())
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by wa admin install; wa admin uninstall removes it. -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + adminLabel + `</string>
	<key>ProgramArguments</key>
	<array>
` + list + `	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>60</integer>
	<key>ProcessType</key>
	<string>Standard</string>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
</dict>
</plist>
`
}

func adminInstall(ctx context.Context, w io.Writer, o opts) error {
	if o.port < 0 || o.port > 65535 {
		return fmt.Errorf("%w: --port is a number from 1 to 65535", errUsage)
	}
	port := or(o.port, adminDefaultPort)
	token, err := adminToken(filepath.Dir(drafts.DefaultPath()))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(adminLogPath()), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		return err
	}
	path := agentPlistPath(adminLabel)
	if err := writePlist(ctx, path, adminPlist(adminBinary(), port, o.quiet)); err != nil {
		return err
	}
	if err := reloadAgent(ctx, adminLabel, path); err != nil {
		return err
	}
	for i := 0; i < adminInstallTries; i++ {
		if adminProbe(ctx, port, token) {
			fmt.Fprintf(w, "the page is always on at http://127.0.0.1:%d/ (wa admin opens it with your key; bookmark it after that)\n", port)
			if o.quiet {
				fmt.Fprintln(w, "no desktop notices (--quiet)")
			} else {
				fmt.Fprintf(w, "desktop notices: counts only, %02d:00 to %02d:00 (wa admin install --quiet leaves them out; wa notify --dry-run shows what would be said)\n", notifyFrom, notifyTo)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("the agent is loaded but port %d does not answer: see %s", port, adminLogPath())
}

func adminUninstall(ctx context.Context, w io.Writer) error {
	path := agentPlistPath(adminLabel)
	launchctl(ctx, "bootout", agentTarget(adminLabel))
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Fprintln(w, "the always-on page is off; wa admin still starts it by hand (your key file stays)")
	return nil
}

// adminChecks are the page's lines of wa doctor: the key file, and the
// always-on agent if there is one.
func adminChecks(ctx context.Context, stateDir string) []check {
	var cs []check
	keyPath := filepath.Join(stateDir, adminTokenFile)
	token := ""
	switch fi, err := os.Stat(keyPath); {
	case os.IsNotExist(err):
		cs = append(cs, check{"admin key", checkOK, "made the first time you run wa admin", ""})
	case err != nil:
		cs = append(cs, check{"admin key", checkFail, oneLine(err.Error(), 100), ""})
	case fi.Mode().Perm()&0o077 != 0:
		cs = append(cs, check{"admin key", checkWarn, fmt.Sprintf("mode %04o: others on this Mac could open your page", fi.Mode().Perm()), "chmod 600 " + keyPath})
	default:
		cs = append(cs, check{"admin key", checkOK, "private to you", ""})
		if b, err := os.ReadFile(keyPath); err == nil {
			token = string(b)
			for len(token) > 0 && (token[len(token)-1] == '\n' || token[len(token)-1] == ' ') {
				token = token[:len(token)-1]
			}
		}
	}

	text, err := os.ReadFile(agentPlistPath(adminLabel))
	if err != nil {
		return append(cs, check{"page", checkOK, "starts when you run wa admin; wa admin install keeps it on", ""})
	}
	port := adminDefaultPort
	prog := plistProgram(string(text))
	for i := 0; i+1 < len(prog); i++ {
		if prog[i] == "--port" {
			if n, err := strconv.Atoi(prog[i+1]); err == nil && n > 0 && n < 65536 {
				port = n
			}
		}
	}
	agent := agentStatus(ctx, adminLabel)
	switch {
	case !agent.Loaded:
		cs = append(cs, check{"page", checkWarn, "the always-on agent is installed but not loaded", "wa admin install"})
	case token == "":
		cs = append(cs, check{"page", checkWarn, "the always-on agent is loaded; its key could not be read to ask it", ""})
	case !adminProbe(ctx, port, token):
		cs = append(cs, check{"page", checkWarn, fmt.Sprintf("the always-on agent is loaded but port %d does not answer", port), "see " + adminLogPath()})
	default:
		cs = append(cs, check{"page", checkOK, fmt.Sprintf("always on at http://127.0.0.1:%d/", port), ""})
		if c, ok := staleAgentCheck(ctx, agent.Pid, prog); ok {
			cs = append(cs, c)
		}
	}
	return cs
}

// staleAgentCheck says whether the always-on page runs the wa that is installed
// now: a running agent keeps the file it started with, so a wa installed after
// it began is not the one that answers. It compares when the agent began with
// when the program file was last replaced; it knows nothing else (no version
// is asked of the agent, and nothing is run). ok is false when it cannot tell.
func staleAgentCheck(ctx context.Context, pid int, prog []string) (check, bool) {
	if pid <= 0 || len(prog) == 0 {
		return check{}, false
	}
	fi, err := os.Stat(prog[0])
	if err != nil {
		return check{}, false
	}
	began, err := processStart(ctx, pid)
	if err != nil {
		return check{}, false
	}
	if fi.ModTime().After(began.Add(2 * time.Second)) {
		return check{"page agent", checkWarn, fmt.Sprintf("it began %s; the wa it runs from was replaced %s later, so the page is still the older one",
			began.Format("Mon 15:04"), ageText(fi.ModTime().Sub(began))), "wa admin install"}, true
	}
	return check{"page agent", checkOK, "began " + began.Format("Mon 15:04") + ", after the wa it runs from was last replaced", ""}, true
}
