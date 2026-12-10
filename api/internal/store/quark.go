package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mediahub/internal/download"
	"mediahub/internal/organize"
	"mediahub/internal/quark"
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

type quarkTransferReference struct {
	download.Reference
	InboxID string `json:"inboxId"`
}

func (s *Store) ReserveQuarkTransfer(account, share, destination, inboxID string, retryUnknown bool, repeat bool, ref download.Reference) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO quark_transfers(account_key,share_id,state,destination,updated_at)
	 VALUES(?,?,'submitting',?,?) ON CONFLICT(account_key,share_id) DO UPDATE SET
	 state='submitting', task_id='', destination=excluded.destination, updated_at=excluded.updated_at WHERE state='failed' OR (? AND state='completed')
	 OR (? AND (state='unknown' OR (state='submitting' AND updated_at < ?)))`, account, share, destination, time.Now().Unix(), repeat, retryUnknown, time.Now().Add(-time.Minute).Unix())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	raw, err := json.Marshal(quarkTransferReference{Reference: ref, InboxID: inboxID})
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(`INSERT INTO quark_transfer_references(account_key,share_id,data) VALUES(?,?,?) ON CONFLICT(account_key,share_id) DO UPDATE SET data=excluded.data`, account, share, string(raw)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
func (s *Store) UpdateQuarkTransfer(account, share, previous, previousID string, next QuarkTransfer, files []string) error {
	ids, err := json.Marshal(files)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE quark_transfers SET state=?,task_id=?,destination=?,file_ids=?,updated_at=?
	 WHERE account_key=? AND share_id=? AND state=? AND task_id=?`, next.State, next.TaskID, next.Destination, string(ids), time.Now().Unix(), account, share, previous, previousID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 && next.State == "completed" {
		var raw []byte
		err = tx.QueryRow(`SELECT data FROM quark_transfer_references WHERE account_key=? AND share_id=?`, account, share).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			var ref quarkTransferReference
			if err = json.Unmarshal(raw, &ref); err != nil {
				return err
			}
			if err = recordTransferredTV(tx, ref.Reference, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
			isSearch := ref.Source == "media_search" || ref.Source == "search"
			if isSearch && organize.KnownTransferMedia(ref.Media) && quark.ValidID(ref.InboxID) && ref.InboxID != "0" && len(files) > 0 && next.TaskID != "" {
				media, err := json.Marshal(ref.Media)
				if err != nil {
					return err
				}
				if _, err = tx.Exec(`INSERT INTO quark_saved_items(account_key,task_id,inbox_id,file_ids,media) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, account, next.TaskID, ref.InboxID, string(ids), string(media)); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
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

// Preserve completed receipts across repeated transfers of the same share.
func (s *Store) QuarkSavedItems(account, inboxID string) ([]organize.TransferReceipt, error) {
	key, ok := strings.CutPrefix(account, "quark:")
	if !ok || key == "" || inboxID == "" || inboxID == "0" {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT file_ids,media FROM quark_saved_items WHERE account_key=? AND inbox_id=?`, key, inboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []organize.TransferReceipt
	for rows.Next() {
		var rawIDs, rawMedia []byte
		var receipt organize.TransferReceipt
		if err = rows.Scan(&rawIDs, &rawMedia); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(rawIDs, &receipt.IDs); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(rawMedia, &receipt.Media); err != nil {
			return nil, err
		}
		result = append(result, receipt)
	}
	return result, rows.Err()
}
