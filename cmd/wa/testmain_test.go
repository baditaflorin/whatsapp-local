package main

import (
	"os"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/testenv"
)

// realPace is wa's pace as shipped.
var realPace = drafts.DefaultPace

// Tests never see the developer's own HOME, snapshot or state file. They also
// start with no pace limits, so that a test that opens many chats in a second
// is not about the pace; the pace tests turn the real limits on (withPace).
func TestMain(m *testing.M) {
	drafts.DefaultPace = drafts.PaceLimits{}
	os.Exit(testenv.Run(m))
}
