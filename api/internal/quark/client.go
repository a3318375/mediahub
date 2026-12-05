package quark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const drive = "https://drive-pc.quark.cn/1/clouddrive/"
const shares = "https://drive-h.quark.cn/1/clouddrive/share/sharepage/"

var fileID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var sharePath = regexp.MustCompile("^/s/([a-zA-Z0-9_-]{1,64})/?$")

func ParseShare(raw, password string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, "pan.quark.cn") {
		return "", "", errors.New("需要夸克网盘分享链接")
	}
	match := sharePath.FindStringSubmatch(u.EscapedPath())
	if match == nil {
		return "", "", errors.New("夸克分享链接格式无效")
	}
	// This action saves the entire share. Never widen a subfolder link to its parent.
	if fragment := strings.TrimSuffix(u.Fragment, "/"); fragment != "" && fragment != "/list/share" {
		return "", "", errors.New("请使用分享首页链接转存整份分享")
	}
	if password = strings.TrimSpace(password); password == "" {
		password = u.Query().Get("pwd")
	}
	if len(password) > 64 {
		return "", "", errors.New("夸克提取码无效")
	}
	return match[1], password, nil
}

type Client struct {
	cookie string
	http   *http.Client
}

func New(cookie string) (*Client, error) {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" || !strings.Contains(cookie, "=") || len(cookie) > 32768 || strings.ContainsAny(cookie, "\r\n") {
		return nil, errors.New("请在基础配置中填写有效的夸克网页版 Cookie")
	}
	return &Client{cookie: cookie, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Quark web sessions usually carry __uid. Keep receipts isolated even for cookies without it.
func (c *Client) AccountKey() string {
	r := &http.Request{Header: http.Header{"Cookie": {c.cookie}}}
	identity := "session:" + c.cookie
	if uid, err := r.Cookie("__uid"); err == nil && uid.Value != "" {
		identity = "uid:" + uid.Value
	}
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:])
}

type Rejected struct{ Code int }

func (e *Rejected) Error() string {
	switch e.Code {
	case 401, 31001:
		return "夸克账号未登录或 Cookie 已失效"
	case 32003:
		return "夸克网盘空间不足"
	case 32004:
		return "文件超过夸克账号的单文件限制"
	}
	return fmt.Sprintf("夸克请求失败（错误码 %d）", e.Code)
}

// All request URLs are constructed here from fixed provider endpoints. Upstream errors
// can contain a request URL and share tokens, so only return a sanitized error.
func (c *Client) request(ctx context.Context, endpoint string, query url.Values, payload, out any) (int, error) {
	if query == nil {
		query = url.Values{}
	}
	query.Set("pr", "ucpro")
	query.Set("fr", "pc")
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		method, body = http.MethodPost, bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+"?"+query.Encode(), body)
	if err != nil {
		return 0, errors.New("无法构造夸克请求")
	}
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("Origin", "https://pan.quark.cn")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, errors.New("连接夸克网盘失败，请检查网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return 0, &Rejected{401}
	}
	var envelope struct {
		Code     *int            `json:"code"`
		Data     json.RawMessage `json:"data"`
		Metadata struct {
			Total int `json:"_total"`
		} `json:"metadata"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&envelope); err == nil && envelope.Code != nil {
		if *envelope.Code != 0 {
			return 0, &Rejected{*envelope.Code}
		}
		if resp.StatusCode == http.StatusOK && out == nil {
			return envelope.Metadata.Total, nil
		}
		if resp.StatusCode == 200 && len(envelope.Data) != 0 && json.Unmarshal(envelope.Data, out) == nil {
			return envelope.Metadata.Total, nil
		}
	}
	return 0, fmt.Errorf("夸克返回了无法确认的响应（HTTP %d）", resp.StatusCode)
}

type Folder struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
}

func (c *Client) CheckFolder(ctx context.Context, id string) error {
	_, _, err := c.filesPage(ctx, id, 1, 1)
	return err
}
func (c *Client) Folders(ctx context.Context, parent string) ([]Folder, error) {
	files, err := c.Files(ctx).ListFiles(parent)
	if err != nil {
		return nil, err
	}
	folders := []Folder{}
	for _, f := range files {
		if f.Directory {
			folders = append(folders, Folder{f.ID, f.Name, true})
		}
	}
	return folders, nil
}

type Destination struct {
	ID   string `json:"pdir_fid"`
	Name string `json:"pdir_name"`
}

func (c *Client) ShareToken(ctx context.Context, share, password string) (string, error) {
	var auth struct {
		Token string `json:"stoken"`
	}
	_, err := c.request(ctx, shares+"token", nil, map[string]any{"pwd_id": share, "passcode": password, "support_visit_limit_private_share": true}, &auth)
	if err != nil {
		return "", fmt.Errorf("获取分享失败，请检查链接和提取码：%w", err)
	}
	if auth.Token == "" {
		return "", errors.New("夸克未返回分享凭证")
	}
	return auth.Token, nil
}
func (c *Client) SystemFolder(ctx context.Context) (Destination, error) {
	var dest Destination
	_, err := c.request(ctx, drive+"share/sharepage/dir", url.Values{"aver": {"1"}}, nil, &dest)
	if err != nil {
		return dest, err
	}
	if !fileID.MatchString(dest.ID) {
		return dest, errors.New("夸克未返回默认转存目录")
	}
	return dest, nil
}
func (c *Client) Submit(ctx context.Context, share, token, target string) (string, error) {
	if !ValidID(target) || target == "0" {
		return "", errors.New("请选择夸克专用待整理目录")
	}
	var result struct {
		ID string `json:"task_id"`
	}
	_, err := c.request(ctx, shares+"save", nil, map[string]any{"pwd_id": share, "stoken": token, "pdir_fid": "0", "pdir_save_all": true, "scene": "link", "to_pdir_fid": target}, &result)
	if err != nil {
		return "", err
	}
	if result.ID == "" {
		return "", errors.New("夸克未返回任务编号")
	}
	return result.ID, nil
}

type TaskResult struct {
	Status *int `json:"status"`
	SaveAs struct {
		Directory string   `json:"to_pdir_name"`
		FileIDs   []string `json:"save_as_top_fids"`
		Selected  []string `json:"save_as_select_top_fids"`
	} `json:"save_as"`
}

func (r TaskResult) SavedIDs() []string {
	if len(r.SaveAs.FileIDs) > 0 {
		return r.SaveAs.FileIDs
	}
	return r.SaveAs.Selected
}

func (c *Client) Status(ctx context.Context, id string) (TaskResult, error) {
	var result TaskResult
	_, err := c.request(ctx, drive+"task", url.Values{"task_id": {id}, "retry_index": {"0"}}, nil, &result)
	if err == nil && result.Status == nil {
		err = errors.New("夸克未返回任务状态")
	}
	return result, err
}
