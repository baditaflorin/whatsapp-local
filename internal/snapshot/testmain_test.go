package snapshot

import (
	"os"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/testenv"
)

// Tests never see the developer's own HOME, snapshot or state file.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
