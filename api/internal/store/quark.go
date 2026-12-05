package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Quark receipts are independent of the 115 queue.
type QuarkTransfer struct {
	State       string `json:"state"`
	Destination string `json:"destination,omitempty"`
	TaskID      string `json:"-"`
	updated     int64
}

func (s *Store) QuarkTransfer(account, share string) (QuarkTransfer, error) {
	var t QuarkTransfer
	err := s.db.QueryRow("SELECT state, task_id, destination, updated_at FROM quark_transfers WHERE account_key=? AND share_id=?", account, share).Scan(&t.State, &t.TaskID, &t.Destination, &t.updated)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if t.State == "submitting" && time.Since(time.Unix(t.updated, 0)) > time.Minute {
		t.State = "unknown"
	}
	return t, err
}
func (s *Store) ReserveQuarkTransfer(account, share, destination string, retryUnknown bool, repeat bool) (bool, error) {
	result, err := s.db.Exec(`INSERT INTO quark_transfers(account_key,share_id,state,destination,updated_at)
	 VALUES(?,?,'submitting',?,?) ON CONFLICT(account_key,share_id) DO UPDATE SET
	 state='submitting', task_id='', destination=excluded.destination, updated_at=excluded.updated_at WHERE state='failed' OR (? AND state='completed')
	 OR (? AND (state='unknown' OR (state='submitting' AND updated_at < ?)))`, account, share, destination, time.Now().Unix(), repeat, retryUnknown, time.Now().Add(-time.Minute).Unix())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
func (s *Store) UpdateQuarkTransfer(account, share, previous, previousID string, next QuarkTransfer, files []string) error {
	ids, err := json.Marshal(files)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE quark_transfers SET state=?,task_id=?,destination=?,file_ids=?,updated_at=?
	 WHERE account_key=? AND share_id=? AND state=? AND task_id=?`, next.State, next.TaskID, next.Destination, string(ids), time.Now().Unix(), account, share, previous, previousID)
	return err
}

func (s *Store) RunningQuarkShares(account string) ([]string, error) {
	rows, err := s.db.Query("SELECT share_id FROM quark_transfers WHERE account_key=? AND state='running' ORDER BY updated_at", account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var shares []string
	for rows.Next() {
		var share string
		if err := rows.Scan(&share); err != nil {
			return nil, err
		}
		shares = append(shares, share)
	}
	return shares, rows.Err()
}
