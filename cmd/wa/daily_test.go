package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDailyCommand(t *testing.T) {
	s := requestsStore(t)
	run := func(o opts, pos ...string) (string, error) {
		since, err := parseWhen(o.since)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		err = commands["daily"].run(context.Background(), &b, s, "", pos, o, since, time.Time{})
		return b.String(), err
	}
	type days struct {
		Since string `json:"since"`
		Days  []struct {
			Day      string `json:"day"`
			Sent     int64  `json:"sent"`
			Received int64  `json:"received"`
		} `json:"days"`
	}
	out, err := run(opts{json: true})
	if err != nil {
		t.Fatal(err)
	}
	var got days
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	today := time.Now().Format("2006-01-02")
	if len(got.Days) != 31 || got.Days[30].Day != today || got.Since != time.Now().AddDate(0, 0, -30).Format("2006-01-02") {
		t.Fatalf("30 days back is 31 days ending today (%s): %d days from %s to %s", today, len(got.Days), got.Since, got.Days[len(got.Days)-1].Day)
	}
	var sent, received int64
	for _, d := range got.Days {
		sent, received = sent+d.Sent, received+d.Received
	}
	if sent == 0 || received == 0 {
		t.Errorf("the fixture has messages of both kinds: %d sent, %d received", sent, received)
	}

	// --since moves the window; the text form heads with the totals.
	out, err = run(opts{json: true, since: "5d"})
	if err != nil {
		t.Fatal(err)
	}
	var short days
	if err := json.Unmarshal([]byte(out), &short); err != nil || len(short.Days) != 6 {
		t.Errorf("5d should be 6 days: %d, %v", len(short.Days), err)
	}
	out, err = run(opts{})
	if err != nil || !strings.Contains(out, "31 days since") || !strings.Contains(out, "DAY") || !strings.Contains(out, today) {
		t.Errorf("text form: %v\n%s", err, out)
	}
	if _, err := run(opts{}, "extra"); !errors.Is(err, errUsage) {
		t.Errorf("a positional argument is a usage error: %v", err)
	}
}
