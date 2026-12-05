package organize

import (
	"context"
	"fmt"
	"mediahub/internal/pan115"
)

type emptyDirectoryGateway interface {
	DeleteEmptyDirectory(string) error
}

func (s *Service) cleanupEmptyDirectories(ctx context.Context, g pan115.FileGateway, rule Rule) error {
	if s.Quark {
		return nil
	}
	remover, ok := g.(emptyDirectoryGateway)
	if !ok {
		return fmt.Errorf("115 空目录清理不可用")
	}
	source, err := g.GetFile(rule.SourceID)
	if err != nil {
		return pan115.SafeError(err)
	}
	if !source.Directory || source.ID != rule.SourceID || rule.SourceID == "0" {
		return fmt.Errorf("空目录清理需要有效的未整理目录")
	}
	rules, err := s.Store.OrganizeRules()
	if err != nil {
		return err
	}
	protected := map[string]bool{"0": true, rule.SourceID: true}
	for _, r := range rules {
		if r.AccountID != rule.AccountID {
			continue
		}
		protected[r.SourceID] = true
		for _, id := range r.Targets() {
			protected[id] = true
		}
	}
	visited := map[string]bool{}
	var clean func(string, int) error
	clean = func(id string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[id] {
			return fmt.Errorf("空目录扫描遇到重复目录")
		}
		visited[id] = true
		items, err := g.ListFiles(id)
		if err != nil {
			return pan115.SafeError(err)
		}
		for _, f := range items {
			if f.ParentID != id {
				return fmt.Errorf("目录父级不匹配，停止清理")
			}
			if !f.Directory || protected[f.ID] || legacyReplacementDir.MatchString(f.Name) {
				continue
			}
			if rule.Recursive {
				if err := clean(f.ID, depth+1); err != nil {
					return err
				}
			}
			if depth == 0 {
				switch f.Name {
				case "电影", "电视剧", "动漫", "节目", "待识别":
					continue
				}
			}
			// Re-read immediately before deletion; never delete a directory with remaining files.
			current, err := g.GetFile(f.ID)
			if err != nil {
				return pan115.SafeError(err)
			}
			if !current.Directory || current.ParentID != id {
				return fmt.Errorf("目录已变更，停止清理")
			}
			remaining, err := g.ListFiles(f.ID)
			if err != nil {
				return pan115.SafeError(err)
			}
			if len(remaining) == 0 {
				if err := remover.DeleteEmptyDirectory(f.ID); err != nil {
					return pan115.SafeError(err)
				}
			}
		}
		return nil
	}
	return clean(rule.SourceID, 0)
}
