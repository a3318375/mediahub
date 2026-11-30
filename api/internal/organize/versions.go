package organize

import (
	"fmt"
	"regexp"
	"strings"

	"mediahub/internal/pan115"
)

var tmdbFolderTag = regexp.MustCompile(`(?i) \[tmdbid=([0-9]+)\]$`)

// Earlier releases may have organized the same work before its TMDB ID was known.
func previousWorkFolder(name string, files []pan115.File) (pan115.File, bool) {
	tag := tmdbFolderTag.FindString(name)
	base := strings.TrimSuffix(name, tag)
	var match pan115.File
	for _, f := range files {
		if !f.Directory {
			continue
		}
		oldTag := tmdbFolderTag.FindString(f.Name)
		if tag != "" && oldTag != "" {
			if !strings.EqualFold(tag, oldTag) {
				continue
			}
		} else if !strings.EqualFold(base, strings.TrimSuffix(f.Name, oldTag)) {
			continue
		}
		if match.ID != "" {
			return pan115.File{}, false
		}
		match = f
	}
	return match, match.ID != ""
}

// Compare files only inside the resolved work or season directory.
func sameEdition(a *Action, f pan115.File) bool {
	if f.Directory || f.ID == a.ID {
		return false
	}
	if strings.EqualFold(f.Name, a.TargetName) {
		return true
	}
	if !IsVideo(a.TargetName) || !IsVideo(f.Name) {
		return false
	}
	if a.Media.Type == "movie" {
		title, kind, year := Guess(f.Name, "auto")
		return kind == "movie" && NormalTitle(title) == NormalTitle(a.Media.Title) && (year == 0 || a.Media.Year == 0 || year == a.Media.Year)
	}
	if len(a.Media.Episodes) != 1 {
		return false
	}
	title, _, _ := Guess(f.Name, "auto")
	if (title != "" && NormalTitle(title) != NormalTitle(cleanName(a.Media.Title))) || multiNumber.MatchString(f.Name) {
		return false
	}
	old := a.Media
	old.Episodes, old.OriginalEpisodes, old.Season, old.Offset = nil, nil, 0, 0
	old, err := FileMedia(old, f.Name)
	return err == nil && old.Season == a.Media.Season && old.Episodes[0] == a.Media.Episodes[0]
}

func (s *Service) prepareReplacements(p *Plan, a *Action, files []pan115.File) error {
	if len(a.Replaced) > 0 {
		return nil
	}
	for _, f := range files {
		if sameEdition(a, f) {
			a.Replaced = append(a.Replaced, f)
		}
	}
	if len(a.Replaced) > 0 {
		return s.save(p)
	}
	return nil
}

// Move the incoming file into the destination before freeing its final name.
// All intermediate names derive from stable file IDs and are resumable.
func installReplacement(g pan115.FileGateway, a *Action, f pan115.File) error {
	staging := ".mediahub-" + a.ID + ".incoming"
	if f.ParentID != a.TargetParentID {
		if f.Name != staging {
			if err := g.RenameFile(f.ID, staging); err != nil {
				return pan115.SafeError(err)
			}
		}
		if err := g.MoveFile(f.ID, a.TargetParentID); err != nil {
			return pan115.SafeError(err)
		}
	}
	files, err := g.ListFiles(a.TargetParentID)
	if err != nil {
		return pan115.SafeError(err)
	}
	for _, old := range files {
		if old.ID == f.ID || !strings.EqualFold(old.Name, a.TargetName) {
			continue
		}
		if old.Directory {
			return fmt.Errorf("目标名称已被文件夹占用")
		}
		known := false
		for _, recorded := range a.Replaced {
			if recorded.ID == old.ID {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("安装期间目标文件已变更")
		}
		if err := g.RenameFile(old.ID, ".mediahub-"+old.ID+".previous"); err != nil {
			return pan115.SafeError(err)
		}
	}
	current, err := g.GetFile(f.ID)
	if err != nil {
		return pan115.SafeError(err)
	}
	if current.Name != a.TargetName {
		if err := g.RenameFile(f.ID, a.TargetName); err != nil {
			return pan115.SafeError(err)
		}
	}
	return nil
}
