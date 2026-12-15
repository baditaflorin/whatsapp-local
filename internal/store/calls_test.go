package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// callFixture is attentionFixture with calls (message type 59, the call log)
// as the latest entry of three direct chats:
//   - Cristi: you asked something, then he called and you missed it;
//   - Radu: he asked you to call, then you called him;
//   - Apel: nothing but a missed call.
func callFixture(t *testing.T) string {
	t.Helper()
	dir := attentionFixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(11, '40733333333@s.whatsapp.net', 'Cristi', `+ftoa(day(22))+`, 0, 0),
			(12, '40777777777@s.whatsapp.net', 'Radu', `+ftoa(day(22))+`, 0, 0),
			(13, '40788888889@s.whatsapp.net', 'Apel', `+ftoa(day(22))+`, 0, 0)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(50, 11, 1, `+ftoa(day(20))+`, NULL, 'Ai primit oferta?', 0, NULL),
			(51, 11, 0, `+ftoa(day(22))+`, '40733333333@s.whatsapp.net', NULL, 59, NULL),
			(52, 12, 0, `+ftoa(day(21))+`, '40777777777@s.whatsapp.net', 'Sun-ma maine', 0, NULL),
			(53, 12, 1, `+ftoa(day(22))+`, NULL, NULL, 59, NULL),
			(54, 13, 0, `+ftoa(day(22))+`, '40788888889@s.whatsapp.net', NULL, 59, NULL)`,
	)
	return dir
}

func TestCallsAreNotWritten(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, callFixture(t))
	names := func(ws []Waiting) string {
		var out []string
		for _, w := range ws {
			out = append(out, w.Chat.Name+":"+w.Last.Text)
		}
		return strings.Join(out, " | ")
	}

	owe, err := s.Waiting(ctx, WaitFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// Radu's call is yours, so his message is still the last one written;
	// Cristi's missed call is not a message, so Cristi is not owed; Apel has
	// no written message at all.
	if got, want := names(owe), "Ana Pop:salut @40700000000 | Radu:Sun-ma maine"; got != want {
		t.Fatalf("owe = %q, want %q", got, want)
	}
	fu, err := s.Waiting(ctx, WaitFilter{FromMe: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(fu), "Cristi:Ai primit oferta? | Mihai:Ai primit pretul? | Bogdan Ionescu:Spune-mi pana vineri"; got != want {
		t.Fatalf("followup = %q, want %q", got, want)
	}

	asks, err := s.Inbox(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	waits := map[string]bool{}
	for _, a := range asks {
		waits[a.Chat.Name] = true
	}
	if !waits["Radu"] || waits["Cristi"] || waits["Apel"] {
		t.Fatalf("inbox chats = %v, want Radu and not Cristi or Apel", waits)
	}
}
