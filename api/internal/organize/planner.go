package organize

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"mediahub/internal/download"
	"mediahub/internal/pan115"
)

// Lookup supplies cached metadata for a file found on the drive.
type Lookup func(context.Context, pan115.File) (Binding, error)

func Preview(ctx context.Context, g pan115.FileReader, r Rule, lookup Lookup) (Plan, error) {
	return preview(ctx, g, r, lookup, nil, false, nil, nil)
}

// PreviewFiles verifies only known pending artifacts instead of crawling the drive.
func PreviewFiles(ctx context.Context, g pan115.FileReader, r Rule, lookup Lookup, candidates []pan115.File) (Plan, error) {
	return preview(ctx, g, r, lookup, candidates, true, nil, nil)
}

func preview(ctx context.Context, g pan115.FileReader, r Rule, lookup Lookup, candidates []pan115.File, targeted bool, receipts []TransferReceipt, cached Lookup) (Plan, error) {
	p := Plan{Rule: r, State: "preview", Actions: []Action{}, Issues: []Issue{}}
	if err := ValidateRule(r); err != nil {
		return p, err
	}
	if err := g.CheckAccount(); err != nil {
		return p, pan115.SafeError(err)
	}
	source, err := g.GetFile(r.SourceID)
	if err != nil {
		return p, pan115.SafeError(err)
	}
	if !source.Directory {
		return p, fmt.Errorf("未整理目录不是文件夹")
	}
	targets := map[string]bool{}
	for _, id := range r.Targets() {
		targets[id] = true
		f, e := g.GetFile(id)
		if e != nil {
			return p, pan115.SafeError(e)
		}
		if !f.Directory {
			return p, fmt.Errorf("目标不是文件夹")
		}
	}
	// A source inside any target could consume already organized media.
	ancestor := source
	seen := map[string]bool{}
	for ancestor.ParentID != "" && ancestor.ParentID != "0" {
		if seen[ancestor.ID] {
			return p, fmt.Errorf("目录层级异常")
		}
		seen[ancestor.ID] = true
		if targets[ancestor.ParentID] {
			return p, fmt.Errorf("未整理目录不能位于目标目录内")
		}
		ancestor, err = g.GetFile(ancestor.ParentID)
		if err != nil {
			return p, pan115.SafeError(err)
		}
	}
	files := []pan115.File{}
	visited := map[string]bool{}
	parentTitles := map[string]string{}
	folders := map[string]pan115.File{}
	incompleteRoots := map[string]bool{}
	var scan func(string, string) error
	scan = func(id, top string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if visited[id] {
			return fmt.Errorf("扫描目录重复")
		}
		visited[id] = true
		list, e := g.ListFiles(id)
		if e != nil {
			return pan115.SafeError(e)
		}
		for _, f := range list {
			if f.ParentID != id {
				return fmt.Errorf("网盘文件父目录不匹配")
			}
			if f.Directory {
				if r.Recursive && !targets[f.ID] && !legacyReplacementDir.MatchString(f.Name) {
					if len(receipts) > 0 && !visited[f.ID] {
						folders[f.ID] = f
					}
					parentTitles[f.ID] = f.Name
					if nonTitleFolder.MatchString(f.Name) {
						parentTitles[f.ID] = parentTitles[id]
					}
					root := top
					if id == r.SourceID {
						root = f.ID
					}
					if e = scan(f.ID, root); e != nil {
						incompleteRoots[root] = true
						if ctx.Err() != nil {
							return ctx.Err()
						}
						p.Issues = append(p.Issues, Issue{f, "source", e.Error()})
					}
				}
				continue
			}
			files = append(files, f)
		}
		return nil
	}
	if targeted {
		parents := map[string]pan115.File{source.ID: source}
		listings := map[string]map[string]pan115.File{}
		seenFiles := map[string]bool{}
		for _, candidate := range candidates {
			if err = ctx.Err(); err != nil {
				return p, err
			}
			if seenFiles[candidate.ID] {
				continue
			}
			seenFiles[candidate.ID] = true
			var f pan115.File
			var e error
			found := false
			if candidate.ParentID != "" {
				listing, ok := listings[candidate.ParentID]
				if !ok {
					var items []pan115.File
					items, e = g.ListFiles(candidate.ParentID)
					if e != nil {
						return p, pan115.SafeError(e)
					}
					listing = map[string]pan115.File{}
					for _, item := range items {
						if item.ParentID != candidate.ParentID {
							return p, fmt.Errorf("网盘文件父目录不匹配")
						}
						listing[item.ID] = item
					}
					listings[candidate.ParentID] = listing
				}
				f, found = listing[candidate.ID]
			}
			if !found {
				f, e = g.GetFile(candidate.ID)
			}
			if e != nil {
				if ctx.Err() != nil {
					return p, ctx.Err()
				}
				reason := "按文件 ID 查询失败：" + pan115.SafeError(e).Error()
				if listing, ok := listings[candidate.ParentID]; ok {
					reason = fmt.Sprintf("原目录列出 %d 项，未找到该文件。%s", len(listing), reason)
				}
				p.Issues = append(p.Issues, Issue{candidate, "source", reason})
				continue
			}
			id, eligible := f.ParentID, false
			seen := map[string]bool{}
			for depth := 0; id != "" && id != "0"; depth++ {
				if targets[id] {
					break
				}
				if id == r.SourceID {
					eligible = true
					break
				}
				if !r.Recursive || depth >= 8 || seen[id] {
					break
				}
				seen[id] = true
				parent, ok := parents[id]
				if !ok {
					parent, e = g.GetFile(id)
					if e != nil {
						return p, pan115.SafeError(e)
					}
					parents[id] = parent
				}
				if !parent.Directory {
					break
				}
				id = parent.ParentID
			}
			if eligible && !f.Directory {
				files = append(files, f)
			} else if !f.Directory {
				p.Issues = append(p.Issues, Issue{f, "scope", "文件不在此规则的未整理目录内，或位于目标/排除目录"})
			}
		}
	} else if err = scan(r.SourceID, ""); err != nil {
		return p, err
	}
	issue := func(f pan115.File, code, message string) { p.Issues = append(p.Issues, Issue{f, code, message}) }
	matches := matchTransferredFiles(receipts, files, folders, r.SourceID, incompleteRoots)
	videos := map[string]int{}
	for _, f := range files {
		if !IsVideo(f.Name) {
			continue
		}
		if f.Size <= 0 || incomplete(f.Name) {
			issue(f, "not_ready", "文件尚未就绪")
			continue
		}
		b := Binding{}
		if receipt, ok := matches[f.ID]; ok {
			if receipt.conflict {
				issue(f, "binding", "转存回执中的作品身份与包内文件或其他回执冲突，请手动核对")
				continue
			}
			b.Media = receipt.media
			if cached != nil {
				previous, e := cached(ctx, f)
				if e != nil {
					issue(f, "binding", e.Error())
					continue
				}
				if previous.Media.Title != "" && !sameReceiptWork(previous.Media, b.Media) {
					issue(f, "binding", "已有作品绑定与夸克转存回执冲突，请手动核对")
					continue
				}
			}
		} else if lookup != nil {
			query := f
			if title, _, _ := Guess(f.Name, "auto"); title == "" && parentTitles[f.ParentID] != "" {
				query.Name = parentTitles[f.ParentID] + " " + f.Name
			}
			b, err = lookup(ctx, query)
			if err != nil {
				issue(f, "binding", err.Error())
				continue
			}
		}
		m := b.Media
		if m.Title == "" && r.Binding != nil {
			m = *r.Binding
		}
		if m.Title == "" {
			issue(f, "identity", "作品身份未确认，请绑定作品信息")
			continue
		}
		m, err = mediaForFile(m, f.Name)
		if err != nil {
			issue(f, "episode", err.Error())
			continue
		}
		root := r.Target(m.Type)
		if root == "" {
			issue(f, "target", "此媒体类型没有目标目录")
			continue
		}
		dirs, name, e := naming(r, m, f.Name)
		if e != nil {
			issue(f, "name", e.Error())
			continue
		}
		a := Action{ID: f.ID, Source: f, TargetRootID: root, TargetDirectories: dirs, TargetName: name, Media: m, State: "planned"}
		videos[f.ParentID+"/"+strings.TrimSuffix(f.Name, path.Ext(f.Name))] = len(p.Actions)
		p.Actions = append(p.Actions, a)
	}
	for _, f := range files {
		if !subtitleExtensions[strings.ToLower(path.Ext(f.Name))] {
			continue
		}
		stem := strings.TrimSuffix(f.Name, path.Ext(f.Name))
		matches := []struct {
			index  int
			suffix string
		}{}
		for key, index := range videos {
			prefix := f.ParentID + "/"
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			base := strings.TrimPrefix(key, prefix)
			if stem == base {
				matches = append(matches, struct {
					index  int
					suffix string
				}{index, ""})
			} else if strings.HasPrefix(stem, base+".") {
				suffix := strings.TrimPrefix(stem, base)
				if subtitleSuffix.MatchString(strings.TrimPrefix(suffix, ".")) {
					matches = append(matches, struct {
						index  int
						suffix string
					}{index, suffix})
				}
			}
		}
		if len(matches) != 1 {
			issue(f, "subtitle", "字幕无法唯一对应视频")
			continue
		}
		if f.Size <= 0 || incomplete(f.Name) {
			issue(f, "not_ready", "字幕尚未就绪")
			continue
		}
		match := matches[0]
		a := p.Actions[match.index]
		a.ID = f.ID
		a.Source = f
		a.TargetName = strings.TrimSuffix(a.TargetName, path.Ext(a.TargetName)) + match.suffix + path.Ext(f.Name)
		p.Actions = append(p.Actions, a)
	}
	// If the inbox itself contains multiple versions, install them in upload
	// order, so the newest remains. Numeric 115 IDs break timestamp ties.
	sort.SliceStable(p.Actions, func(i, j int) bool {
		a, b := p.Actions[i].Source, p.Actions[j].Source
		if a.CreatedAt != b.CreatedAt {
			return a.CreatedAt < b.CreatedAt
		}
		if len(a.ID) != len(b.ID) {
			return len(a.ID) < len(b.ID)
		}
		return a.ID < b.ID
	})
	return p, nil
}

var nonTitleFolder = regexp.MustCompile(`(?i)^(?:Season[ _.-]*[0-9]+|S[0-9]+|第[0-9一二三四五六七八九十]+季|mediahub-[a-f0-9]+|电影|电视剧|动漫|节目|待识别)$`)

// Older single-episode replacements may still have staged files in tmp/tv-<id>.
var legacyReplacementDir = regexp.MustCompile(`^tv-[0-9a-f]{24}$`)

func incomplete(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, ".part.") || strings.Contains(n, ".tmp.") || strings.HasSuffix(n, ".!qb")
}

// MetadataForArtifact avoids assigning one episode to every file in a batch.
func MetadataForArtifact(t download.Task, f pan115.File) (Binding, error) {
	found := false
	videos := 0
	for _, a := range t.Artifacts {
		if IsVideo(a.Name) {
			videos++
		}
		if a.ID == f.ID {
			found = true
		}
	}
	if !found {
		return Binding{}, nil
	}
	if t.State != "completed" {
		return Binding{}, fmt.Errorf("下载仍未确认完成")
	}
	var m download.MediaContext
	for _, ref := range t.References {
		candidate := ref.Media
		if candidate.Title == "" {
			continue
		}
		if m.Title != "" && (NormalTitle(m.Title) != NormalTitle(candidate.Title) || m.Type != candidate.Type || m.ProviderID != candidate.ProviderID) {
			return Binding{}, fmt.Errorf("下载任务关联多个作品，请明确绑定")
		}
		m = candidate
	}
	if videos > 1 {
		if m.Type == "movie" {
			return Binding{}, fmt.Errorf("电影合集需要逐文件绑定作品")
		}
		m.Episodes = nil
		m.OriginalEpisodes = nil
	}
	for _, a := range t.Artifacts {
		if a.ID == f.ID {
			return Binding{Media: m, Ready: true, Size: a.Size, SHA1: a.SHA1}, nil
		}
	}
	return Binding{}, nil
}
