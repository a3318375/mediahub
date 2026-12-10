package organize

import (
	"regexp"
	"strconv"
	"strings"

	"mediahub/internal/download"
	"mediahub/internal/pan115"
)

// IDs are the saved items returned by a single completed transfer. A directory
// ID covers only its descendants encountered in the current inbox scan.
type TransferReceipt struct {
	IDs   []string
	Media download.MediaContext
}

type receiptMatch struct {
	media    download.MediaContext
	conflict bool
}

var receiptSeason = regexp.MustCompile(`(?i)(?:^|[ ._-])(?:season[ ._-]*|s)([0-9]{1,3})$|第\s*([0-9]{1,3})\s*季$`)
var receiptTMDBTag = regexp.MustCompile(`(?i)\[tmdbid=([0-9]+)\]`)
var packFolder = regexp.MustCompile(`(?i)^(?:全集|全[0-9]+集|正片|资源|视频|合集|pack|collection|episodes?|videos?|1080p|2160p|4k)$`)

func KnownTransferMedia(m download.MediaContext) bool {
	id, err := strconv.ParseUint(m.ProviderID, 10, 64)
	return m.Provider == "tmdb" && err == nil && id != 0 && strconv.FormatUint(id, 10) == m.ProviderID && strings.TrimSpace(m.Title) != "" && (m.Type == "movie" || m.Type == "tv")
}

func sameReceiptWork(a, b download.MediaContext) bool {
	return a.Provider == "tmdb" && b.Provider == a.Provider && a.ProviderID != "" && a.ProviderID == b.ProviderID && a.Type == b.Type
}

func matchTransferredFiles(receipts []TransferReceipt, files []pan115.File, folders map[string]pan115.File, inbox string, incompleteRoots map[string]bool) map[string]receiptMatch {
	if len(receipts) == 0 {
		return nil
	}
	byRoot := map[string][]int{}
	conflict := make([]bool, len(receipts))
	for i, r := range receipts {
		if !KnownTransferMedia(r.Media) {
			continue
		}
		seen := map[string]bool{}
		for _, id := range r.IDs {
			if id != "" && id != "0" && id != inbox && !seen[id] {
				byRoot[id] = append(byRoot[id], i)
				seen[id] = true
				if incompleteRoots[id] {
					conflict[i] = true
				}
			}
		}
	}

	result := map[string]receiptMatch{}
	owners := map[string][]int{}
	videos := make([]int, len(receipts))
	for _, f := range files {
		if !IsVideo(f.Name) {
			continue
		}
		path := []pan115.File{f}
		for id := f.ParentID; id != "" && id != "0" && id != inbox; {
			parent, ok := folders[id]
			if !ok {
				break
			}
			path = append(path, parent)
			id = parent.ParentID
		}
		// Quark saves the returned top-level IDs directly in the specified
		// inbox. Once moved elsewhere, they no longer establish this scope.
		root := path[len(path)-1]
		if root.ParentID != inbox {
			continue
		}
		indices := byRoot[root.ID]
		mixed := false
		for _, i := range indices {
			match := receiptForPath(receipts[i].Media, path)
			videos[i]++
			if match.conflict || (match.media.Type == "movie" && videos[i] > 1) {
				conflict[i] = true
			}
			if !sameReceiptWork(receipts[indices[0]].Media, receipts[i].Media) {
				mixed = true
			}
			result[f.ID] = match
		}
		if mixed {
			for _, i := range indices {
				conflict[i] = true
			}
		}
		if len(indices) > 0 {
			owners[f.ID] = indices
		}
	}
	// Inspect the whole receipt before accepting any of its files. A named
	// second show makes even bare episode numbers in that package ambiguous.
	for id, indices := range owners {
		for _, i := range indices {
			if conflict[i] {
				result[id] = receiptMatch{conflict: true}
				break
			}
		}
	}
	return result
}

func receiptForPath(work download.MediaContext, path []pan115.File) receiptMatch {
	m := download.MediaContext{Type: work.Type, Provider: work.Provider, ProviderID: work.ProviderID, Title: work.Title, Year: work.Year}
	for _, item := range path {
		name := item.Name
		for _, tag := range receiptTMDBTag.FindAllStringSubmatch(name, -1) {
			if tag[1] != m.ProviderID {
				return receiptMatch{conflict: true}
			}
		}
		if item.Directory {
			if match := receiptSeason.FindStringSubmatch(name); match != nil {
				num, _ := strconv.Atoi(match[1] + match[2])
				if m.Type != "tv" || (m.Season != 0 && m.Season != num) {
					return receiptMatch{conflict: true}
				}
				m.Season = num
				name = strings.TrimSpace(strings.TrimSuffix(name, match[0]))
			}
			if name == "" || nonTitleFolder.MatchString(name) || packFolder.MatchString(name) {
				continue
			}
			name += ".folder"
		}
		title, kind, year := Guess(name, "auto")
		if title != "" && NormalTitle(title) != NormalTitle(m.Title) || year != 0 && m.Year != 0 && year != m.Year || kind == "tv" && m.Type != "tv" {
			return receiptMatch{conflict: true}
		}
	}
	if m.Type == "tv" {
		file := path[0].Name
		if marker := tvNumber.FindStringSubmatch(file); marker != nil {
			num, _ := strconv.Atoi(marker[1])
			if m.Season != 0 && m.Season != num {
				return receiptMatch{conflict: true}
			}
		} else if m.Season == 0 {
			return receiptMatch{conflict: true}
		}
	}
	return receiptMatch{media: m}
}
