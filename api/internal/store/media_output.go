package store

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mediahub/internal/mediaoutput"
	"mediahub/internal/organize"
	"mediahub/internal/quark"
)

// Existing deployments may have different per-drive schedules. Use the first
// active schedule (115, then Quark) until the shared setting is explicitly saved.
func (s *Store) legacyStageCron(kind string) (string, error) {
	if kind == "organize-shared" {
		for _, read := range []func() (organize.Rule, error){s.SimpleOrganizeRule, s.QuarkOrganizeRule} {
			rule, err := read()
			if err != nil && !errors.Is(err, organize.ErrNotFound) {
				return "", err
			}
			if rule.Enabled {
				return organize.CronExpression(rule), nil
			}
		}
		return "", nil
	}
	return s.legacySTRMValue("cron")
}

func (s *Store) legacySTRMValue(field string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT json_extract(config, ?1) FROM media_output_jobs
        WHERE kind IN ('strm','quark-strm') AND COALESCE(json_extract(config, ?1),'')!=''
        ORDER BY CASE kind WHEN 'strm' THEN 0 ELSE 1 END LIMIT 1`, "$."+field).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}
func (s *Store) OrganizeSchedule() (organize.Schedule, error) {
	c, _, err := s.OutputJob("organize-shared")
	return organize.Schedule{Cron: c.Cron, Drives: c.Drives}, err
}

func (s *Store) outputDefaults(kind string, c mediaoutput.Config) (mediaoutput.Config, error) {
	if kind == "organize-shared" || kind == "strm-shared" {
		if c.Drives == nil {
			c.Drives = organize.Drives{"115", "quark"}
			old, err := s.legacyStageCron(kind)
			if err != nil {
				return c, err
			}
			c.Cron = old
		}
		if kind == "organize-shared" {
			return c, nil
		}
		var err error
		if c.OutputDir == "" {
			c.OutputDir, err = s.legacySTRMValue("outputDir")
			if err != nil {
				return c, err
			}
		}
		if c.BaseURL == "" {
			c.BaseURL, err = s.legacySTRMValue("baseUrl")
			if err != nil {
				return c, err
			}
		}
		return c.RuntimeDefaults(kind), nil
	}
	if kind == "quark-strm" {
		r, err := s.QuarkOrganizeRule()
		if err != nil && !errors.Is(err, organize.ErrNotFound) {
			return c, err
		}
		cookie, err := s.ReadSecret("quark", "quark.cookie")
		if err != nil && !errors.Is(err, ErrNotFound) {
			return c, err
		}
		client, e := quark.New(cookie)
		if e != nil {
			c = mediaoutput.Config{}
		} else {
			if c.AccountID != "" && c.AccountID != client.AccountID() {
				c = mediaoutput.Config{}
			}
			c.AccountID = client.AccountID()
			if c.SourceID == "" && r.AccountID == c.AccountID {
				c.SourceID = r.TargetID
			}
		}
	}
	if kind == "strm" || kind == "quark-strm" {
		shared, _, err := s.OutputJob("strm-shared")
		if err != nil {
			return c, err
		}
		c.OutputDir, c.BaseURL, c.Cron, c.Drives = shared.OutputDir, shared.BaseURL, shared.Cron, shared.Drives
	}
	if kind == "strm" && c.SourceID == "" {
		rule, err := s.SimpleOrganizeRule()
		if err != nil && !errors.Is(err, organize.ErrNotFound) {
			return c, err
		}
		c.SourceID = rule.TargetID
	}
	return c, nil
}

func (s *Store) OutputJob(kind string) (mediaoutput.Config, mediaoutput.Status, error) {
	var c mediaoutput.Config
	status := mediaoutput.Status{State: "idle", Issues: []string{}}
	var raw, state string
	err := s.db.QueryRow(`SELECT config,status FROM media_output_jobs WHERE kind=?`, kind).Scan(&raw, &state)
	if errors.Is(err, sql.ErrNoRows) {
		c, err = s.outputDefaults(kind, c)
		return c, status, err
	}
	if err != nil {
		return c, status, err
	}
	// Before drive-specific source selection, Quark persisted a copy of the
	// organized directory. Continue following it until an explicit selection is saved.
	var row struct {
		mediaoutput.Config
		LibraryID string `json:"libraryId"`
	}
	if err = json.Unmarshal([]byte(raw), &row); err != nil {
		return c, status, err
	}
	c = row.Config
	if kind == "quark-strm" {
		c.SourceID = row.LibraryID
	}
	err = json.Unmarshal([]byte(state), &status)
	if err == nil {
		c, err = s.outputDefaults(kind, c)
	}
	return c, status, err
}

var ErrOutputBusy = errors.New("任务正在执行，请结束后修改设置")
var ErrInvalidOutputConfig = errors.New("媒体处理配置无效")

// Provider jobs own their sources. The shared stage owns the schedule and drive selection.
func (s *Store) SaveOutputConfig(kind string, c mediaoutput.Config) (mediaoutput.Config, error) {
	current, _, err := s.OutputJob(kind)
	if err != nil {
		return c, err
	}
	explicitQuarkSource := kind == "quark-strm" && c.SourceID != ""
	provider := kind == "strm" || kind == "quark-strm"
	if (kind == "organize-shared" || kind == "strm-shared") && c.Drives == nil {
		c.Drives = current.Drives
		if c.Cron == "" {
			c.Cron = current.Cron
		}
	}
	if provider {
		c.Drives = current.Drives
		if c.Cron == "" {
			c.Cron = current.Cron
		}
		if c.OutputDir == "" {
			c.OutputDir = current.OutputDir
		}
		if c.BaseURL == "" {
			c.BaseURL = current.BaseURL
		}
		if kind == "quark-strm" {
			c.AccountID = current.AccountID
			if c.SourceID == "" {
				c.SourceID = current.SourceID
			}
		}
	}
	if err = c.Validate(kind); err != nil {
		return c, fmt.Errorf("%w：%v", ErrInvalidOutputConfig, err)
	}
	if kind != "organize-shared" {
		if _, err = mediaoutput.SafePath(c.OutputDir); err != nil {
			return c, fmt.Errorf("%w：%v", ErrInvalidOutputConfig, err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	save := func(key string, values map[string]any) error {
		raw, err := json.Marshal(values)
		if err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO media_output_jobs(kind,config,status) VALUES(?,?,'{"state":"idle","issues":[]}')
    ON CONFLICT(kind) DO UPDATE SET config=json_patch(media_output_jobs.config,excluded.config)
    WHERE COALESCE(json_extract(media_output_jobs.status,'$.state'),'idle') NOT IN ('running','queued')`, key, string(raw))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrOutputBusy
		}
		return err
	}
	if kind == "organize-shared" {
		err = save(kind, map[string]any{"cron": c.Cron, "drives": c.Drives})
	} else if kind == "strm-shared" || provider && (c.OutputDir != current.OutputDir || c.BaseURL != current.BaseURL || c.Cron != current.Cron) {
		err = save("strm-shared", map[string]any{"outputDir": c.OutputDir, "baseUrl": c.BaseURL, "cron": c.Cron, "drives": c.Drives})
	}
	if err == nil && provider {
		values := map[string]any{"sourceId": c.SourceID, "accountId": c.AccountID}
		if explicitQuarkSource {
			values["libraryId"] = c.SourceID
		}
		err = save(kind, values)
	} else if kind == "scraping" {
		err = save(kind, map[string]any{"outputDir": c.OutputDir})
	}
	if err != nil {
		return c, err
	}
	return c, tx.Commit()
}

// Remember only the browser address, preserving source, cron and running status.
// A fresh installation may learn its address before media directories are configured.
func (s *Store) RememberPlaybackURL(raw string) error {
	origin, err := mediaoutput.PlaybackOrigin(raw)
	if err != nil {
		return err
	}
	config, _ := json.Marshal(map[string]string{"baseUrl": origin})
	_, err = s.db.Exec(`INSERT INTO media_output_jobs(kind,config,status) VALUES('strm',?, '{"state":"idle","issues":[]}')
		ON CONFLICT(kind) DO UPDATE SET config=json_set(media_output_jobs.config,'$.baseUrl',json_extract(excluded.config,'$.baseUrl'))
		WHERE COALESCE(json_extract(media_output_jobs.config,'$.baseUrl'),'')!=json_extract(excluded.config,'$.baseUrl')`, string(config))
	return err
}
func (s *Store) SaveOutputStatus(kind string, status mediaoutput.Status) error {
	raw, err := json.Marshal(status)
	if err != nil {
		return err
	}
	// Default-backed jobs can run before the user has saved any configuration.
	// Persist their status too, without replacing an existing configuration.
	_, err = s.db.Exec(`INSERT INTO media_output_jobs(kind,config,status) VALUES(?,'{}',?) ON CONFLICT(kind) DO UPDATE SET status=excluded.status`, kind, string(raw))
	return err
}
func (s *Store) Outputs(account string) ([]mediaoutput.Output, error) {
	rows, err := s.db.Query(`SELECT data FROM media_output_files WHERE account_id=?`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []mediaoutput.Output{}
	for rows.Next() {
		var raw []byte
		var o mediaoutput.Output
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Follow completed replacements within one account and destination. Several
// versions of an episode can arrive between two STRM runs.
func (s *Store) OrganizedReplacement(account, parentID, oldID, newID string) (bool, error) {
	var confirmed bool
	err := s.db.QueryRow(`WITH RECURSIVE replacements(winner, loser) AS (
		SELECT action.value->>'$.id', retired.value->>'$.id'
		FROM organize_plans AS plan, json_each(plan.data,'$.actions') AS action,
			json_each(action.value,'$.replaced') AS retired
		WHERE plan.data->>'$.rule.accountId'=? AND action.value->>'$.state'='completed'
			AND action.value->>'$.targetParentId'=? AND retired.value->>'$.parentId'=?
	), versions(id) AS (
		SELECT ? UNION SELECT r.loser FROM replacements AS r JOIN versions AS v ON r.winner=v.id
	) SELECT EXISTS(SELECT 1 FROM versions WHERE id=?)`, account, parentID, parentID, newID, oldID).Scan(&confirmed)
	return confirmed, err
}

func (s *Store) SaveOutput(o mediaoutput.Output) error {
	return s.SaveGeneratedOutput(o, "")
}

func (s *Store) SaveGeneratedOutput(o mediaoutput.Output, retiredID string) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	const upsert = `INSERT INTO media_output_files(account_id,file_id,root,data) VALUES(?,?,?,?) ON CONFLICT(account_id,file_id,root) DO UPDATE SET data=excluded.data`
	if retiredID == "" || !o.STRMReady {
		_, err = s.db.Exec(upsert, o.AccountID, o.File.ID, o.Root, string(raw))
	} else {
		tx, e := s.db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if _, e = tx.Exec(upsert, o.AccountID, o.File.ID, o.Root, string(raw)); e != nil {
			return e
		}
		if _, e = tx.Exec(`UPDATE media_output_files SET data=json_set(data,'$.strmReady',json('false'))
			WHERE account_id=? AND file_id=? AND root=? AND data->>'$.path'=?`, o.AccountID, retiredID, o.Root, o.Path); e != nil {
			return e
		}
		err = tx.Commit()
	}
	if err == nil {
		s.NotifyProcessing()
	}
	return err
}
func (s *Store) OutputToken(o mediaoutput.Output) string {
	hash := hmac.New(sha256.New, s.secretKey)
	fmt.Fprintf(hash, "mediahub-strm-v1\x00%s\x00%s\x00%d\x00%s", o.AccountID, o.File.ID, o.File.Size, o.File.SHA1)
	return hex.EncodeToString(hash.Sum(nil))
}
func (s *Store) StreamOutput(account, id, token string) (mediaoutput.Output, error) {
	rows, err := s.db.Query(`SELECT data FROM media_output_files WHERE account_id=? AND file_id=?`, account, id)
	if err != nil {
		return mediaoutput.Output{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var o mediaoutput.Output
		if err = rows.Scan(&raw); err != nil {
			return o, err
		}
		if err = json.Unmarshal(raw, &o); err != nil {
			return o, err
		}
		if o.File.ID == id && o.STRMReady && hmac.Equal([]byte(token), []byte(s.OutputToken(o))) {
			return o, nil
		}
	}
	if err = rows.Err(); err != nil {
		return mediaoutput.Output{}, err
	}
	return mediaoutput.Output{}, ErrNotFound
}
