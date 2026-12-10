package organize

import (
	"context"
	"mediahub/internal/download"
	"mediahub/internal/pan115"
	"strings"
	"testing"
	"time"
)

type fakeFiles struct {
	files map[string]pan115.File
	lists map[string][]pan115.File
}

func (f fakeFiles) CheckAccount() error { return nil }
func (f fakeFiles) OfflineTasks() ([]pan115.RemoteTask, error) {
	panic("preview must not inspect offline tasks")
}
func (f fakeFiles) Submit(string, string) (string, error) { panic("preview must not submit") }
func (f fakeFiles) GetFile(id string) (pan115.File, error) {
	if v, ok := f.files[id]; ok {
		return v, nil
	}
	return pan115.File{}, &pan115.Error{Code: "not_found", Message: "missing", Certain: true}
}
func (f fakeFiles) ListFiles(id string) ([]pan115.File, error) { return f.lists[id], nil }
func fixture() (fakeFiles, Rule) {
	return fakeFiles{files: map[string]pan115.File{"10": {ID: "10", ParentID: "0", Directory: true}, "20": {ID: "20", ParentID: "0", Directory: true}}, lists: map[string][]pan115.File{}}, Rule{Name: "test", SourceID: "10", TVTargetID: "20", DailyAt: "03:00", TypeHint: "anime", Binding: &download.MediaContext{Type: "anime", Title: "测试番剧", Season: 1}, AllowExisting: true}
}
func TestPendingFileMissingFromRecordedDirectory(t *testing.T) {
	g, rule := fixture()
	for _, parent := range []string{"10", ""} {
		candidate := pan115.File{ID: "42", ParentID: parent, Name: "episode.mkv"}
		p, err := PreviewFiles(context.Background(), g, rule, nil, []pan115.File{candidate})
		if err != nil || len(p.Actions) != 0 || len(p.Issues) != 1 {
			t.Fatal(p, err)
		}
		issue := p.Issues[0]
		if issue.Code != "source" || !strings.Contains(issue.Message, "missing") ||
			strings.Contains(issue.Message, "原目录列出 0 项") != (parent != "") {
			t.Fatal(issue)
		}
	}
}

func TestPreviewSubtitlesAndConflict(t *testing.T) {
	g, r := fixture()
	g.lists["10"] = []pan115.File{{ID: "1", ParentID: "10", Name: "Show - 02 [1080p].mkv", Size: 100}, {ID: "2", ParentID: "10", Name: "Show - 02 [1080p].zh-Hans.ass", Size: 10}}
	p, e := Preview(context.Background(), g, r, nil)
	if e != nil || len(p.Actions) != 2 || len(p.Issues) != 0 {
		t.Fatalf("%+v %v", p, e)
	}
	if p.Actions[1].TargetName != "测试番剧 - S01E02.zh-Hans.ass" {
		t.Fatal(p.Actions[1])
	}
	g.lists["10"] = append(g.lists["10"], pan115.File{ID: "3", ParentID: "10", Name: "Other - 02.mkv", Size: 100})
	p, e = Preview(context.Background(), g, r, nil)
	if e != nil || len(p.Actions) != 3 || p.Actions[2].ID != "3" || p.Actions[2].State != "planned" {
		t.Fatalf("%+v %v", p, e)
	}
}
func TestPreviewAcceptsCloudFilesAndExcludesTarget(t *testing.T) {
	g, r := fixture()
	r.AllowExisting = false
	r.Recursive = true
	g.lists["10"] = []pan115.File{{ID: "20", ParentID: "10", Name: "library", Directory: true}, {ID: "1", ParentID: "10", Name: "Show S01E02.mkv", Size: 100}}
	g.lists["20"] = []pan115.File{{ID: "2", ParentID: "20", Name: "Already S01E03.mkv", Size: 100}}
	p, e := Preview(context.Background(), g, r, nil)
	if e != nil || len(p.Actions) != 1 || p.Actions[0].ID != "1" || len(p.Issues) != 0 {
		t.Fatalf("%+v %v", p, e)
	}
}
func TestNamingAndEpisodeSafety(t *testing.T) {
	r := Rule{KeepQuality: true}
	m := download.MediaContext{Type: "movie", Title: "A/B", Year: 2024, Provider: "tmdb", ProviderID: "123"}
	dirs, name, e := naming(r, m, "x.1080p.mkv")
	if e != nil || dirs[0] != "A_B (2024) [tmdbid=123]" || name != "A_B (2024) [tmdbid=123] - 1080P.mkv" {
		t.Fatalf("%v %s %v", dirs, name, e)
	}
	m = download.MediaContext{Type: "tv", Title: "Show"}
	for _, name := range []string{"Show S01E01E02.mkv", "Show - 12.5.mkv", "Show - 01-02.mkv", "Show.mkv"} {
		if _, e = mediaForFile(m, name); e == nil {
			t.Fatalf("accepted ambiguous %s", name)
		}
	}
	m, e = mediaForFile(m, "Show - 03.mkv")
	if e != nil || m.Season != 1 || m.Episodes[0] != 3 {
		t.Fatalf("%+v %v", m, e)
	}
}

func TestSimpleRuleUsesOneTargetAndCategoryFolders(t *testing.T) {
	r := Rule{Name: "媒体整理", Simple: true, SourceID: "10", TargetID: "20", DailyAt: "03:00", Recursive: true, TypeHint: "auto"}
	if e := ValidateRule(r); e != nil {
		t.Fatal(e)
	}
	m := download.MediaContext{Type: "anime", Title: "Show", Season: 1, Episodes: []int{2}}
	dirs, name, e := naming(r, m, "test.mkv")
	if e != nil || len(dirs) != 3 || dirs[0] != "动漫" || dirs[2] != "Season 01" || name != "Show - S01E02.mkv" || r.Target("anime") != "20" {
		t.Fatalf("%+v %s %v", dirs, name, e)
	}
	r.TargetID = "10"
	if e = ValidateRule(r); e == nil {
		t.Fatal("same roots accepted")
	}
}
func TestBatchArtifactDoesNotReuseOneEpisode(t *testing.T) {
	task := download.Task{State: "completed", References: []download.Reference{{Media: download.MediaContext{Type: "anime", Title: "Show", Episodes: []int{2}}}}, Artifacts: []pan115.File{{ID: "1", Name: "Show - 01.mkv", Size: 10}, {ID: "2", Name: "Show - 02.mkv", Size: 20}}}
	b, e := MetadataForArtifact(task, task.Artifacts[0])
	if e != nil || !b.Ready || len(b.Media.Episodes) != 0 {
		t.Fatalf("%+v %v", b, e)
	}
	task.State = "downloading"
	if _, e = MetadataForArtifact(task, task.Artifacts[0]); e == nil {
		t.Fatal("accepted unfinished")
	}
}

func TestBracketEpisodeMappingRejectsAmbiguityAndInvalidOffset(t *testing.T) {
	m := download.MediaContext{Type: "anime", Title: "Show", Offset: -40}
	for _, name := range []string{"Show[41][42].mp4", "Show[41-49].mp4", "Show[41.5].mp4", "Show[x264 1080p].mp4", "Show[40].mp4"} {
		if _, err := FileMedia(m, name); err == nil {
			t.Fatalf("accepted invalid mapping: %s", name)
		}
	}
	// Recover an organized name with original-number provenance, without reapplying offset.
	m.OriginalEpisodes = []int{49}
	got, err := FileMedia(m, "Show S01E09.mp4")
	if err != nil || got.Episodes[0] != 9 || got.OriginalEpisodes[0] != 49 {
		t.Fatal(got, err)
	}
}
func TestDueBeijingAndDisabled(t *testing.T) {
	r := Rule{Enabled: true, DailyAt: "03:00"}
	if Due(r, time.Date(2026, 10, 14, 18, 59, 0, 0, time.UTC)) || !Due(r, time.Date(2026, 10, 14, 19, 0, 0, 0, time.UTC)) {
		t.Fatal("Beijing schedule")
	}
	r.Enabled = false
	if Due(r, time.Now()) {
		t.Fatal("disabled rule ran")
	}
}

func TestQuarkReceiptScopesOnlyTransferredFilesAndFolders(t *testing.T) {
	g, r := fixture()
	r.Recursive, r.TypeHint, r.Binding = true, "auto", nil
	direct := pan115.File{ID: "video", ParentID: "10", Name: "S01E03.mkv", Size: 3}
	pack := pan115.File{ID: "pack", ParentID: "10", Name: "剧集", Directory: true}
	season := pan115.File{ID: "season", ParentID: "pack", Name: "Season 02", Directory: true}
	episode := pan115.File{ID: "episode", ParentID: "season", Name: "EP01.mkv", Size: 2}
	unrelated := pan115.File{ID: "personal", ParentID: "10", Name: "S01E01.mkv", Size: 2}
	g.lists["10"] = []pan115.File{direct, pack, unrelated}
	g.lists["pack"] = []pan115.File{season}
	g.lists["season"] = []pan115.File{episode}
	media := download.MediaContext{Title: "剧集", Type: "tv", Provider: "tmdb", ProviderID: "123", Season: 1, Episodes: []int{99}}
	receipt := TransferReceipt{IDs: []string{"video", "pack", "10", "0"}, Media: media}
	run := func(extra ...TransferReceipt) Plan {
		p, err := preview(context.Background(), g, r, nil, nil, false, append([]TransferReceipt{receipt}, extra...), nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := run()
	if len(p.Actions) != 2 || len(p.Issues) != 1 || p.Issues[0].File.ID != "personal" {
		t.Fatal(p)
	}
	for _, a := range p.Actions {
		if a.Media.ProviderID != "123" || !(a.ID == "episode" && a.Media.Season == 2 && a.Media.Episodes[0] == 1 || a.ID == "video" && a.Media.Season == 1 && a.Media.Episodes[0] == 3) {
			t.Fatalf("wrong episode identity %+v", a)
		}
	}
	for _, unknown := range []download.MediaContext{{}, {Type: "tv", Title: "剧集", Provider: "douban", ProviderID: "123"}} {
		unidentified := TransferReceipt{IDs: []string{"video", "personal"}, Media: unknown}
		if p = run(unidentified); len(p.Actions) != 2 || len(p.Issues) != 1 || p.Issues[0].File.ID != "personal" {
			t.Fatalf("ordinary share interfered with organizer: %+v", p)
		}
		fallback := func(_ context.Context, f pan115.File) (Binding, error) {
			return Binding{Media: download.MediaContext{Type: "tv", Title: "通过文件名识别"}}, nil
		}
		p, err := preview(context.Background(), g, r, fallback, nil, false, []TransferReceipt{unidentified}, nil)
		if err != nil || len(p.Actions) != 3 {
			t.Fatalf("ordinary share blocked filename lookup: %+v %v", p, err)
		}
	}
	other := media
	other.ProviderID = "456"
	p = run(TransferReceipt{IDs: []string{"pack"}, Media: other})
	if len(p.Actions) != 0 {
		t.Fatalf("receipt shared by different shows: %+v", p.Actions)
	}
	g.lists["season"] = append(g.lists["season"], pan115.File{ID: "other", ParentID: "season", Name: "另一部剧 S02E02.mkv", Size: 4})
	if p = run(); len(p.Actions) != 0 {
		t.Fatalf("mixed works installed from collection: %+v", p.Actions)
	}
}
