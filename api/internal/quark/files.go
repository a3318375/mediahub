package quark

import (
	"context"
	"errors"
	"mediahub/internal/pan115"
	"net/url"
	"strconv"
	"time"
)

func ValidID(id string) bool        { return fileID.MatchString(id) }
func (c *Client) AccountID() string { return "quark:" + c.AccountKey() }

type entry struct {
	ID        string `json:"fid"`
	Name      string `json:"file_name"`
	Parent    string `json:"pdir_fid"`
	Dir       bool   `json:"dir"`
	File      *bool  `json:"file"`
	FileType  *int   `json:"file_type"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
	SHA1      string `json:"sha1"`
}

func (e entry) file() pan115.File {
	return pan115.File{ID: e.ID, ParentID: e.Parent, Name: e.Name, Directory: e.Dir || e.File != nil && !*e.File || e.FileType != nil && *e.FileType == 0, Size: e.Size, CreatedAt: e.CreatedAt, SHA1: e.SHA1}
}
func safe(err error) error {
	if err == nil {
		return nil
	}
	return &pan115.Error{Code: "quark", Message: err.Error()}
}

type Files struct {
	client *Client
	ctx    context.Context
}

func (c *Client) Files(ctx context.Context) *Files { return &Files{c, ctx} }
func (f *Files) CheckAccount() error               { return safe(f.client.CheckFolder(f.ctx, "0")) }
func (c *Client) filesPage(ctx context.Context, parent string, page, size int) ([]entry, int, error) {
	if !ValidID(parent) {
		return nil, 0, errors.New("夸克目录 ID 无效")
	}
	var data struct {
		List []entry `json:"list"`
	}
	total, err := c.request(ctx, drive+"file/sort", url.Values{"pdir_fid": {parent}, "_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(size)}, "_fetch_total": {"1"}, "fetch_all_file": {"1"}, "_sort": {"file_type:asc,file_name:asc"}}, nil, &data)
	if err == nil && data.List == nil {
		err = errors.New("无法读取夸克文件列表")
	}
	return data.List, total, err
}
func (f *Files) ListFiles(parent string) ([]pan115.File, error) {
	files := []pan115.File{}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		entries, total, err := f.client.filesPage(f.ctx, parent, page, 100)
		if err != nil {
			return nil, safe(err)
		}
		for _, e := range entries {
			if !ValidID(e.ID) || e.Name == "" || seen[e.ID] || e.Parent != "" && e.Parent != parent {
				return nil, safe(errors.New("夸克目录内容已变化，请重新扫描"))
			}
			seen[e.ID] = true
			e.Parent = parent
			files = append(files, e.file())
		}
		if len(entries) == 0 || total > 0 && len(files) >= total || total == 0 && len(entries) < 100 {
			return files, nil
		}
	}
}
func (f *Files) GetFile(id string) (pan115.File, error) {
	var file pan115.File
	if !ValidID(id) || id == "0" {
		return file, safe(errors.New("需要具体的夸克文件 ID"))
	}
	var item entry
	_, err := f.client.request(f.ctx, drive+"file/info", url.Values{"fid": {id}, "_fetch_full_path": {"0"}}, nil, &item)
	if err != nil {
		return file, safe(err)
	}
	if item.ID != id || !ValidID(item.Parent) || item.Name == "" {
		return file, safe(errors.New("无法确认夸克文件及其父目录"))
	}
	return item.file(), nil
}
func (f *Files) CreateDirectory(parent, name string) (pan115.File, error) {
	var result entry
	_, err := f.client.request(f.ctx, drive+"file", nil, map[string]any{"pdir_fid": parent, "file_name": name, "dir_path": "", "dir_init_lock": false}, &result)
	if err != nil {
		return pan115.File{}, safe(err)
	}
	return f.GetFile(result.ID)
}
func (f *Files) RenameFile(id, name string) error {
	_, err := f.client.request(f.ctx, drive+"file/rename", nil, map[string]string{"fid": id, "file_name": name}, nil)
	return safe(err)
}
func (f *Files) MoveFile(id, parent string) error {
	body := map[string]any{"action_type": 1, "filelist": []string{id}, "exclude_fids": []string{}, "to_pdir_fid": parent}
	return f.fileOperation("file/move", body)
}

func (f *Files) DeleteFile(id string) error {
	file, err := f.GetFile(id)
	if err != nil {
		return err
	}
	if file.Directory {
		return safe(errors.New("仅允许将旧版文件移入回收站"))
	}
	if err := f.fileOperation("file/delete", map[string]any{"action_type": 1, "filelist": []string{id}, "exclude_fids": []string{}}); err != nil {
		return err
	}
	remaining, err := f.ListFiles(file.ParentID)
	if err != nil {
		return err
	}
	for _, current := range remaining {
		if current.ID == id {
			return safe(errors.New("旧版文件仍在目标目录，等待重试"))
		}
	}
	return nil
}

func (f *Files) fileOperation(endpoint string, body map[string]any) error {
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	var task struct {
		ID     string `json:"task_id"`
		Finish bool   `json:"finish"`
	}
	_, err := f.client.request(ctx, drive+endpoint, nil, body, &task)
	if err != nil || task.Finish || task.ID == "" {
		return safe(err)
	}
	for {
		result, err := f.client.Status(ctx, task.ID)
		if err != nil {
			return safe(err)
		}
		switch *result.Status {
		case 2:
			return nil
		case 0, 1:
		default:
			return safe(errors.New("夸克文件操作未完成"))
		}
		select {
		case <-ctx.Done():
			return safe(errors.New("夸克文件操作确认超时"))
		case <-time.After(time.Second):
		}
	}
}
func (c *Client) Playback(ctx context.Context, id string) (string, error) {
	var data struct {
		Videos []struct {
			Info struct {
				URL string `json:"url"`
			} `json:"video_info"`
		} `json:"video_list"`
	}
	_, err := c.request(ctx, drive+"file/v2/play/project", nil, map[string]string{"fid": id, "resolutions": "low,normal,high,super,2k,4k", "supports": "fmp4_av,m3u8,dolby_vision"}, &data)
	if err != nil {
		return "", err
	}
	for _, video := range data.Videos {
		u, e := url.Parse(video.Info.URL)
		if e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			return u.String(), nil
		}
	}
	return "", errors.New("夸克尚未提供可用的转码播放地址")
}

// Check folder identities without listing the contents of personal shares.
func (f *Files) ValidateDirectories(source, target string) error {
	if err := f.excludeSystemFolder(source, target); err != nil {
		return err
	}
	if err := f.checkAncestors(source, target); err != nil {
		return err
	}
	return f.checkAncestors(target, source)
}

func (f *Files) excludeSystemFolder(roots ...string) error {
	system, err := f.client.SystemFolder(f.ctx)
	if err != nil {
		return err
	}
	return f.checkAncestors(system.ID, roots...)
}
func (f *Files) checkAncestors(id string, excluded ...string) error {
	seen := map[string]bool{}
	for id != "" && id != "0" {
		if seen[id] {
			return errors.New("夸克目录层级异常")
		}
		seen[id] = true
		for _, root := range excluded {
			if id == root {
				return errors.New("请选择独立的待整理和已整理目录，两个目录不能相互包含，也不能包含夸克默认分享目录")
			}
		}
		folder, err := f.GetFile(id)
		if err != nil {
			return err
		}
		if !folder.Directory {
			return errors.New("请选择夸克目录")
		}
		id = folder.ParentID
	}
	return nil
}
func (f *Files) ValidateLibrary(id string) error { return f.excludeSystemFolder(id) }
