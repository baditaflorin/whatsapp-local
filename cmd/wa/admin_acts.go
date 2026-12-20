package main

// The actions of the admin page: POST /api/act/NAME for the seven names in
// adminActs and nothing else. Each one runs an existing wa command in this
// process, through the same adminExec as the reads, and changes only wa's own
// state file (state.json): it never opens WhatsApp or the clipboard, sends,
// lets anyone into a group, refreshes the snapshot or runs SQL. The arguments
// are the ones the MCP tools take (mcpTools), built by the same code, so there
// is one definition of what `done`, `draft edit` and `draft drop` accept; the
// page's actions add only the guards below.
//
// An action is refused unless, in this order: the Host is its own (admin.go),
// the method is POST, Sec-Fetch-Site says same-origin, an Origin that is sent
// is this page's own, the key cookie is right, the X-Wa-Csrf token is right,
// the action is on the list, the body is JSON of at most 8 KiB with only the
// fields that action takes, and no other action is running.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

const (
	adminActPath    = "/api/act"
	adminCSRFPath   = "csrf" // GET /api/csrf
	adminCSRFHeader = "X-Wa-Csrf"
	adminActMaxBody = 8 << 10
	adminTextMax    = 4000 // characters of a draft's text
)

// adminAct is one action: the MCP tool whose arguments and command line it
// uses.
type adminAct struct {
	tool mcpTool
	// listed names a field of the page that is one item of a list argument of
	// the tool: draft_drop's id is one of the tool's ids.
	listed map[string]string
}

// adminActs is every action the page may run, and the only POST it takes.
// Adding one needs the user's say-so and a change to TestAdminActsArePinned.
var adminActs = map[string]adminAct{
	"done":         {tool: adminTool("done")},
	"draft_edit":   {tool: adminTool("draft_edit")},
	"draft_drop":   {tool: adminTool("draft_drop"), listed: map[string]string{"id": "ids"}},
	"draft_opened": {tool: adminOpenedTool},
	"chat_opened":  {tool: adminChatOpenedTool},
	// Accepting or dropping a suggested reply is the person's decision, so these
	// are the page's and the terminal's, never MCP tools (mcpForbidden refuses them).
	"suggest_accept": {tool: adminSuggestTool("accept", "Turns a suggested reply into a draft.")},
	"suggest_drop":   {tool: adminSuggestTool("drop", "Drops a suggested reply.")},
}

// adminSuggestTool is `wa suggest accept|drop ID`: the id is the id of draft edit.
func adminSuggestTool(verb, desc string) mcpTool {
	return mcpTool{name: "suggest_" + verb, cmd: "suggest", verb: []string{verb}, write: true,
		args: []mcpArg{adminToolArg("draft_edit", "id")}, desc: desc + mcpLocalOnly}
}

// adminOpenedTool is `wa draft opened ID`. It is not in mcpTools and
// mcpForbidden refuses it: only the page's click records an opening.
var adminOpenedTool = mcpTool{name: "draft_opened", cmd: "draft", verb: []string{"opened"}, write: true,
	args: []mcpArg{adminToolArg("draft_edit", "id")},
	desc: "Records that a draft was opened in WhatsApp." + mcpLocalOnly}

// adminChatOpenedTool is `wa pace opened CHAT`: the page's Open chat link, and
// the o key for a chat with no draft, ask it before they open the chat, which
// counts a chat with someone who never wrote to you against the pace or
// refuses. It is not in mcpTools and mcpForbidden refuses it. The page cannot
// pass --force.
var adminChatOpenedTool = mcpTool{name: "chat_opened", cmd: "pace", verb: []string{"opened"}, write: true,
	args: []mcpArg{mcpChatPos},
	desc: "Counts a chat opened from the page against the pace." + mcpLocalOnly}

// adminActCommands is every command line an action may run: the command, and
// for draft, pace and suggest the verb. Whatever the table says, nothing else
// runs.
var adminActCommands = map[string]bool{"done": true, "draft edit": true, "draft drop": true, "draft opened": true,
	"pace opened": true, "suggest accept": true, "suggest drop": true}

func adminTool(name string) mcpTool {
	t, ok := mcpFind(name)
	if !ok {
		panic("wa admin: no MCP tool " + name + " for its action")
	}
	return t
}

func adminToolArg(tool, arg string) mcpArg {
	a, ok := adminTool(tool).arg(arg)
	if !ok {
		panic("wa admin: MCP tool " + tool + " has no argument " + arg)
	}
	return a
}

// adminActAllowed is whether argv (the command first) is one of the seven.
func adminActAllowed(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	key := argv[0]
	if (key == "draft" || key == "suggest" || key == "pace") && len(argv) > 1 {
		key += " " + argv[1]
	}
	return adminActCommands[key]
}

// adminActIn is everything the body of an action may hold. A field that is
// not there is nil; a field the action does not take is refused.
type adminActIn struct {
	Chat   *string `json:"chat"`
	Snooze *string `json:"snooze"`
	Undo   *bool   `json:"undo"`
	ID     *int    `json:"id"`
	Text   *string `json:"text"`
}

// field is one value that was sent, by the name the page uses.
type adminActField struct {
	name string
	val  any
}

func (in adminActIn) fields() []adminActField {
	var out []adminActField
	if in.Chat != nil {
		out = append(out, adminActField{"chat", *in.Chat})
	}
	if in.Snooze != nil {
		out = append(out, adminActField{"snooze", *in.Snooze})
	}
	if in.Text != nil {
		out = append(out, adminActField{"text", *in.Text})
	}
	if in.ID != nil {
		out = append(out, adminActField{"id", json.Number(strconv.Itoa(*in.ID))})
	}
	if in.Undo != nil {
		out = append(out, adminActField{"undo", *in.Undo})
	}
	return out
}

// adminActCheck is the limit on a value, by field: a text is a draft (up to
// adminTextMax characters, any lines, no NUL); anything else is one short line,
// like the reads (adminLine).
func adminActCheck(name string, v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if name == "text" {
		if utf8.RuneCountInString(s) > adminTextMax || strings.ContainsRune(s, 0) {
			return fmt.Errorf("%w: text is at most %d characters and has no NUL", errUsage, adminTextMax)
		}
		return nil
	}
	return adminLine(name, s)
}

// argv is the command and its arguments for a body: the tool's own argv
// (positional values that start with "-" come after "--", flag values are
// taken whole), so a chat, a snooze or a text that starts with "-" is a value
// and never a flag.
func (act adminAct) argv(in adminActIn) ([]string, error) {
	vals := map[string]any{}
	var takes []string
	for _, a := range act.tool.args {
		listed := false
		for _, to := range act.listed {
			listed = listed || to == a.name
		}
		if !listed {
			takes = append(takes, a.name)
		}
	}
	for f := range act.listed {
		takes = append(takes, f)
	}
	for _, f := range in.fields() {
		arg, v := f.name, f.val
		if to, ok := act.listed[f.name]; ok {
			arg, v = to, []any{f.val}
		} else if _, ok := act.tool.arg(f.name); !ok {
			return nil, fmt.Errorf("%w: this action does not take that field (it takes: %s)", errUsage, strings.Join(takes, ", "))
		}
		if err := adminActCheck(f.name, f.val); err != nil {
			return nil, err
		}
		vals[arg] = v
	}
	argv, err := act.tool.argv(vals)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errUsage, err)
	}
	return append([]string{act.tool.cmd}, argv...), nil
}

// adminCSRF is the token the page sends in X-Wa-Csrf: a keyed hash of a fixed
// label, so that it can be read by the page (the cookie holding the key is
// HttpOnly) without being the key.
func adminCSRF(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("wa-admin-csrf:v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *adminServer) csrfOK(r *http.Request) bool {
	got := r.Header.Values(adminCSRFHeader)
	return len(got) == 1 && subtle.ConstantTimeCompare([]byte(got[0]), []byte(adminCSRF(a.token))) == 1
}

// adminIsActPath is whether a path belongs to the actions.
func adminIsActPath(p string) bool {
	return p == adminActPath || strings.HasPrefix(p, adminActPath+"/")
}

// adminSiteOK is the Sec-Fetch-Site rule. A page that asks to read may come
// from the page itself or the address bar; an action only from the page.
func adminSiteOK(r *http.Request) bool {
	sites := r.Header.Values("Sec-Fetch-Site")
	if r.Method == http.MethodPost {
		return len(sites) == 1 && sites[0] == "same-origin"
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

// adminOriginOK is the Origin rule for an action: absent is fine (the
// Sec-Fetch-Site rule has spoken), present means this page's own origin.
func adminOriginOK(r *http.Request) bool {
	switch o := r.Header.Values("Origin"); len(o) {
	case 0:
		return true
	case 1:
		return o[0] == "http://"+r.Host
	}
	return false
}

func adminIsJSON(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && mt == "application/json"
}

func adminActError(w http.ResponseWriter, status int, msg string) {
	adminJSON(w, status, map[string]string{"error": msg})
}

// serveAct runs one action. r is a POST to /api/act[/NAME] that has passed the
// Host, method, Sec-Fetch-Site and Origin rules and carries the key cookie.
func (a *adminServer) serveAct(w http.ResponseWriter, r *http.Request) {
	if !a.csrfOK(r) {
		adminActError(w, http.StatusForbidden, "the page's action token is missing or wrong: reload the page")
		return
	}
	act, ok := adminActs[strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, adminActPath), "/")]
	if !ok {
		adminActError(w, http.StatusNotFound, "no such action")
		return
	}
	if !adminIsJSON(r.Header.Get("Content-Type")) {
		adminActError(w, http.StatusUnsupportedMediaType, "an action takes application/json")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminActMaxBody))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		adminActError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("an action's body is at most %d KiB", adminActMaxBody>>10))
		return
	}
	if err != nil {
		adminActError(w, http.StatusBadRequest, "the body could not be read")
		return
	}
	// One JSON object, only the fields an action can have, nothing after it.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var in adminActIn
	if err := dec.Decode(&in); err != nil {
		adminActError(w, http.StatusBadRequest, "the body must be one JSON object with only the fields an action takes")
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		adminActError(w, http.StatusBadRequest, "the body must be one JSON object and nothing after it")
		return
	}
	argv, err := act.argv(in)
	if err != nil {
		adminActError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !adminActAllowed(argv) {
		adminActError(w, http.StatusForbidden, "that command is not one of the page's actions")
		return
	}
	// One action at a time: two changes to the state file never overlap.
	select {
	case a.act <- struct{}{}:
		defer func() { <-a.act }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), adminTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := adminExec(ctx, argv, &buf); err != nil {
		status := http.StatusUnprocessableEntity
		var amb *store.AmbiguousError
		switch {
		case errors.Is(err, errUsage), errors.As(err, &amb):
			status = http.StatusBadRequest
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		adminActError(w, status, err.Error())
		return
	}
	adminJSON(w, http.StatusOK, map[string]any{"ok": true, "output": strings.TrimSpace(buf.String())})
}
