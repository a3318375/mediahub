package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"mediahub/internal/download"
	"mediahub/internal/quark"
	"mediahub/internal/store"

	"github.com/gin-gonic/gin"
)

func (a *API) quarkClient() (*quark.Client, error) {
	cookie, err := a.store.ReadSecret("quark", "quark.cookie")
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("请先在基础配置中关联夸克网盘")
	}
	if err != nil {
		return nil, errors.New("读取夸克凭据失败")
	}
	return quark.New(cookie)
}

// Verify the new credential before replacing the stored one. Directory ownership is
// recorded with the selection so changing accounts cannot reuse another account's folder.
func (a *API) validateQuarkSettings(ctx context.Context, values map[string]json.RawMessage, clear []string) error {
	for key := range values {
		if key != "quark.cookie" && key != "quark.targetDirectory" {
			return errors.New("未知的夸克配置项")
		}
	}
	if len(values) == 0 {
		return nil
	}
	if len(clear) > 0 {
		return errors.New("清除夸克凭据与设置目录须分别提交")
	}
	var client *quark.Client
	var err error
	if raw, ok := values["quark.cookie"]; ok {
		var cookie string
		if json.Unmarshal(raw, &cookie) != nil {
			return errors.New("Cookie 格式无效")
		}
		client, err = quark.New(cookie)
		if err != nil {
			return err
		}
		if err = client.CheckFolder(ctx, "0"); err != nil {
			return err
		}
		values["quark.account"], _ = json.Marshal(client.AccountKey())
	} else {
		client, err = a.quarkClient()
		if err != nil {
			return err
		}
	}
	if raw, ok := values["quark.targetDirectory"]; ok {
		var id string
		if json.Unmarshal(raw, &id) != nil || id == "0" {
			return errors.New("请选择夸克网盘中的具体文件夹")
		}
		if id != "" {
			if err := client.CheckFolder(ctx, id); err != nil {
				return err
			}
		}
		values["quark.targetAccount"], _ = json.Marshal(client.AccountKey())
	}
	return nil
}

func (a *API) mountQuark(v1 *gin.RouterGroup) {
	group := v1.Group("/quark")
	group.GET("/directories", func(c *gin.Context) {
		client, err := a.quarkClient()
		if err != nil {
			fail(c, 400, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
		defer cancel()
		items, err := client.Folders(ctx, c.DefaultQuery("parentId", "0"))
		if err != nil {
			fail(c, 400, err.Error())
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	group.POST("/transfers", a.quarkTransfer)
	a.mountQuarkOrganize(group)
	a.background.Go(a.reconcileQuarkTransfers)
}

// Both initial clicks and status checks resolve through the same account-scoped receipt.
// The polling path is read-only upstream and can never trigger a second save.
func (a *API) quarkTransfer(c *gin.Context) {
	var body struct {
		URL          string             `json:"url"`
		Password     string             `json:"password"`
		CheckOnly    bool               `json:"checkOnly"`
		Repeat       bool               `json:"repeat"`
		RetryUnknown bool               `json:"retryUnknown"`
		Reference    download.Reference `json:"reference"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	if c.ShouldBindJSON(&body) != nil {
		fail(c, 400, "请求格式不正确")
		return
	}
	share, password, err := quark.ParseShare(body.URL, body.Password)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	client, err := a.quarkClient()
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	ctx := c.Request.Context()
	account := client.AccountKey()
	t, err := a.store.QuarkTransfer(account, share)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fail(c, 500, "读取夸克转存记录失败")
		return
	}
	if errors.Is(err, store.ErrNotFound) && body.CheckOnly {
		fail(c, 404, "当前夸克账号没有这条转存记录")
		return
	}
	if t.State == "running" {
		t, err = a.refreshQuarkTransfer(ctx, client, share, t)
		if err != nil {
			fail(c, 502, err.Error())
			return
		}
		c.JSON(200, t)
		return
	}
	retryUnknown := t.State == "unknown" && body.RetryUnknown
	repeat := t.State == "completed" && body.Repeat
	if body.CheckOnly || (t.State != "" && t.State != "failed" && !retryUnknown && !repeat) {
		c.JSON(200, t)
		return
	}
	rule, err := a.store.QuarkOrganizeRule()
	if err != nil || rule.AccountID != client.AccountID() {
		fail(c, 422, "请先在媒体整理设置中选择夸克专用待整理目录")
		return
	}
	dest, err := client.Files(ctx).GetFile(rule.SourceID)
	if err != nil || !dest.Directory {
		fail(c, 422, "夸克待整理目录不可用，请检查配置")
		return
	}
	token, err := client.ShareToken(ctx, share, password)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	t = store.QuarkTransfer{State: "submitting", Destination: dest.Name}
	reserved, err := a.store.ReserveQuarkTransfer(account, share, dest.Name, dest.ID, retryUnknown, repeat, body.Reference)
	if err != nil {
		fail(c, 500, "保存夸克转存记录失败")
		return
	}
	if !reserved {
		t, err = a.store.QuarkTransfer(account, share)
		if err != nil {
			fail(c, 500, "读取夸克转存记录失败")
			return
		}
		c.JSON(200, t)
		return
	}
	// Once reserved, let the bounded upstream call finish even if the browser navigates away.
	t.TaskID, err = client.Submit(context.WithoutCancel(ctx), share, token, dest.ID)
	t.State = "running"
	if err != nil {
		var rejected *quark.Rejected
		t.State = "unknown"
		if errors.As(err, &rejected) {
			t.State = "failed"
		}
	}
	if saveErr := a.store.UpdateQuarkTransfer(account, share, "submitting", "", t, nil); saveErr != nil {
		fail(c, 500, "无法记录夸克的回执，请先在网盘核对转存结果")
		return
	}
	if err != nil && t.State == "failed" {
		fail(c, 400, err.Error())
		return
	}
	c.JSON(200, t)
}

func (a *API) refreshQuarkTransfer(ctx context.Context, client *quark.Client, share string, t store.QuarkTransfer) (store.QuarkTransfer, error) {
	result, err := client.Status(ctx, t.TaskID)
	if err != nil {
		return t, err
	}
	switch *result.Status {
	case 0, 1:
		return t, nil
	case 2:
		t.State = "completed"
		if name := strings.TrimSpace(result.SaveAs.Directory); name != "" {
			t.Destination = name
		}
	case 3:
		t.State = "failed"
	case 4:
		t.State = "paused"
		return t, nil
	default:
		return t, errors.New("夸克返回未知任务状态，可稍后查询")
	}
	err = a.store.UpdateQuarkTransfer(client.AccountKey(), share, "running", t.TaskID, t, result.SavedIDs())
	return t, err
}
func (a *API) reconcileQuarkTransfers(ctx context.Context) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		client, err := a.quarkClient()
		if err != nil {
			continue
		}
		account := client.AccountKey()
		shares, err := a.store.RunningQuarkShares(account)
		if err != nil {
			continue
		}
		for _, share := range shares {
			if ctx.Err() != nil {
				return
			}
			t, err := a.store.QuarkTransfer(account, share)
			if err == nil && t.State == "running" {
				_, _ = a.refreshQuarkTransfer(ctx, client, share, t)
			}
		}
	}
}
