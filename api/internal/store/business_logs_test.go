package store

import (
	"errors"
	"mediahub/internal/anime"
	"mediahub/internal/download"
	"mediahub/internal/mediaoutput"
	"mediahub/internal/pan115"
	"testing"
)

func TestBusinessLogsExcludeRequestsAndDeduplicateStates(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.RecordLog("api", "INFO", "GET /api/health"); err != nil {
		t.Fatal(err)
	}
	sub, err := db.CreateAnime(anime.Draft{Title: "测试作品", BangumiID: "1", Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	logs, err := db.ListLogs("", "", "", 100)
	if err != nil || len(logs) != 1 || logs[0].Message != "添加订阅：《测试作品》" {
		t.Fatalf("%+v %v", logs, err)
	}
	sub.LastCheckedAt = "2026-10-14T12:00:00Z"
	if _, err = db.SaveAnimeRefresh(sub); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveAnimeRefresh(sub); err != nil {
		t.Fatal(err)
	}
	logs, err = db.ListLogs("", "刷新", "", 100)
	if err != nil || len(logs) != 1 {
		t.Fatalf("refresh duplicated: %+v %v", logs, err)
	}
	task, _, err := db.CreateDownload("123", "resource", download.Request{Kind: "offline", DirectoryID: "10", Reference: download.Reference{Source: "manual", Media: download.MediaContext{Title: "测试资源"}}})
	if err != nil {
		t.Fatal(err)
	}
	task.State = "completed"
	if err = db.SaveDownload(task); err != nil {
		t.Fatal(err)
	}
	task, err = db.GetDownload(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SaveDownload(task); err != nil {
		t.Fatal(err)
	}
	logs, err = db.ListLogs("", "下载", "", 100)
	if err != nil || len(logs) != 2 || logs[0].Message != "下载完成：测试资源" {
		t.Fatalf("%+v %v", logs, err)
	}
}

func TestUnsubscribeKeepsTransferHistoryAndOutputLogs(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sub, err := db.CreateAnime(anime.Draft{Title: "轨迹", Season: 1, BangumiID: "10"})
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := db.CreateDownload("123", "share:fixture", download.Request{Kind: "share_transfer", DirectoryID: "42", Reference: download.Reference{Source: "anime_subscription", SourceID: sub.ID, Media: download.MediaContext{Title: sub.Title}}})
	if err != nil {
		t.Fatal(err)
	}
	task.State = "completed"
	if err = db.SaveDownload(task); err != nil {
		t.Fatal(err)
	}
	if err = db.DeleteAnime(sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetAnime(sub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("subscription still present: %v", err)
	}
	var events int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM download_events WHERE task_id=? AND state IN ('queued','completed')", task.ID).Scan(&events); err != nil || events != 2 {
		t.Fatalf("download timeline after unsubscribe: events=%d err=%v", events, err)
	}
	saved, err := db.GetDownload(task.ID)
	if err != nil || saved.State != "completed" || len(saved.References) != 1 || saved.References[0].Media.Title != sub.Title {
		t.Fatal(saved, err)
	}
	if err = db.RecordLog("媒体处理", "WARN", "STRM 生成失败"); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"", "媒体处理"} {
		logs, err := db.ListLogs("WARN", source, "STRM", 20)
		if err != nil || len(logs) != 1 {
			t.Fatal(source, logs, err)
		}
	}
}

func TestOrganizerUsesScrapedIdentityForAnotherEpisode(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := mediaoutput.Output{AccountID: "1", File: pan115.File{ID: "40"}, Root: "/media", Path: "/media/old.strm", Scraped: true, Media: download.MediaContext{Type: "tv", Title: "末路兼职", Provider: "tmdb", ProviderID: "22", Year: 2026, Season: 1, Episodes: []int{1}}}
	if err = db.SaveOutput(o); err != nil {
		t.Fatal(err)
	}
	lookup := db.OrganizeLookup("1")
	f := pan115.File{ID: "41", Name: "末路兼职 - S01E02 - 第02集.4K.mkv"}
	b, err := lookup(t.Context(), f)
	if err != nil || b.Media.ProviderID != "22" || len(b.Media.Episodes) != 0 {
		t.Fatal(b, err)
	}
}
