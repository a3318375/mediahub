package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mediahub/internal/download"
	"mediahub/internal/mediaoutput"
	"mediahub/internal/organize"
	"mediahub/internal/pan115"
	"strings"
	"time"
)

func organizeID() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func (s *Store) SimpleOrganizeRule() (organize.Rule, error) {
	return s.simpleRule(false)
}
func (s *Store) QuarkOrganizeRule() (organize.Rule, error) { return s.simpleRule(true) }
func (s *Store) simpleRule(isQuark bool) (organize.Rule, error) {
	var raw string
	var r organize.Rule
	e := s.db.QueryRow(`SELECT data FROM organize_rules WHERE json_extract(data,'$.simple')=1 AND (COALESCE(json_extract(data,'$.accountId'),'') LIKE 'quark:%')=? LIMIT 1`, isQuark).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return r, organize.ErrNotFound
	}
	if e == nil {
		e = json.Unmarshal([]byte(raw), &r)
	}
	return r, e
}
func (s *Store) DownloadLibrary() (download.LibraryConfig, error) {
	values, _, err := s.ReadSettings("115")
	if err != nil {
		return download.LibraryConfig{}, err
	}
	root, _ := values["115.downloadDirectory"].(string)
	if root = strings.TrimSpace(root); root != "" {
		cookie, err := s.ReadSecret("115", "115.cookie")
		if err != nil {
			return download.LibraryConfig{}, err
		}
		account, err := pan115.AccountID(cookie)
		return download.LibraryConfig{AccountID: account, SourceID: root}, err
	}
	rule, err := s.SimpleOrganizeRule()
	if errors.Is(err, organize.ErrNotFound) {
		return download.LibraryConfig{}, nil
	}
	return download.LibraryConfig{AccountID: rule.AccountID, SourceID: rule.SourceID}, err
}

func (s *Store) OrganizeRules() ([]organize.Rule, error) {
	rows, e := s.db.Query(`SELECT data FROM organize_rules ORDER BY id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []organize.Rule{}
	for rows.Next() {
		var raw string
		var r organize.Rule
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(raw), &r); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *Store) OrganizeRule(id string) (organize.Rule, error) {
	var raw string
	var r organize.Rule
	e := s.db.QueryRow(`SELECT data FROM organize_rules WHERE id=?`, id).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return r, organize.ErrNotFound
	}
	if e == nil {
		e = json.Unmarshal([]byte(raw), &r)
	}
	return r, e
}
func (s *Store) SaveOrganizeRule(r organize.Rule) (organize.Rule, error) {
	creating := r.ID == ""
	if e := organize.ValidateRule(r); e != nil {
		return r, e
	}
	rules, e := s.OrganizeRules()
	if e != nil {
		return r, e
	}
	if r.ID == "" {
		if len(rules) >= 50 {
			return r, fmt.Errorf("整理规则最多 50 条")
		}
		r.ID = organizeID()
		r.Version = 1
	} else {
		old, e := s.OrganizeRule(r.ID)
		if e != nil {
			return r, e
		}
		r.Version = old.Version + 1
	}
	raw, e := json.Marshal(r)
	if e == nil {
		if creating {
			_, e = s.db.Exec(`INSERT INTO organize_rules(id,data) VALUES(?,?)`, r.ID, string(raw))
		} else {
			var result sql.Result
			result, e = s.db.Exec(`UPDATE organize_rules SET data=? WHERE id=? AND json_extract(data,'$.version')=?`, string(raw), r.ID, r.Version-1)
			if e == nil {
				n, err := result.RowsAffected()
				e = err
				if e == nil && n != 1 {
					e = organize.ErrConflict
				}
			}
		}
	}
	return r, e
}
func (s *Store) CreateOrganizePlan(p organize.Plan) (organize.Plan, error) {
	defer s.NotifyProcessing()
	p.ID = organizeID()
	p.Revision = 1
	p.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	p.UpdatedAt = p.CreatedAt
	raw, e := json.Marshal(p)
	if e != nil {
		return p, e
	}
	var date any
	if p.RunDate != "" {
		date = p.RunDate
	}
	_, e = s.db.Exec(`INSERT INTO organize_plans(id,rule_id,run_date,state,data) VALUES(?,?,?,?,?)`, p.ID, p.Rule.ID, date, p.State, string(raw))
	return p, e
}
func scanOrganize(row interface{ Scan(...any) error }) (organize.Plan, error) {
	var p organize.Plan
	var raw string
	e := row.Scan(&raw, &p.Revision)
	if errors.Is(e, sql.ErrNoRows) {
		return p, organize.ErrNotFound
	}
	revision := p.Revision
	if e == nil {
		e = json.Unmarshal([]byte(raw), &p)
	}
	p.Revision = revision
	return p, e
}
func (s *Store) OrganizePlan(id string) (organize.Plan, error) {
	return scanOrganize(s.db.QueryRow(`SELECT data,revision FROM organize_plans WHERE id=?`, id))
}
func (s *Store) OrganizePlans(active bool) ([]organize.Plan, error) {
	query := `SELECT data,revision FROM organize_plans`
	if active {
		query += ` WHERE state='running'`
	}
	query += ` ORDER BY rowid DESC LIMIT 100`
	return s.readPlans(query)
}
func (s *Store) InterruptedInstalls(rule string) ([]organize.Plan, error) {
	return s.readPlans(`SELECT data,revision FROM organize_plans WHERE rule_id=? AND state='paused' AND EXISTS (
        SELECT 1 FROM json_each(data,'$.actions') WHERE json_extract(value,'$.state')='installing'
    ) ORDER BY rowid`, rule)
}
func (s *Store) readPlans(query string, args ...any) ([]organize.Plan, error) {
	rows, e := s.db.Query(query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []organize.Plan{}
	for rows.Next() {
		p, e := scanOrganize(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (s *Store) SaveOrganizePlan(p organize.Plan) error {
	defer s.NotifyProcessing()
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	previous, e := scanOrganize(tx.QueryRow(`SELECT data,revision FROM organize_plans WHERE id=?`, p.ID))
	if e != nil {
		return e
	}
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	result, e := tx.Exec(`UPDATE organize_plans SET data=?,state=?,revision=revision+1 WHERE id=? AND revision=?`, string(raw), p.State, p.ID, p.Revision)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return organize.ErrConflict
	}
	if previous.State != p.State {
		if level, message := organizeStateLog(p); message != "" {
			if e = recordBusinessLog(tx, "整理", level, message); e != nil {
				return e
			}
		}
	}
	for i, action := range p.Actions {
		if action.State == "completed" && (i >= len(previous.Actions) || previous.Actions[i].State != "completed") {
			msg := "整理文件完成：" + action.Source.Name + " → " + action.TargetName
			for _, old := range action.Replaced {
				msg += fmt.Sprintf("；新替旧：%s (ID %s，%d 字节) → %s (ID %s，%d 字节)", old.Name, old.ID, old.Size, action.TargetName, action.ID, action.Source.Size)
			}
			if e = recordBusinessLog(tx, "整理", "INFO", msg); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}
func (s *Store) OrganizeRan(id, date string) (bool, error) {
	var count int
	e := s.db.QueryRow(`SELECT COUNT(*) FROM organize_plans WHERE rule_id=? AND run_date=?`, id, date).Scan(&count)
	return count > 0, e
}
func (s *Store) BindOrganizeFile(account string, f pan115.File, b organize.Binding) error {
	if b.Media.Provider == "" {
		b.Media.Provider = "manual"
	}
	if e := organize.ValidateMedia(b.Media); e != nil {
		return e
	}
	b.Size = f.Size
	b.SHA1 = f.SHA1
	raw, e := json.Marshal(b)
	if e != nil {
		return e
	}
	_, e = s.db.Exec(`INSERT INTO organize_bindings(account_id,file_id,data) VALUES(?,?,?) ON CONFLICT(account_id,file_id) DO UPDATE SET data=excluded.data`, account, f.ID, string(raw))
	return e
}

// Load scraped identities once per scan. Episode-specific fields only apply to the same file.
func (s *Store) OrganizeLookup(account string) organize.Lookup {
	byFile := map[string]organize.Binding{}
	byTitle := map[string]map[string]download.MediaContext{}
	rows, err := s.db.Query(`SELECT file_id, data FROM organize_bindings WHERE account_id=?`, account)
	if err == nil {
		for rows.Next() {
			var id, raw string
			var b organize.Binding
			if err = rows.Scan(&id, &raw); err != nil {
				break
			}
			if err = json.Unmarshal([]byte(raw), &b); err != nil {
				break
			}
			byFile[id] = b
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	if err == nil {
		var cached []mediaoutput.Output
		cached, err = s.Outputs(account)
		for _, o := range cached {
			if !o.Scraped || o.Media.Title == "" {
				continue
			}
			if _, ok := byFile[o.File.ID]; !ok {
				byFile[o.File.ID] = organize.Binding{Media: o.Media, Ready: true}
			}
			key := organize.NormalTitle(o.Media.Title)
			if byTitle[key] == nil {
				byTitle[key] = map[string]download.MediaContext{}
			}
			identity := fmt.Sprintf("%s/%s/%s/%s/%d", o.Media.Type, o.Media.Provider, o.Media.ProviderID, o.Media.BangumiID, o.Media.Year)
			byTitle[key][identity] = o.Media
		}
	}
	return func(ctx context.Context, f pan115.File) (organize.Binding, error) {
		if err != nil {
			return organize.Binding{}, err
		}
		if b, ok := byFile[f.ID]; ok {
			return b, nil
		}
		title, kind, year := organize.Guess(f.Name, "auto")
		var found download.MediaContext
		for _, m := range byTitle[organize.NormalTitle(title)] {
			if (m.Type == "movie") != (kind == "movie") || year != 0 && year != m.Year {
				continue
			}
			if found.Title != "" && (found.Provider != m.Provider || found.ProviderID != m.ProviderID || found.Year != m.Year || found.BangumiID != m.BangumiID) {
				return organize.Binding{}, nil
			}
			found = download.MediaContext{Title: m.Title, Year: m.Year, Type: m.Type, Provider: m.Provider, ProviderID: m.ProviderID, BangumiID: m.BangumiID}
		}
		return organize.Binding{Media: found}, nil
	}
}

func (s *Store) LatestOrganizePlan(rule, account string) (organize.Plan, error) {
	return scanOrganize(s.db.QueryRow(`SELECT data,revision FROM organize_plans WHERE rule_id=? AND json_extract(data,'$.rule.accountId')=? ORDER BY rowid DESC LIMIT 1`, rule, account))
}
