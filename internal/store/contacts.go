package store

import (
	"context"
	"errors"
	"time"
)

// Written is how many messages each side wrote in your direct chats with
// one person.
type Written struct {
	Mine   int64 `json:"mine"`   // you wrote
	Theirs int64 `json:"theirs"` // they wrote
}

// WrittenCounts counts, per person, the messages written in your direct
// chats since a date, each side apart, keyed by canonical JID: a chat under
// a person's @lid and one under their number count together. Group events,
// system notices and call entries are not messages, and chats WhatsApp marks
// removed or hidden are left out, as in Waiting. A person with no message
// since the date has no entry.
func (s *Store) WrittenCounts(ctx context.Context, since time.Time) (map[string]Written, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZMESSAGEDATE") {
		return nil, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT coalesce(a.canon, cs.ZCONTACTJID),
			sum(CASE WHEN coalesce(m.ZISFROMME, 0) <> 0 THEN 1 ELSE 0 END),
			sum(CASE WHEN coalesce(m.ZISFROMME, 0) = 0 THEN 1 ELSE 0 END)
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID
		WHERE (cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid')
			AND m.ZMESSAGEDATE >= ? AND `+s.writtenCond("m")+s.liveChat("cs")+`
		GROUP BY 1`, toApple(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Written{}
	for rows.Next() {
		var jid string
		var w Written
		if err := rows.Scan(&jid, &w.Mine, &w.Theirs); err != nil {
			return nil, err
		}
		out[jid] = w
	}
	return out, rows.Err()
}
