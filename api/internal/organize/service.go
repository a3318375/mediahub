package organize

import (
	"context"
	"fmt"
	"log"
	"mediahub/internal/download"
	"mediahub/internal/pan115"
	"mediahub/internal/quark"
	"strings"
	"sync"
	"time"
)

type Repository interface {
	OrganizeSchedule() (Schedule, error)
	ReadSecret(string, string) (string, error)
	OrganizeRules() ([]Rule, error)
	OrganizeRule(string) (Rule, error)
	OrganizePlans(bool) ([]Plan, error)
	InterruptedInstalls(rule string) ([]Plan, error)
	OrganizePlan(string) (Plan, error)
	CreateOrganizePlan(Plan) (Plan, error)
	SaveOrganizePlan(Plan) error
	OrganizeRan(string, string) (bool, error)
	OrganizeLookup(string) Lookup
	QuarkSavedItems(account, inboxID string) ([]TransferReceipt, error)
}
type Service struct {
	Quark   bool
	Resolve func(context.Context, download.MediaContext, pan115.File) (download.MediaContext, error)
	Store   Repository
	Factory download.Factory
	mu      sync.Mutex
	wakeMu  sync.Mutex
	wake    chan struct{}
}

func (s *Service) gateway(ctx context.Context, account string) (pan115.FileGateway, error) {
	if s.Quark != strings.HasPrefix(account, "quark:") {
		return nil, fmt.Errorf("整理规则不属于当前网盘")
	}
	if s.Quark {
		cookie, err := s.Store.ReadSecret("quark", "quark.cookie")
		if err != nil {
			return nil, fmt.Errorf("请先配置夸克 Cookie")
		}
		client, err := quark.New(cookie)
		if err != nil {
			return nil, err
		}
		if account != client.AccountID() {
			return nil, fmt.Errorf("夸克账号已变更，请重新保存整理目录")
		}
		return client.Files(ctx), nil
	}
	cookie, e := s.Store.ReadSecret("115", "115.cookie")
	if e != nil {
		return nil, e
	}
	current, e := pan115.AccountID(cookie)
	if e != nil {
		return nil, e
	}
	if current != account {
		return nil, fmt.Errorf("115 账号已变更，请重新保存整理规则")
	}
	g, e := s.Factory(ctx, cookie)
	if e != nil {
		return nil, e
	}
	files, ok := g.(pan115.FileGateway)
	if !ok {
		return nil, fmt.Errorf("115 文件操作不可用")
	}
	traced := &tracedFiles{FileGateway: files, service: s}
	if e = traced.CheckAccount(); e != nil {
		return nil, pan115.SafeError(e)
	}
	return traced, nil
}
func (s *Service) drive() string {
	if s.Quark {
		return "quark"
	}
	return "115"
}
func (s *Service) Preview(ctx context.Context, id string) (Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preview(ctx, id, "", false)
}
func (s *Service) preview(ctx context.Context, id, date string, execute bool) (Plan, error) {
	started := time.Now()
	r, e := s.Store.OrganizeRule(id)
	if e != nil {
		return Plan{}, e
	}
	s.trace("开始整理 rule=%s name=%q source=%s mode=%s", r.ID, r.Name, r.SourceID, map[bool]string{true: "执行", false: "预览"}[execute])
	g, e := s.gateway(ctx, r.AccountID)
	if e != nil {
		return Plan{}, e
	}
	if files, ok := g.(*quark.Files); ok {
		if e := files.ValidateDirectories(r.SourceID, r.TargetID); e != nil {
			return Plan{}, e
		}
	}
	lookup := s.Store.OrganizeLookup(r.AccountID)
	lookupFile := func(ctx context.Context, f pan115.File) (Binding, error) {
		b, err := lookup(ctx, f)
		if err != nil {
			return b, err
		}
		if b.Media.Title == "" && r.Binding != nil {
			b.Media = *r.Binding
		}
		if b.Media.Type == "" && r.TypeHint != "auto" {
			b.Media.Type = r.TypeHint
		}
		if s.Resolve != nil {
			b.Media, err = s.Resolve(ctx, b.Media, f)
		}
		return b, err
	}
	var receipts []TransferReceipt
	if s.Quark {
		receipts, e = s.Store.QuarkSavedItems(r.AccountID, r.SourceID)
		if e != nil {
			return Plan{}, e
		}
	}
	p, e := preview(ctx, g, r, lookupFile, nil, false, receipts, lookup)
	if e != nil {
		s.trace("整理检测失败 rule=%s elapsed=%s reason=%q", r.ID, time.Since(started).Round(time.Millisecond), e.Error())
		return p, e
	}
	p.Mode = "manual"
	if date != "" {
		p.Mode = "scheduled"
		p.RunDate = date
	}
	if execute {
		p.State = "running"
	}
	p, e = s.Store.CreateOrganizePlan(p)
	if e == nil {
		s.trace("整理检测完成 plan=%s actions=%d issues=%d elapsed=%s", p.ID, len(p.Actions), len(p.Issues), time.Since(started).Round(time.Millisecond))
		for _, issue := range p.Issues {
			s.trace("跳过文件 plan=%s file=%q id=%s code=%s reason=%q", p.ID, issue.File.Name, issue.File.ID, issue.Code, issue.Message)
		}
	}
	return p, e
}
func (s *Service) Start(id string) (Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, e := s.Store.OrganizePlan(id)
	if e != nil {
		return p, e
	}
	r, e := s.Store.OrganizeRule(p.Rule.ID)
	if e != nil {
		return p, e
	}
	schedule, err := s.Store.OrganizeSchedule()
	if err != nil {
		return p, err
	}
	drive := "115"
	if strings.HasPrefix(r.AccountID, "quark:") {
		drive = "quark"
	}
	if !schedule.Drives.Selected(drive) {
		return p, fmt.Errorf("此网盘未勾选整理")
	}
	if r.Version != p.Rule.Version || r.AccountID != p.Rule.AccountID {
		return p, ErrConflict
	}
	if p.State != "preview" && p.State != "paused" {
		return p, ErrConflict
	}
	running, err := s.Store.OrganizePlans(true)
	if err != nil {
		return p, err
	}
	for _, other := range running {
		if other.ID == p.ID || other.Rule.AccountID != p.Rule.AccountID {
			continue
		}
		for _, existing := range other.Actions {
			for _, action := range p.Actions {
				if existing.Source.ID == action.Source.ID && existing.State != "completed" && existing.State != "conflict" {
					return p, fmt.Errorf("该文件正在其他整理任务中处理，请稍后刷新")
				}
			}
		}
	}
	p.State = "running"
	p.Error = ""
	e = s.Store.SaveOrganizePlan(p)
	if e == nil {
		p, e = s.Store.OrganizePlan(id)
	}
	return p, e
}
func (s *Service) wakeChannel() chan struct{} {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

func (s *Service) Trigger() {
	s.trace("收到手动整理请求，唤醒整理队列")
	select {
	case s.wakeChannel() <- struct{}{}:
	default:
	}
}

func (s *Service) Run(ctx context.Context, report func(string)) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	wake := s.wakeChannel()
	manual := false
	for {
		e := s.tick(ctx, manual)
		if e != nil && ctx.Err() == nil && report != nil {
			report("公共整理任务处理失败，请查看整理计划")
		}
		if e != nil {
			s.trace("整理执行异常 reason=%q", e.Error())
		}
		// Continue persisted work immediately; the minute ticker only schedules new runs.
		active, activeErr := s.Store.OrganizePlans(true)
		count := 0
		for _, p := range active {
			if strings.HasPrefix(p.Rule.AccountID, "quark:") == s.Quark {
				count++
			}
		}
		if count > 0 {
			schedule, err := s.Store.OrganizeSchedule()
			if err != nil || !schedule.Drives.Selected(s.drive()) {
				count = 0
			}
		}
		if activeErr == nil && count > 0 && ctx.Err() == nil {
			s.trace("整理计划尚未完成 active_plans=%d，立即继续，不等待分钟调度", count)
			if e != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
			manual = false
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			manual = false
		case <-wake:
			manual = true
		}
	}
}
func (s *Service) Tick(ctx context.Context) error {
	return s.tick(ctx, false)
}

func (s *Service) tick(ctx context.Context, manual bool) error {
	if notifier, ok := s.Store.(interface{ NotifyProcessing() }); ok && !s.Quark {
		defer notifier.NotifyProcessing()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	schedule, e := s.Store.OrganizeSchedule()
	if e != nil || !schedule.Drives.Selected(s.drive()) {
		return e
	}
	rules, e := s.Store.OrganizeRules()
	if e != nil {
		return e
	}
	now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600))
	running, e := s.Store.OrganizePlans(true)
	if e != nil {
		return e
	}
	activeRules := map[string]bool{}
	for _, plan := range running {
		activeRules[plan.Rule.ID] = true
	}
	for _, r := range rules {
		if strings.HasPrefix(r.AccountID, "quark:") != s.Quark || s.Quark && r.TargetID == "" {
			continue
		}
		if r.Simple {
			r.Cron, r.DailyAt, r.Enabled = schedule.Cron, "", schedule.Cron != ""
		}
		date := DueSlot(r, now)
		force := manual && r.Simple
		if date == "" && !force || activeRules[r.ID] {
			continue
		}
		if force {
			date = ""
		}
		ran, e := s.Store.OrganizeRan(r.ID, date)
		if e != nil {
			return e
		}
		if ran && !force {
			continue
		}
		interrupted, err := s.Store.InterruptedInstalls(r.ID)
		if err != nil {
			return err
		}
		for _, p := range interrupted {
			p.State, p.Error = "running", ""
			if err = s.runPlan(ctx, p); err != nil {
				return err
			}
		}
		if _, e = s.preview(ctx, r.ID, date, true); e != nil {
			if s.Quark && ctx.Err() == nil {
				mode := "manual"
				if date != "" {
					mode = "scheduled"
				}
				_, saveErr := s.Store.CreateOrganizePlan(Plan{Rule: r, State: "failed", Mode: mode, RunDate: date, Error: e.Error()})
				if saveErr != nil {
					return saveErr
				}
			}
			return e
		}
	}
	plans, e := s.Store.OrganizePlans(true)
	if e != nil {
		return e
	}
	for _, p := range plans {
		if strings.HasPrefix(p.Rule.AccountID, "quark:") != s.Quark {
			continue
		}
		if err := s.runPlan(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) runPlan(ctx context.Context, p Plan) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	r, e := s.Store.OrganizeRule(p.Rule.ID)
	if e != nil {
		return e
	}
	if r.Version != p.Rule.Version {
		p.State = "paused"
		p.Error = "整理规则已变更，请重新预览"
		if e = s.Store.SaveOrganizePlan(p); e != nil {
			return e
		}
		return nil
	}
	g, e := s.gateway(ctx, p.Rule.AccountID)
	if e != nil {
		p.State = "paused"
		p.Error = "网盘账号或连接异常，请核对后恢复"
		if e = s.Store.SaveOrganizePlan(p); e != nil {
			return e
		}
		return nil
	}
	for i := range p.Actions {
		a := &p.Actions[i]
		if a.State == "completed" || a.State == "conflict" {
			continue
		}
		started := time.Now()
		s.trace("开始整理文件 plan=%s file=%q id=%s original=%v offset=%d episode=%v target=%q", p.ID, a.Source.Name, a.ID, a.Media.OriginalEpisodes, a.Media.Offset, a.Media.Episodes, a.TargetName)
		if e = s.execute(ctx, g, &p, i); e != nil {
			s.trace("整理文件失败 plan=%s file=%q stage=%s elapsed=%s reason=%q", p.ID, a.Source.Name, a.State, time.Since(started).Round(time.Millisecond), e.Error())
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.State = "paused"
			a.Error = e.Error()
			p.Error = a.Source.Name + "：" + a.Error
			if err := s.save(&p); err != nil {
				return err
			}
			continue
		}
		s.trace("整理文件完成 plan=%s file=%q elapsed=%s", p.ID, a.Source.Name, time.Since(started).Round(time.Millisecond))
		fresh, e := s.Store.OrganizePlan(p.ID)
		if e != nil {
			return e
		}
		p = fresh
	}
	if p.State == "running" {
		pending := false
		for _, a := range p.Actions {
			if a.State != "completed" && a.State != "conflict" {
				pending = true
			}
		}
		if pending {
			return nil
		}
		p.State = "completed"
		if e = s.cleanupEmptyDirectories(ctx, g, p.Rule); e != nil {
			p.Issues = append(p.Issues, Issue{Code: "cleanup", Message: "空目录清理未完成：" + e.Error()})
		}
		for _, a := range p.Actions {
			if a.State == "conflict" {
				p.State = "completed_with_issues"
			}
		}
		if len(p.Issues) > 0 {
			p.State = "completed_with_issues"
		}
		if e = s.Store.SaveOrganizePlan(p); e != nil {
			return e
		}
		completed, conflicts := 0, 0
		for _, a := range p.Actions {
			if a.State == "completed" {
				completed++
			}
			if a.State == "conflict" {
				conflicts++
			}
		}
		s.trace("整理计划结束 plan=%s state=%s files=%d completed=%d conflicts=%d issues=%d", p.ID, p.State, len(p.Actions), completed, conflicts, len(p.Issues))
	}
	return nil
}

func (s *Service) trace(format string, args ...any) {
	log.Printf("[整理] "+format, args...)
}
func (s *Service) save(p *Plan) error {
	if e := s.Store.SaveOrganizePlan(*p); e != nil {
		return e
	}
	p.Revision++
	return nil
}
func (s *Service) execute(ctx context.Context, g pan115.FileGateway, p *Plan, index int) error {
	rule, e := s.Store.OrganizeRule(p.Rule.ID)
	if e != nil {
		return e
	}
	if rule.Version != p.Rule.Version {
		return fmt.Errorf("规则或作品绑定已变更，请重新预览")
	}
	a := &p.Actions[index]
	f, e := g.GetFile(a.Source.ID)
	if e != nil {
		return pan115.SafeError(e)
	}
	if f.Directory || f.Size != a.Source.Size || a.Source.SHA1 != "" && !strings.EqualFold(f.SHA1, a.Source.SHA1) {
		return fmt.Errorf("文件内容已变更，请重新预览")
	}
	if a.TargetParentID == "" {
		parent := a.TargetRootID
		workIndex := 0
		if rule.Simple {
			workIndex = 1
		}
		for index, name := range a.TargetDirectories {
			if e = ctx.Err(); e != nil {
				return e
			}
			list, e := g.ListFiles(parent)
			if e != nil {
				return pan115.SafeError(e)
			}
			id := ""
			for _, candidate := range list {
				if strings.EqualFold(candidate.Name, name) {
					if !candidate.Directory || id != "" {
						return fmt.Errorf("目标目录名称冲突")
					}
					id = candidate.ID
				}
			}
			if id == "" && index == workIndex {
				if existing, found := previousWorkFolder(name, list); found {
					id = existing.ID
					a.TargetDirectories[index] = existing.Name
				}
			}
			if id == "" {
				folder, e := g.CreateDirectory(parent, name)
				if e != nil {
					return pan115.SafeError(e)
				}
				if !folder.Directory || folder.ParentID != parent {
					return fmt.Errorf("新建目标目录返回异常")
				}
				id = folder.ID
			}
			parent = id
		}
		a.TargetParentID = parent
		if e = s.save(p); e != nil {
			return e
		}
	}
	if f.ParentID != a.Source.ParentID && f.ParentID != a.TargetParentID {
		return fmt.Errorf("来源文件已被其他操作移动")
	}
	if f.Name != a.Source.Name && f.Name != a.TargetName && f.Name != ".mediahub-"+a.ID+".incoming" {
		return fmt.Errorf("来源文件已被其他操作改名")
	}
	list, e := g.ListFiles(a.TargetParentID)
	if e != nil {
		return pan115.SafeError(e)
	}
	// A confirmed episode uses the same resumable replacement as 115.
	// Ambiguous identities on Quark still need manual conflict resolution.
	if s.Quark && !(a.Media.Type == "tv" && a.Media.Provider == "tmdb" && a.Media.ProviderID != "" && len(a.Media.Episodes) == 1) {
		for _, other := range list {
			if other.ID != f.ID && (strings.EqualFold(other.Name, a.TargetName) || sameEdition(a, other)) {
				a.State = "conflict"
				a.Error = "目标已有同名文件或同一版本，已保留两份文件"
				return s.save(p)
			}
		}
	} else if err := s.prepareReplacements(p, a, list); err != nil {
		return err
	}
	stage := len(a.Replaced) > 0 || f.Name == ".mediahub-"+a.ID+".incoming"
	if !stage && f.Name != a.TargetName {
		siblings, err := g.ListFiles(f.ParentID)
		if err != nil {
			return pan115.SafeError(err)
		}
		for _, other := range siblings {
			if other.ID != f.ID && strings.EqualFold(other.Name, a.TargetName) {
				stage = true
				break
			}
		}
	}
	if stage {
		if a.State != "installing" {
			a.State = "installing"
			if err := s.save(p); err != nil {
				return err
			}
		}
		if err := installReplacement(g, a, f); err != nil {
			return err
		}
	} else {
		if f.Name != a.TargetName {
			a.State = "renaming"
			if e = s.save(p); e != nil {
				return e
			}
			if e = g.RenameFile(f.ID, a.TargetName); e != nil {
				return pan115.SafeError(e)
			}
			f, e = g.GetFile(f.ID)
			if e != nil {
				return pan115.SafeError(e)
			}
			if f.Name != a.TargetName {
				return fmt.Errorf("改名结果尚未确认")
			}
		}
		a.State = "renamed"
		if e = s.save(p); e != nil {
			return e
		}
		if f.ParentID != a.TargetParentID {
			a.State = "moving"
			if e = s.save(p); e != nil {
				return e
			}
			if e = g.MoveFile(f.ID, a.TargetParentID); e != nil {
				return pan115.SafeError(e)
			}
		}
	}
	f, e = g.GetFile(f.ID)
	if e != nil {
		return pan115.SafeError(e)
	}
	if f.ParentID != a.TargetParentID || f.Name != a.TargetName {
		return fmt.Errorf("移动结果尚未确认")
	}
	if len(a.Replaced) > 0 {
		// The winner is already in its final location. A missing loser on retry
		// means the previous deletion reached the drive.
		remaining, err := g.ListFiles(a.TargetParentID)
		if err != nil {
			return pan115.SafeError(err)
		}
		for _, old := range a.Replaced {
			for _, current := range remaining {
				if current.ID == old.ID && !current.Directory {
					remover, ok := g.(interface{ DeleteFile(string) error })
					if !ok {
						return fmt.Errorf("当前网盘不支持文件替换")
					}
					if err := remover.DeleteFile(old.ID); err != nil {
						return pan115.SafeError(err)
					}
				}
			}
		}
	}
	a.State = "completed"
	a.Error = ""
	return s.save(p)
}
