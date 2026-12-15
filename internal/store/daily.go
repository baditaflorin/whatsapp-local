package store

import (
	"context"
	"errors"
	"time"
)

// DayCount is what was written on one local day in your person and group
// chats: group events, system notices, calls, broadcasts, channels and status
// updates are not messages here (see notWritten).
type DayCount struct {
	Day      string `json:"day"`      // 2026-12-13, in local time
	Sent     int64  `json:"sent"`     // yours
	Received int64  `json:"received"` // other people's
	Groups   int64  `json:"groups"`   // of both, in groups
	Direct   int64  `json:"direct"`   // of both, in direct chats
}

// Daily counts the written messages of each local day from the day of since
// to the day of now, oldest first, with a zero row for a day nobody wrote on.
func (s *Store) Daily(ctx context.Context, since, now time.Time) ([]DayCount, error) {
	if !s.has("main.ZWAMESSAGE", "ZCHATSESSION") || !s.has("main.ZWAMESSAGE", "ZISFROMME") {
		return nil, errors.New("this snapshot has no ZWAMESSAGE table")
	}
	since, now = since.In(time.Local), now.In(time.Local)
	first := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.Local)
	rows, err := s.conn.QueryContext(ctx, `SELECT date(m.ZMESSAGEDATE + 978307200, 'unixepoch', 'localtime'),
			sum(coalesce(m.ZISFROMME, 0) = 1), sum(coalesce(m.ZISFROMME, 0) = 0),
			sum(cs.ZCONTACTJID LIKE '%@g.us'), sum(cs.ZCONTACTJID NOT LIKE '%@g.us')
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		WHERE `+s.written()+` AND m.ZMESSAGEDATE >= ?
			AND (cs.ZCONTACTJID LIKE '%@g.us' OR cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid')
		GROUP BY 1`, toApple(first))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byDay := map[string]DayCount{}
	for rows.Next() {
		var c DayCount
		if err := rows.Scan(&c.Day, &c.Sent, &c.Received, &c.Groups, &c.Direct); err != nil {
			return nil, err
		}
		byDay[c.Day] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []DayCount
	for d := first; !d.After(now); d = d.AddDate(0, 0, 1) {
		day := d.Format("2006-01-02")
		c, ok := byDay[day]
		if !ok {
			c = DayCount{Day: day}
		}
		out = append(out, c)
	}
	return out, nil
}
