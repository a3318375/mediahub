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
	return f.mutate("file/rename", map[string]any{"fid": id, "file_name": name})
}
func (f *Files) MoveFile(id, parent string) error {
	return f.mutate("file/move", map[string]any{"action_type": 1, "filelist": []string{id}, "exclude_fids": []string{}, "to_pdir_fid": parent})
}
func (f *Files) mutate(endpoint string, body any) error {
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	var task struct {
		ID string `json:"task_id"`
	}
	_, err := f.client.request(ctx, drive+endpoint, nil, body, &task)
	if err != nil || task.ID == "" {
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

// A parent containing the system share folder would also collect personal saves.
// A dedicated child of that folder is safe as long as it is distinct from the library.
func (f *Files) ValidateDirectories(source, target string) error {
	system, err := f.client.SystemFolder(f.ctx)
	if err != nil {
		return err
	}
	if source == system.ID {
		return errors.New("请选择 MediaHub 专用待整理目录，夸克默认分享目录包含个人转存")
	}
	for _, pair := range [][2]string{{system.ID, source}, {source, target}, {target, source}} {
		id, excluded := pair[0], pair[1]
		seen := map[string]bool{}
		for id != "" && id != "0" {
			if seen[id] || id == excluded {
				return errors.New("待整理目录必须独立，不能包含默认分享目录，也不能与已整理目录重叠")
			}
			seen[id] = true
			item, err := f.GetFile(id)
			if err != nil {
				return err
			}
			if !item.Directory {
				return errors.New("请选择夸克目录")
			}
			id = item.ParentID
		}
	}
	return nil
}
