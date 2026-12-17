package models

import (
	"database/sql"
	"errors"
	"time"
)

// CallSignalMaxBytes caps one renegotiation message (an SDP offer or answer).
const CallSignalMaxBytes = 64 << 10

// ErrCallSignalInvalid is returned for an unknown kind or an empty or oversized payload.
var ErrCallSignalInvalid = errors.New("invalid call signal")

// CallSignal carries a mid-call renegotiation message between the two people in a
// one-to-one call: a new offer or answer after the network changes (ICE restart), or a
// request from the callee asking the caller to restart.
type CallSignal struct {
	ID        int64     `json:"id"`
	CallID    string    `json:"call_id"`
	SenderID  int       `json:"sender_id"`
	Kind      string    `json:"kind"`
	Payload   string    `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
}

func AddCallSignal(db *sql.DB, callID string, senderID int, kind, payload string) (int64, error) {
	switch kind {
	case "offer", "answer", "restart":
	default:
		return 0, ErrCallSignalInvalid
	}
	if payload == "" || len(payload) > CallSignalMaxBytes {
		return 0, ErrCallSignalInvalid
	}
	result, err := db.Exec(`INSERT INTO call_signals (call_id, sender_id, kind, payload, created_at) VALUES (?, ?, ?, ?, NOW())`,
		callID, senderID, kind, payload)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// ListCallSignals returns the other person's signals after sinceID. Like candidates, it
// repeats the last few seconds so a row committed late is never skipped; clients ignore
// ids they have already handled.
func ListCallSignals(db *sql.DB, callID string, recipientID int, sinceID int64) ([]CallSignal, error) {
	if sinceID < 0 {
		sinceID = 0
	}
	rows, err := db.Query(`
		SELECT id, call_id, sender_id, kind, payload, created_at
		FROM call_signals
		WHERE call_id = ? AND sender_id <> ? AND (id > ? OR created_at >= (NOW() - INTERVAL 3 SECOND))
		ORDER BY id ASC
		LIMIT 100
	`, callID, recipientID, sinceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]CallSignal, 0)
	for rows.Next() {
		var s CallSignal
		if err := rows.Scan(&s.ID, &s.CallID, &s.SenderID, &s.Kind, &s.Payload, &s.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return items, rows.Err()
}
