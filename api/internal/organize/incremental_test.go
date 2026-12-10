package organize

import (
	"context"
	"fmt"
	"testing"

	"mediahub/internal/download"
	"mediahub/internal/pan115"
)

type memoryOrganize struct {
	rule       Rule
	plans      map[string]Plan
	pending    []pan115.File
	unfinished []download.Task
}

func (*memoryOrganize) ReadSecret(string, string) (string, error) {
	return "UID=123_A1; CID=fixture; SEID=fixture", nil
}
func (m *memoryOrganize) OrganizeSchedule() (Schedule, error) {
	return Schedule{Cron: m.rule.Cron}, nil
}
func (m *memoryOrganize) OrganizeRules() ([]Rule, error)    { return []Rule{m.rule}, nil }
func (m *memoryOrganize) OrganizeRule(string) (Rule, error) { return m.rule, nil }
func (m *memoryOrganize) OrganizePlans(active bool) ([]Plan, error) {
	out := []Plan{}
	for _, p := range m.plans {
		if !active || p.State == "running" {
			out = append(out, p)
		}
	}
	return out, nil
}
func (m *memoryOrganize) OrganizePlan(id string) (Plan, error) { return m.plans[id], nil }
func (m *memoryOrganize) CreateOrganizePlan(p Plan) (Plan, error) {
	p.ID = "plan"
	m.plans[p.ID] = p
	return p, nil
}
func (m *memoryOrganize) SaveOrganizePlan(p Plan) error                           { m.plans[p.ID] = p; return nil }
func (*memoryOrganize) OrganizeRan(string, string) (bool, error)                  { return false, nil }
func (*memoryOrganize) QuarkSavedItems(string, string) ([]TransferReceipt, error) { return nil, nil }
func (*memoryOrganize) OrganizeLookup(string) Lookup {
	return func(context.Context, pan115.File) (Binding, error) {
		return Binding{Ready: true, Media: download.MediaContext{Type: "anime", Title: "死神", Season: 1, Offset: -40}}, nil
	}
}
func (m *memoryOrganize) InterruptedInstalls(rule string) ([]Plan, error) {
	var plans []Plan
	for _, p := range m.plans {
		if p.State != "paused" || p.Rule.ID != rule {
			continue
		}
		for _, a := range p.Actions {
			if a.State == "installing" {
				plans = append(plans, p)
				break
			}
		}
	}
	return plans, nil
}

type countedFiles struct {
	data                 map[string]pan115.File
	lists                map[string]int
	reads                map[string]int
	renames, moves       int
	loseRename, loseMove bool
}

func (*countedFiles) CheckAccount() error                        { return nil }
func (*countedFiles) OfflineTasks() ([]pan115.RemoteTask, error) { panic("unexpected download") }
func (*countedFiles) Submit(string, string) (string, error)      { panic("unexpected download") }
func (g *countedFiles) GetFile(id string) (pan115.File, error) {
	g.reads[id]++
	f, ok := g.data[id]
	if !ok {
		return f, fmt.Errorf("missing %s", id)
	}
	return f, nil
}
func (g *countedFiles) ListFiles(id string) ([]pan115.File, error) {
	g.lists[id]++
	out := []pan115.File{}
	for _, f := range g.data {
		if f.ParentID == id {
			out = append(out, f)
		}
	}
	return out, nil
}
func (*countedFiles) CreateDirectory(string, string) (pan115.File, error) { panic("unexpected mkdir") }
func (g *countedFiles) RenameFile(id, name string) error {
	g.renames++
	f := g.data[id]
	f.Name = name
	g.data[id] = f
	if g.loseRename {
		g.loseRename = false
		return &pan115.Error{Code: "timeout", Message: "response lost"}
	}
	return nil
}
func (g *countedFiles) MoveFile(id, parent string) error {
	g.moves++
	f := g.data[id]
	f.ParentID = parent
	g.data[id] = f
	if g.loseMove {
		g.loseMove = false
		return &pan115.Error{Code: "timeout", Message: "response lost"}
	}
	return nil
}

func (g *countedFiles) DeleteEmptyDirectory(id string) error {
	f, err := g.GetFile(id)
	if err != nil || !f.Directory || id == "0" {
		return fmt.Errorf("not a deletable directory: %s", id)
	}
	items, err := g.ListFiles(id)
	if err != nil || len(items) != 0 {
		return fmt.Errorf("directory is not empty: %s", id)
	}
	delete(g.data, id)
	return nil
}

func TestNoPendingExecutionCleansEmptyDirectoriesOnly(t *testing.T) {
	m, g, s := incrementalFixture()
	// NAS already handled the files; no local download history is needed for empty shells.
	g.data["30"] = pan115.File{ID: "30", ParentID: "10", Directory: true, Name: "[UHA-WINGS][Bleach Sennen Kessen-hen][41][x264 1080p][CHS].mp4"}
	g.data["extras"] = pan115.File{ID: "extras", ParentID: "10", Directory: true, Name: "extras"}
	g.data["nonempty"] = pan115.File{ID: "nonempty", ParentID: "10", Directory: true, Name: "other.mkv"}
	g.data["note"] = pan115.File{ID: "note", ParentID: "nonempty", Name: "readme.txt", Size: 1}
	g.data["active"] = pan115.File{ID: "active", ParentID: "10", Directory: true, Name: "downloading.mp4"}
	m.unfinished = []download.Task{{AccountID: "123", DirectoryID: "active"}}
	if err := s.cleanupEmptyDirectories(context.Background(), g, m.rule); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"30", "extras", "active"} {
		if _, exists := g.data[id]; exists {
			t.Fatalf("empty directory %s remains", id)
		}
	}
	for _, id := range []string{"10", "20", "nonempty", "note"} {
		if _, exists := g.data[id]; !exists {
			t.Fatalf("nonempty or protected item %s removed", id)
		}
	}
	if g.moves != 0 || g.renames != 0 {
		t.Fatal("empty-directory cleanup moved or renamed resources")
	}
	if g.lists["20"] != 0 {
		t.Fatal("empty-directory cleanup inspected the media destination")
	}
}

func incrementalFixture() (*memoryOrganize, *countedFiles, *Service) {
	m := &memoryOrganize{rule: Rule{ID: "rule", Name: "整理", AccountID: "123", SourceID: "10", AnimeTargetID: "20", DailyAt: "03:00", TypeHint: "anime", Recursive: true}, plans: map[string]Plan{}}
	g := &countedFiles{data: map[string]pan115.File{"10": {ID: "10", Directory: true, ParentID: "0"}, "20": {ID: "20", Directory: true, ParentID: "0"}, "30": {ID: "30", Directory: true, ParentID: "10"}}, lists: map[string]int{}, reads: map[string]int{}}
	s := &Service{Store: m, Factory: func(context.Context, string) (pan115.Gateway, error) { return g, nil }}
	return m, g, s
}

func TestCloudPreviewListsEachSourceDirectoryOnce(t *testing.T) {
	m, g, s := incrementalFixture()
	for _, n := range []int{41, 49} {
		f := pan115.File{ID: fmt.Sprint(n), ParentID: "30", Name: fmt.Sprintf("[UHA-WINGS][Bleach Sennen Kessen-hen][%d][x264 1080p][CHS].mp4", n), Size: 100}
		g.data[f.ID] = f
		m.pending = append(m.pending, f)
	}
	// An unrelated complete library must never be listed.
	g.data["90"] = pan115.File{ID: "90", ParentID: "10", Directory: true, Name: "无待整理文件"}
	p, err := s.Preview(context.Background(), "rule")
	if err != nil || len(p.Actions) != 2 || len(p.Issues) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if g.lists["30"] != 1 || g.lists["10"] != 1 || g.lists["20"] != 0 || g.lists["90"] != 1 {
		t.Fatal(g.lists)
	}
	if g.reads["41"] != 0 || g.reads["49"] != 0 {
		t.Fatal("re-read individual files despite directory snapshot", g.reads)
	}
	if g.moves != 0 || g.renames != 0 {
		t.Fatal("preview mutated files")
	}
}

func TestCloudPreviewFindsFilesWithoutHistory(t *testing.T) {
	_, g, s := incrementalFixture()
	g.data["41"] = pan115.File{ID: "41", ParentID: "30", Name: "show.S01E41.mkv", Size: 123}
	p, err := s.Preview(context.Background(), "rule")
	if err != nil || len(p.Actions) != 1 || p.Actions[0].ID != "41" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestTickDrainsMoreThanThreeFiles(t *testing.T) {
	m, g, s := incrementalFixture()
	p := Plan{ID: "running", Rule: m.rule, State: "running"}
	for n := 1; n <= 7; n++ {
		f := pan115.File{ID: fmt.Sprint(n), ParentID: "30", Name: fmt.Sprintf("source-%d.mp4", n), Size: 100}
		g.data[f.ID] = f
		p.Actions = append(p.Actions, Action{ID: f.ID, Source: f, TargetRootID: "20", TargetParentID: "20", TargetName: fmt.Sprintf("死神 - S01E%02d.mp4", n), State: "planned"})
	}
	m.plans[p.ID] = p
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.plans[p.ID].State != "completed" || g.moves != 7 || g.renames != 7 {
		t.Fatalf("state=%s moves=%d renames=%d", m.plans[p.ID].State, g.moves, g.renames)
	}
	for _, a := range m.plans[p.ID].Actions {
		if a.State != "completed" {
			t.Fatal(a)
		}
	}
	// Incremental completion also removes the now-empty source directory.
	if _, exists := g.data["30"]; exists || g.lists["10"] == 0 {
		t.Fatal("empty source directory was not cleaned after completing pending files")
	}
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g.moves != 7 || g.renames != 7 {
		t.Fatal("repeated completed mutations")
	}
}

func TestIncrementalResumeChecksRemoteStateAfterLostResponse(t *testing.T) {
	m, g, s := incrementalFixture()
	f := pan115.File{ID: "1", ParentID: "30", Name: "original.mp4", Size: 100}
	g.data[f.ID] = f
	m.plans["running"] = Plan{ID: "running", Rule: m.rule, State: "running", Actions: []Action{{ID: f.ID, Source: f, TargetRootID: "20", TargetParentID: "20", TargetName: "死神 - S01E01.mp4", State: "planned"}}}
	g.loseRename = true
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.plans["running"].State != "paused" || g.renames != 1 {
		t.Fatal("failed rename was not paused")
	}
	if _, err := s.Start("running"); err != nil {
		t.Fatal(err)
	}
	g.loseMove = true
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.plans["running"].State != "paused" || g.renames != 1 || g.moves != 1 {
		t.Fatal("duplicate rename or lost move state")
	}
	if _, err := s.Start("running"); err != nil {
		t.Fatal(err)
	}
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.plans["running"].State != "completed" || g.renames != 1 || g.moves != 1 {
		t.Fatal("resume repeated a mutation")
	}
}

func TestIncrementalPreviewRejectsFilesOutsideSource(t *testing.T) {
	m, g, s := incrementalFixture()
	f := pan115.File{ID: "41", ParentID: "20", Name: "[Bleach][41].mp4", Size: 100}
	g.data[f.ID] = f
	m.pending = []pan115.File{f}
	p, err := s.Preview(context.Background(), "rule")
	if err != nil || len(p.Actions) != 0 || len(p.Issues) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if g.moves != 0 || g.renames != 0 {
		t.Fatal("preview mutated an organized file")
	}
}

func (g *countedFiles) DeleteFile(id string) error { delete(g.data, id); return nil }

func TestReplacementResumesWithOldEditionRecorded(t *testing.T) {
	repo, g, s := incrementalFixture()
	repo.rule.Simple = true
	repo.rule.TargetID = "20"
	m := download.MediaContext{Type: "tv", Title: "剧集", Season: 1, Episodes: []int{1}}
	next := pan115.File{ID: "101", ParentID: "30", Name: "release.S01E01.mkv", Size: 300}
	old := pan115.File{ID: "51", ParentID: "20", Name: "剧集 - S01E01 - 720P.mp4", Size: 99}
	other := pan115.File{ID: "52", ParentID: "20", Name: "剧集 - S01E02 - 720P.mp4", Size: 88}
	for _, f := range []pan115.File{next, old, other} {
		g.data[f.ID] = f
	}
	p := Plan{ID: "retry", State: "running", Rule: repo.rule, Actions: []Action{{ID: next.ID, Source: next, Media: m, TargetName: "剧集 - S01E01 - 1080P.mkv", TargetParentID: "20", State: "planned"}}}
	repo.plans[p.ID] = p
	g.loseMove = true
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g.data[old.ID].ID == "" || repo.plans[p.ID].State != "paused" {
		t.Fatal("incomplete move removed old", repo.plans[p.ID])
	}
	if err := s.tick(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	a := repo.plans[p.ID].Actions[0]
	if a.State != "completed" || len(a.Replaced) != 1 || a.Replaced[0].ID != old.ID || g.data[old.ID].ID != "" || g.data[other.ID].ID == "" || g.data[next.ID].Name != a.TargetName || g.moves != 1 {
		t.Fatal(a, g.data)
	}
}

func TestWorkFolderRecognizesLegacyMovieAndKeepsRemake(t *testing.T) {
	original := pan115.File{ID: "20", Name: "Film (1998)", Directory: true}
	remake := pan115.File{ID: "21", Name: "Film (2025) [tmdbid=25]", Directory: true}
	found, ok := previousWorkFolder("Film (1998) [tmdbid=12]", []pan115.File{remake, original})
	if !ok || found.ID != original.ID {
		t.Fatal(found, ok)
	}
	a := Action{ID: "81", TargetName: "Film (1998) [tmdbid=12] - 4K.mkv", Media: download.MediaContext{Type: "movie", Title: "Film", Year: 1998}}
	if !sameEdition(&a, pan115.File{ID: "80", Name: "Film (1998) - 720P.mp4"}) || sameEdition(&a, pan115.File{ID: "79", Name: "Film (2025) - 720P.mp4"}) {
		t.Fatal("incorrect movie replacement")
	}
}

func TestQuarkReplaceConfirmedEpisodeOnly(t *testing.T) {
	for _, tc := range []struct{ providerID, want string }{{"123", "completed"}, {"", "conflict"}} {
		repo, g, s := incrementalFixture()
		s.Quark = true
		next := pan115.File{ID: "incoming", ParentID: "30", Name: "Film.S01E01.mkv", Size: 20}
		old := pan115.File{ID: "old", ParentID: "20", Name: "Film - S01E01.mkv", Size: 10}
		other := pan115.File{ID: "other", ParentID: "20", Name: "Film - S01E02.mkv", Size: 20}
		for _, f := range []pan115.File{next, old, other} {
			g.data[f.ID] = f
		}
		p := Plan{Rule: repo.rule, ID: "plan", State: "running", Actions: []Action{{ID: next.ID, Source: next, Media: download.MediaContext{Type: "tv", Provider: "tmdb", ProviderID: tc.providerID, Title: "Film", Season: 1, Episodes: []int{1}}, TargetParentID: "20", TargetName: old.Name, State: "planned"}}}
		if err := s.execute(context.Background(), g, &p, 0); err != nil {
			t.Fatal(err)
		}
		if p.Actions[0].State != tc.want || g.data[other.ID].ID == "" || (g.data[old.ID].ID == "") != (tc.want == "completed") {
			t.Fatalf("episode handling: %+v, %+v", p.Actions, g.data)
		}
	}
}
