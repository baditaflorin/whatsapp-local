package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// October 2026, in the local zone, on top of the small base fixture: chat 1
// and 2 are groups, 3 a person, 4 a broadcast list.
func TestDaily(t *testing.T) {
	dir := fixture(t)
	oct := func(d, h int) string {
		return ftoa(float64(time.Date(2026, 10, d, h, 0, 0, 0, time.Local).Unix() - appleEpoch))
	}
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE) VALUES
			(100, 2, 0, `+oct(1, 12)+`, '222@g.us', 'before the window', 0),
			(101, 3, 0, `+oct(2, 9)+`, '40711111111@s.whatsapp.net', 'hi', 0),
			(102, 3, 1, `+oct(2, 10)+`, NULL, 'hello', 0),
			(103, 1, 0, `+oct(2, 23)+`, '111@g.us', 'group', 0),
			(104, 1, 1, `+oct(4, 12)+`, NULL, 'mine in a group', 0),
			(105, 1, 0, `+oct(4, 13)+`, '111@g.us', NULL, 6),
			(106, 3, 0, `+oct(4, 14)+`, '40711111111@s.whatsapp.net', NULL, 59),
			(107, 4, 1, `+oct(5, 12)+`, NULL, 'to a list', 0)`)
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	since := time.Date(2026, 10, 2, 15, 0, 0, 0, time.Local) // the day counts from its start
	now := time.Date(2026, 10, 6, 8, 0, 0, 0, time.Local)
	got, err := s.Daily(context.Background(), since, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []DayCount{
		{Day: "2026-10-02", Sent: 1, Received: 2, Groups: 1, Direct: 2},
		{Day: "2026-10-03"},
		{Day: "2026-10-04", Sent: 1, Groups: 1},
		{Day: "2026-10-05"},
		{Day: "2026-10-06"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d days, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("day %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	// The same day twice is one row.
	one, err := s.Daily(context.Background(), now, now)
	if err != nil || len(one) != 1 || one[0].Day != "2026-10-06" {
		t.Errorf("one day: %+v, %v", one, err)
	}
}
