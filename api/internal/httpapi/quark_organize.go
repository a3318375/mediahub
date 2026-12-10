package httpapi

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"mediahub/internal/organize"
	"net/http"
	"strings"
	"time"
)

func (a *API) mountQuarkOrganize(group *gin.RouterGroup) {
	worker := &organize.Service{Store: a.store, Quark: true, Resolve: a.resolveOrganizeMedia}
	a.quarkOrganizer = worker
	a.background.Go(func(ctx context.Context) {
		worker.Run(ctx, func(msg string) { _ = a.store.RecordLog("夸克整理", "ERROR", msg) })
	})
	group.GET("/organize/config", func(c *gin.Context) {
		r, err := a.store.QuarkOrganizeRule()
		if err != nil && !errors.Is(err, organize.ErrNotFound) {
			fail(c, 500, "读取夸克整理配置失败")
			return
		}
		client, e := a.quarkClient()
		if e != nil || err != nil || r.AccountID != client.AccountID() {
			r = organize.Rule{}
			if e == nil {
				values, _, readErr := a.store.ReadSettings("quark")
				if readErr == nil && values["quark.targetAccount"] == client.AccountKey() {
					r.TargetID, _ = values["quark.targetDirectory"].(string)
				}
			}
		}
		c.JSON(200, r)
	})
	group.PUT("/organize/config", a.requireUser(), func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		var body struct {
			SourceID string  `json:"sourceId"`
			TargetID string  `json:"targetId"`
			Cron     *string `json:"cron"`
		}
		if c.ShouldBindJSON(&body) != nil {
			fail(c, 400, "夸克整理设置格式无效")
			return
		}
		a.credentialMu.Lock()
		defer a.credentialMu.Unlock()
		client, err := a.quarkClient()
		if err != nil {
			fail(c, 422, err.Error())
			return
		}
		cron := ""
		if body.Cron != nil {
			cron = strings.TrimSpace(*body.Cron)
		}
		r := organize.Rule{Name: "夸克媒体整理", Simple: true, Recursive: true, KeepQuality: true, TypeHint: "auto", SourceID: body.SourceID, TargetID: body.TargetID, AccountID: client.AccountID(), Cron: cron, Enabled: cron != ""}
		if err = organize.ValidateRule(r); err != nil {
			fail(c, 422, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		if err = client.Files(ctx).ValidateDirectories(r.SourceID, r.TargetID); err != nil {
			fail(c, 422, err.Error())
			return
		}
		old, err := a.store.QuarkOrganizeRule()
		if err != nil && !errors.Is(err, organize.ErrNotFound) {
			fail(c, 500, "读取夸克整理规则失败")
			return
		}
		r.ID = old.ID
		if body.Cron == nil && old.AccountID == r.AccountID && r.TargetID != "" {
			r.Cron, r.Enabled = old.Cron, old.Enabled
		}
		saved, err := a.store.SaveOrganizeRule(r)
		if err != nil {
			organizeFailure(c, err)
			return
		}
		c.JSON(200, saved)
	})
	group.GET("/organize/status", func(c *gin.Context) {
		client, err := a.quarkClient()
		if err != nil {
			c.JSON(200, gin.H{"state": "idle", "configured": false})
			return
		}
		rule, err := a.store.QuarkOrganizeRule()
		if errors.Is(err, organize.ErrNotFound) || err == nil && (rule.AccountID != client.AccountID() || rule.TargetID == "") {
			c.JSON(200, gin.H{"state": "idle", "configured": false})
			return
		}
		if err != nil {
			fail(c, 500, "读取夸克整理规则失败")
			return
		}
		plan, err := a.store.LatestOrganizePlan(rule.ID, rule.AccountID)
		if errors.Is(err, organize.ErrNotFound) {
			c.JSON(200, gin.H{"state": "idle", "configured": true})
			return
		}
		if err != nil {
			fail(c, 500, "读取夸克整理状态失败")
			return
		}
		issues := []string{}
		completed := 0
		for _, action := range plan.Actions {
			if action.State == "completed" {
				completed++
			}
			if action.Error != "" && len(issues) < 20 {
				issues = append(issues, action.Source.Name+"："+action.Error)
			}
		}
		for _, issue := range plan.Issues {
			if len(issues) >= 20 {
				break
			}
			issues = append(issues, issue.File.Name+"："+issue.Message)
		}
		c.JSON(200, gin.H{"configured": true, "state": plan.State, "completed": completed, "scanned": len(plan.Actions) + len(plan.Issues), "issues": issues, "error": plan.Error})
	})
	group.POST("/organize/run", func(c *gin.Context) {
		if err := a.triggerOrganize("quark"); err != nil {
			fail(c, 422, err.Error())
			return
		}
		c.JSON(202, gin.H{"message": "已触发夸克整理，仅扫描专用待整理目录。"})
	})
}
