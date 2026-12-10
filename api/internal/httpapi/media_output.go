package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"mediahub/internal/mediaoutput"
	"mediahub/internal/pan115"
	"mediahub/internal/quark"
	"mediahub/internal/store"
)

func (a *API) mountMediaOutput(router *gin.Engine, v1 *gin.RouterGroup) {
	jobs := mediaoutput.New(a.store, a.downloads.Factory)
	jobs.Resolve = a.outputMetadata
	jobs.Report = func(level, message string) { _ = a.store.RecordLog("媒体处理", level, message) }
	a.background.Go(func(ctx context.Context) { jobs.Run(ctx) })
	quarkJobs := mediaoutput.New(a.store, nil)
	quarkJobs.Quark = true
	quarkJobs.Report = jobs.Report
	a.background.Go(quarkJobs.Run)
	v1.GET("/processing/:kind/config", func(c *gin.Context) {
		kind := c.Param("kind")
		if kind != "strm" && kind != "scraping" && kind != "quark-strm" && kind != "strm-shared" && kind != "organize-shared" {
			fail(c, 404, "任务类型不存在")
			return
		}
		config, status, err := a.store.OutputJob(kind)
		if err != nil {
			fail(c, 500, "读取媒体处理配置失败")
			return
		}
		c.JSON(200, gin.H{"config": config, "status": status, "configured": config.Validate(kind) == nil})
	})
	v1.PUT("/processing/:kind/config", a.requireUser(), func(c *gin.Context) {
		kind := c.Param("kind")
		if kind != "strm" && kind != "scraping" && kind != "quark-strm" && kind != "strm-shared" && kind != "organize-shared" {
			fail(c, 404, "任务类型不存在")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		var config mediaoutput.Config
		if c.ShouldBindJSON(&config) != nil {
			fail(c, 400, "媒体处理设置格式无效")
			return
		}
		config.OutputDir = strings.TrimSpace(config.OutputDir)
		config.BaseURL = strings.TrimSpace(config.BaseURL)
		config.Cron = strings.TrimSpace(config.Cron)
		if kind == "quark-strm" && config.SourceID != "" {
			a.credentialMu.Lock()
			defer a.credentialMu.Unlock()
			if !quark.ValidID(config.SourceID) || config.SourceID == "0" {
				fail(c, 422, "请选择具体的夸克来源目录")
				return
			}
			client, e := a.quarkClient()
			if e != nil {
				fail(c, 422, e.Error())
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
			defer cancel()
			files := client.Files(ctx)
			f, e := files.GetFile(config.SourceID)
			if e != nil || !f.Directory {
				fail(c, 422, "请选择当前夸克账号可访问的来源目录")
				return
			}
			if e = files.ValidateLibrary(config.SourceID); e != nil {
				fail(c, 422, e.Error())
				return
			}
		}
		config, err := a.store.SaveOutputConfig(kind, config)
		if err != nil {
			switch {
			case errors.Is(err, store.ErrInvalidOutputConfig):
				fail(c, 400, err.Error())
			case errors.Is(err, store.ErrOutputBusy):
				fail(c, 409, err.Error())
			default:
				fail(c, 500, "保存媒体处理设置失败")
			}
			return
		}
		c.JSON(200, gin.H{"config": config, "configured": true})
	})
	v1.POST("/processing/:kind/run", func(c *gin.Context) {
		kind := c.Param("kind")
		if kind == "organize-shared" || kind == "strm-shared" {
			config, _, err := a.store.OutputJob(kind)
			if err != nil {
				fail(c, 500, "读取任务设置失败")
				return
			}
			var messages []string
			accepted := false
			for _, drive := range []string{"115", "quark"} {
				if !config.Drives.Selected(drive) {
					continue
				}
				label := "115"
				if drive == "quark" {
					label = "夸克"
				}
				switch {
				case kind == "organize-shared":
					err = a.triggerOrganize(drive)
				case drive == "quark":
					err = quarkJobs.Trigger("quark-strm")
				default:
					err = jobs.Trigger("strm")
				}
				if err != nil {
					messages = append(messages, label+"："+err.Error())
				} else {
					accepted = true
					messages = append(messages, label+" 已提交")
				}
			}
			if len(messages) == 0 {
				fail(c, 422, "请先在本任务设置中勾选网盘")
				return
			}
			message := strings.Join(messages, "；")
			if !accepted {
				fail(c, 422, message)
				return
			}
			c.JSON(202, gin.H{"message": message})
			return
		}
		if kind != "strm" && kind != "scraping" && kind != "quark-strm" {
			fail(c, 404, "任务类型不存在")
			return
		}
		if kind == "strm" && c.Request.ContentLength != 0 {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
			var body struct {
				BaseURL string `json:"baseUrl"`
			}
			if c.ShouldBindJSON(&body) != nil || strings.TrimSpace(body.BaseURL) == "" {
				fail(c, 400, "需要当前页面的播放服务地址")
				return
			}
			origin, err := mediaoutput.PlaybackOrigin(body.BaseURL)
			if err != nil {
				fail(c, 400, err.Error())
				return
			}
			if err = a.store.RememberPlaybackURL(origin); err != nil {
				fail(c, 500, "保存播放服务地址失败")
				return
			}
		}
		worker := jobs
		if kind == "quark-strm" {
			worker = quarkJobs
		}
		if err := worker.Trigger(kind); err != nil {
			fail(c, 422, err.Error())
			return
		}
		c.JSON(202, gin.H{"message": map[string]string{"quark-strm": "已触发夸克 STRM 生成任务。", "strm": "已触发 STRM 生成任务。", "scraping": "已触发手动刮削任务。"}[kind]})
	})

	// Signed file links grant access only to successfully generated files, never arbitrary IDs.
	streamLinks := &streamLinkCache{}
	streamSlots := make(chan struct{}, 4)
	quarkSlots := make(chan struct{}, 4)
	stream := func(c *gin.Context) {
		provider := "115"
		slots := streamSlots
		validID := pan115.ValidDirectory
		if c.FullPath() == "/api/stream/quark/:id" {
			provider = "quark"
			validID = quark.ValidID
			slots = quarkSlots
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("Referrer-Policy", "no-referrer")
		id, token := c.Param("id"), c.Query("token")
		if !validID(id) || len(token) != 64 {
			fail(c, 403, "播放链接无效")
			return
		}
		cookie, err := a.store.ReadSecret(provider, provider+".cookie")
		if err != nil {
			fail(c, 503, "网盘服务未配置")
			return
		}
		var account string
		var client *quark.Client
		if provider == "quark" {
			client, err = quark.New(cookie)
			if err == nil {
				account = client.AccountID()
			}
		} else {
			account, err = pan115.AccountID(cookie)
		}
		if err != nil {
			fail(c, 503, "网盘账号不可用")
			return
		}
		output, err := a.store.StreamOutput(account, id, token)
		if err != nil {
			fail(c, 403, "播放链接无效")
			return
		}
		if _, err = os.Stat(output.Path); err != nil {
			fail(c, 404, "STRM 文件不可用")
			return
		}
		ua := c.Request.UserAgent()
		requestContext := c.Request.Context()
		link, err := streamLinks.resolve(requestContext, []any{cookie, account, id, ua, output.File.Size, output.File.SHA1}, func() (string, error) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				return "", &streamResolveError{429, "播放地址解析繁忙，请稍后重试"}
			}
			// Shared resolution survives a cancelled HEAD/range probe, but is bounded.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(requestContext), 30*time.Second)
			defer cancel()
			if client != nil {
				source, err := client.Files(ctx).GetFile(id)
				if err != nil {
					return "", &streamResolveError{502, err.Error()}
				}
				if source.Directory || source.Size != output.File.Size || (output.File.SHA1 != "" && !strings.EqualFold(source.SHA1, output.File.SHA1)) {
					return "", &streamResolveError{409, "夸克文件已变化，请重新生成 STRM"}
				}
				link, err := client.Playback(ctx, id)
				if err != nil {
					return "", &streamResolveError{502, err.Error()}
				}
				return link, nil
			}
			gateway, err := a.downloads.Factory(ctx, cookie)
			if err != nil {
				return "", &streamResolveError{502, "连接 115 失败"}
			}
			if err = gateway.CheckAccount(); err != nil {
				return "", &streamResolveError{503, "115 账号校验失败"}
			}
			g, ok := gateway.(interface {
				StreamFile(string, string) (pan115.File, pan115.StreamLocation, error)
			})
			if !ok {
				return "", &streamResolveError{503, "115 播放服务不可用"}
			}
			source, location, err := g.StreamFile(id, ua)
			if err != nil {
				return "", &streamResolveError{502, "获取 115 播放地址失败"}
			}
			if source.Directory || source.ID != id || output.File.Size > 0 && source.Size != output.File.Size || output.File.SHA1 != "" && !strings.EqualFold(source.SHA1, output.File.SHA1) {
				return "", &streamResolveError{409, "来源文件已变化，请重新生成 STRM"}
			}
			if !pan115.ValidStreamURL(location.URL) {
				return "", &streamResolveError{502, "播放地址不可用"}
			}
			return location.URL, nil
		})
		if err != nil {
			if c.Request.Context().Err() != nil {
				return
			}
			var resolution *streamResolveError
			if errors.As(err, &resolution) {
				fail(c, resolution.status, resolution.message)
			} else {
				fail(c, 502, "获取播放地址失败")
			}
			return
		}
		// The player keeps its own UA and Range headers when following the redirect.
		// Do not forward account cookies or download headers to the client.
		c.Header("Location", link)
		c.Status(http.StatusFound)
	}
	router.GET("/api/stream/115/:id", stream)
	router.HEAD("/api/stream/115/:id", stream)
	router.GET("/api/stream/quark/:id", stream)
	router.HEAD("/api/stream/quark/:id", stream)
}
