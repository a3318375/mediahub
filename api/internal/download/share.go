package download

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"mediahub/internal/pan115"
)

var shareCodePattern = regexp.MustCompile(`^[A-Za-z0-9]{4,64}$`)
var receiveCodePattern = regexp.MustCompile(`^[A-Za-z0-9]{0,32}$`)

func ParseShare(raw, password string) (canonical, code, receive string, err error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || (u.Host != "115.com" && u.Host != "115cdn.com" && u.Host != "anxia.com") {
		return "", "", "", fmt.Errorf("需要 115 分享链接")
	}
	code = strings.TrimPrefix(u.Path, "/s/")
	if u.Path == code || !shareCodePattern.MatchString(code) {
		return "", "", "", fmt.Errorf("115 分享标识无效")
	}
	if password == "" {
		password = u.Query().Get("password")
	}
	if !receiveCodePattern.MatchString(password) {
		return "", "", "", fmt.Errorf("115 提取码格式无效")
	}
	return "https://115.com/s/" + code, code, password, nil
}

type ManifestFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	SHA1 string `json:"sha1,omitempty"`
}

func validateShare(r *Request) (string, error) {
	canonical, code, password, err := ParseShare(r.URL, r.ReceiveCode)
	if err != nil {
		return "", err
	}
	r.URL = canonical
	r.ReceiveCode = password
	if r.SourceDirectoryID == "" {
		r.SourceDirectoryID = "0"
	}
	if !pan115.ValidDirectory(r.SourceDirectoryID) {
		return "", fmt.Errorf("分享来源目录 ID 无效")
	}
	if r.WholeShare && len(r.FileIDs) > 0 {
		return "", fmt.Errorf("整份分享转存不能同时指定文件选择")
	}
	if !r.WholeShare && len(r.FileIDs) == 0 {
		return "", fmt.Errorf("请选择分享文件或目录")
	}
	seen := map[string]bool{}
	for _, id := range r.FileIDs {
		if !pan115.ValidDirectory(id) || id == "0" || seen[id] {
			return "", fmt.Errorf("分享文件 ID 无效或重复")
		}
		seen[id] = true
	}
	sort.Strings(r.FileIDs)
	selection := strings.Join(r.FileIDs, ",")
	if r.WholeShare {
		selection = "all"
	}
	hash := sha256.Sum256([]byte(code + ":" + r.SourceDirectoryID + ":" + selection))
	return "share:" + hex.EncodeToString(hash[:]), nil
}

type shareSecretStore interface{ DownloadReceiveCode(string) (string, error) }

func (s *Service) processShare(g pan115.Gateway, t Task) error {
	share, ok := g.(pan115.ShareGateway)
	if !ok {
		return s.saveError(t, &pan115.Error{Code: "unsupported", Message: "分享转存尚不可用", Certain: true})
	}
	secrets, ok := s.Store.(shareSecretStore)
	if !ok {
		return fmt.Errorf("分享凭证存储不可用")
	}
	password, err := secrets.DownloadReceiveCode(t.ID)
	if err != nil {
		return err
	}
	_, code, _, err := ParseShare(t.URL, password)
	if err != nil {
		return err
	}
	// Older in-flight transfers already have their own cloud folder. Finish
	// reconciling those using the original manifest, without resubmitting.
	if t.RootFileID != "" && t.SubmissionStartedAt != "" {
		if err := s.confirmFiles(g, &t); err != nil {
			return s.saveError(t, err)
		}
		return s.Store.SaveDownload(t)
	}
	if t.State == "submitting" || t.State == "unknown" || t.State == "awaiting_files" {
		t.State, t.ErrorCode, t.Error = "failed", "uncertain", "115 未返回转存确认，可重新转存"
		return s.Store.SaveDownload(t)
	}
	items, err := share.ListShare(code, password, t.SourceDirectoryID)
	if err != nil {
		e := pan115.SafeError(err)
		if !e.Certain {
			return s.saveError(t, e)
		}
		t.State, t.ErrorCode, t.Error = "failed", e.Code, e.Message
		return s.Store.SaveDownload(t)
	}
	selected := map[string]bool{}
	for _, id := range t.FileIDs {
		selected[id] = true
	}
	t.FileIDs = nil
	t.Manifest = nil
	for _, f := range items {
		if t.WholeShare || selected[f.ID] {
			t.FileIDs = append(t.FileIDs, f.ID)
			t.Manifest = append(t.Manifest, ManifestFile{Path: f.Name, Size: f.Size, SHA1: f.SHA1})
		}
	}
	if len(t.FileIDs) == 0 || !t.WholeShare && len(t.FileIDs) != len(selected) {
		t.State, t.ErrorCode, t.Error = "failed", "selection_changed", "分享中未找到所选文件"
		return s.Store.SaveDownload(t)
	}
	dest := t.DirectoryID
	if t.RootFileID != "" {
		dest = t.RootFileID
	}
	before, listingErr := g.ListFiles(dest)
	t.SubmissionStartedAt = s.Now().UTC().Format(time.RFC3339Nano)
	t.State = "submitting"
	if err = s.Store.SaveDownload(t); err != nil {
		return err
	}
	t, err = s.Store.GetDownload(t.ID)
	if err != nil || t.State != "submitting" {
		return err
	}
	if err = share.ReceiveShare(code, password, t.FileIDs, dest); err != nil {
		e := pan115.SafeError(err)
		t.State, t.ErrorCode, t.Error = "failed", e.Code, e.Message
		return s.Store.SaveDownload(t)
	}
	t.State, t.Progress, t.ErrorCode, t.Error = "completed", 100, "", ""
	// The receipt determines success. Record visible new files as a courtesy
	// even if an independent organizer has already moved some of them.
	if listingErr == nil {
		seen := map[string]bool{}
		for _, f := range before {
			seen[f.ID] = true
		}
		if after, err := g.ListFiles(dest); err == nil {
			for _, f := range after {
				if seen[f.ID] {
					continue
				}
				for _, entry := range t.Manifest {
					if f.Name == entry.Path && (f.Directory || f.Size == entry.Size && (entry.SHA1 == "" || strings.EqualFold(entry.SHA1, f.SHA1))) {
						t.Artifacts = append(t.Artifacts, f)
						break
					}
				}
			}
		}
	}
	return s.Store.SaveDownload(t)
}
