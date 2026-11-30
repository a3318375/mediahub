package httpapi

import (
	"context"
	"fmt"
	"mediahub/internal/discovery"
	"mediahub/internal/download"
	"mediahub/internal/organize"
	"mediahub/internal/pan115"
	"strconv"
)

// A cached or explicitly bound identity can be used while providers are offline.
func (a *API) resolveOrganizeMedia(ctx context.Context, m download.MediaContext, f pan115.File) (download.MediaContext, error) {
	if !organize.IsVideo(f.Name) {
		return m, nil
	}
	if m.Title != "" && m.Type != "" && (m.ProviderID != "" || m.BangumiID != "" || m.MikanID != "" || m.Provider == "manual") {
		return m, nil
	}
	title, kind, year := organize.Guess(f.Name, "auto")
	if m.Type != "" {
		kind = m.Type
	}
	if m.Year > 0 {
		year = m.Year
	}
	if title == "" {
		return m, fmt.Errorf("文件名无法识别作品")
	}
	queryKind := kind
	if kind == "anime" || kind == "program" {
		queryKind = "tv"
	}
	q := discovery.Query{MediaType: queryKind, Search: title, Page: 1, PageSize: 20, Locale: "zh-CN"}
	if year > 0 {
		q.Year = strconv.Itoa(year)
	}
	sources := []string{"tmdb"}
	if kind != "movie" {
		sources = append(sources, "bangumi")
	}
	var lastErr error
	for _, source := range sources {
		query := q
		if source == "bangumi" {
			query.MediaType = "anime"
			query.Year = ""
		}
		page, err := a.discoveryService().Discover(ctx, source, query)
		if err != nil {
			lastErr = err
			continue
		}
		var matches []download.MediaContext
		for _, item := range page.Items {
			if organize.NormalTitle(item.Title) != organize.NormalTitle(title) && organize.NormalTitle(item.OriginalTitle) != organize.NormalTitle(title) {
				continue
			}
			if year != 0 && (item.Year == nil || *item.Year != year) {
				continue
			}
			candidate := m
			candidate.Title, candidate.Type, candidate.Provider, candidate.ProviderID = item.Title, kind, source, item.ProviderID
			if item.Year != nil {
				candidate.Year = *item.Year
			}
			if source == "bangumi" {
				candidate.Type = "anime"
				candidate.BangumiID = item.ProviderID
			}
			matches = append(matches, candidate)
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return m, fmt.Errorf("%s 有多个同名作品：%s", source, title)
		}
		lastErr = fmt.Errorf("没有找到匹配的作品：%s", title)
	}
	return m, lastErr
}
