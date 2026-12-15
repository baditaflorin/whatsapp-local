// Command wa-snapshot copies WhatsApp Desktop's local databases into a
// private snapshot directory that wa reads.
//
// It is the only part of whatsapp-local that needs Full Disk Access, it
// never writes to WhatsApp's container, and it is meant to be started by
// launchd (`wa refresh` asks launchd to run it), because macOS grants the
// access to the program launchd starts, not to a shell that runs it.
// Rebuilding it changes its code signature and voids the grant, so keep it
// small and change it rarely.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

// version is set by hand, not by the build: install.sh keeps the installed
// binary (and with it the Full Disk Access grant) while this stays the same.
const version = "0.2.0"

func main() {
	src := flag.String("src", paths.DefaultSource(), "WhatsApp group container to read")
	dst := flag.String("dst", paths.DefaultSnapshotDir(), "snapshot directory to write")
	only := flag.String("only", "", "comma-separated database file names (default: "+strings.Join(snapshot.DefaultOnly, ",")+"); key stores are always refused")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	var names []string
	for _, n := range strings.Split(*only, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	m, err := snapshot.Run(ctx, snapshot.Options{SourceDir: *src, DestDir: *dst, Only: names})
	stamp := time.Now().Format(time.RFC3339)
	if err != nil {
		snapshot.RecordError(*dst, err)
		fmt.Fprintf(os.Stderr, "%s wa-snapshot %s: %v\n", stamp, version, err)
		os.Exit(1)
	}
	for _, f := range m.Files {
		fmt.Fprintf(os.Stderr, "%s wa-snapshot %s: %s %d bytes in %d ms\n", stamp, version, f.Name, f.Bytes, f.DurationMS)
	}
}
