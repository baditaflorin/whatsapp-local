package main

import (
	"context"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// command is a wa subcommand that lives in its own file and registers itself
// from an init function, so new commands do not all edit run's switch:
//
//	func init() {
//		commands["seen"] = command{usage: "  wa seen ...  what it does\n", run: runSeen}
//	}
type command struct {
	// usage is the command's lines in `wa help`, each starting with two
	// spaces and ending in a newline, like the lines of usage in main.go.
	usage string
	// noStore commands run before the snapshot is opened; s is nil.
	noStore bool
	run     func(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error
}

var commands = map[string]command{}

// helpText is usage with every registered command's lines, by name.
func helpText() string {
	if len(commands) == 0 {
		return usage
	}
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("\n More:\n")
	for _, n := range names {
		b.WriteString(commands[n].usage)
	}
	// Before the closing paragraph about dates and chats.
	i := strings.Index(usage, "\nD is a date")
	if i < 0 {
		return usage + b.String()
	}
	return usage[:i] + b.String() + usage[i:]
}
