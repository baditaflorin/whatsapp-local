// Package paths holds the fixed locations whatsapp-local reads and writes.
package paths

import (
	"os"
	"path/filepath"
)

// AgentLabel is the launchd label of the snapshot job.
const AgentLabel = "com.baditaflorin.whatsapp-local.snapshot"

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// DefaultSource is WhatsApp Desktop's shared group container, where
// ChatStorage.sqlite and ContactsV2.sqlite live. macOS protects it: only a
// program with Full Disk Access can list it.
func DefaultSource() string {
	return filepath.Join(home(), "Library", "Group Containers", "group.net.whatsapp.WhatsApp.shared")
}

// DefaultSnapshotDir is where wa-snapshot writes its copies and wa reads
// them. WA_SNAPSHOT_DIR overrides it.
func DefaultSnapshotDir() string {
	if d := os.Getenv("WA_SNAPSHOT_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), "Library", "Application Support", "whatsapp-local", "snapshot")
}
