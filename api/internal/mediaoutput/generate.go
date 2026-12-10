package mediaoutput

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"mediahub/internal/download"
	"mediahub/internal/organize"
	"mediahub/internal/pan115"
	"mediahub/internal/quark"
)

func (s *Service) generate(ctx context.Context, c Config, status *Status) error {
	account, gateway, err := s.source(ctx, c)
	if err != nil {
		return err
	}
	drive, kind, validID := "115", "strm", pan115.ValidDirectory
	if s.Quark {
		drive, kind, validID = "quark", "quark-strm", quark.ValidID
	}
	if err = gateway.CheckAccount(); err != nil {
		return pan115.SafeError(err)
	}
	root, err := gateway.GetFile(c.SourceID)
	if err != nil {
		return pan115.SafeError(err)
	}
	if !root.Directory {
		return fmt.Errorf("STRM 来源必须是文件夹")
	}
	previous, err := s.Store.Outputs(account)
	if err != nil {
		return err
	}
	byPath := map[string]Output{}
	for _, o := range previous {
		if old, ok := byPath[o.Path]; !ok || o.STRMReady && (!old.STRMReady || o.UpdatedAt > old.UpdatedAt) {
			byPath[o.Path] = o
		}
	}
	outputPath := func(parts []string) (string, error) {
		name, err := SafePath(c.OutputDir, parts...)
		if errors.Is(err, errOutputSymlink) || errors.Is(err, syscall.ENOTDIR) {
			return "", fmt.Errorf("%w：%s，已停止本次生成", errSTRMConflict, err)
		}
		return name, err
	}
	visited := map[string]bool{}
	var walk func(string, []string) error
	walk = func(id string, parts []string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[id] {
			return fmt.Errorf("来源目录重复")
		}
		visited[id] = true
		files, e := gateway.ListFiles(id)
		if e != nil {
			return pan115.SafeError(e)
		}
		names := strmNames(files, filepath.Join(append([]string{c.OutputDir}, parts...)...), byPath)
		for _, file := range files {
			if file.ParentID != id {
				return fmt.Errorf("来源文件父目录不匹配")
			}
			if file.Directory {
				if _, e = outputPath(append(parts, file.Name)); e != nil {
					if errors.Is(e, errSTRMConflict) {
						return e
					}
					s.progress(kind, status, file.Name, e, false)
					continue
				}
				if e = walk(file.ID, append(append([]string{}, parts...), file.Name)); e != nil {
					if errors.Is(e, errSTRMConflict) {
						return e
					}
					if ctx.Err() != nil {
						return ctx.Err()
					}
					s.progress(kind, status, file.Name, e, false)
				}
				continue
			}
			if !organize.IsVideo(file.Name) {
				continue
			}
			status.Scanned++
			filename := names[file.ID]
			local, e := outputPath(append(parts, filename))
			if e != nil {
				if errors.Is(e, errSTRMConflict) {
					return e
				}
				s.progress(kind, status, file.Name, e, false)
				continue
			}
			m := download.MediaContext{}
			if !validID(file.ID) || file.ID == "0" {
				s.progress(kind, status, file.Name, fmt.Errorf("视频文件尚未就绪"), false)
				continue
			}
			if old, ok := byPath[local]; ok && old.File.ID == file.ID {
				m = old.Media
			}
			if m.Title == "" {
				m.Title, m.Type, m.Year = organize.Guess(file.Name, "auto")
			}
			if m.Title == "" {
				m.Title = strings.TrimSuffix(file.Name, filepath.Ext(file.Name))
			}
			if m.Type == "" {
				m.Type = "movie"
			}
			if parsed, err := organize.FileMedia(m, file.Name); err == nil {
				m = parsed
			}
			o := Output{AccountID: account, File: file, Media: m, Root: filepath.Clean(c.OutputDir), Path: local, SourceID: c.SourceID, UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			if old, ok := byPath[local]; ok && old.File.ID == file.ID && old.File.Size == file.Size && old.File.SHA1 == file.SHA1 {
				if old.Scraped {
					o.Media = old.Media
				}
				o.Scraped = old.Scraped
				o.ScrapeAttempted = old.ScrapeAttempted
			}
			signedRoute := func(output Output) string {
				return "/api/stream/" + drive + "/" + output.File.ID + "?token=" + s.Store.OutputToken(output)
			}
			previousRoute, retiredID := "", ""
			if old, ok := byPath[local]; ok && old.STRMReady && old.AccountID == account {
				if old.File.ID == file.ID {
					previousRoute = signedRoute(old)
				} else if old.File.ParentID == file.ParentID {
					replaced, err := s.Store.OrganizedReplacement(account, file.ParentID, old.File.ID, file.ID)
					if err != nil {
						return err
					}
					if replaced {
						previousRoute, retiredID = signedRoute(old), old.File.ID
					}
				}
			}
			created, e := writeSTRM(local, c.BaseURL, signedRoute(o), previousRoute)
			if errors.Is(e, errSTRMConflict) {
				return e
			}
			o.STRMReady = e == nil
			if e != nil {
				o.Error = e.Error()
			}
			if saveErr := s.Store.SaveGeneratedOutput(o, retiredID); saveErr != nil {
				return saveErr
			}
			s.progress(kind, status, file.Name, e, created)
		}
		return nil
	}
	err = walk(c.SourceID, nil)
	if errors.Is(err, errSTRMConflict) {
		status.Failed++
	}
	return err
}

// Assign the usual stem.strm to one video per stem. Keep its existing owner
// when the drive contains another container format of the same name.
func strmNames(files []pan115.File, dir string, previous map[string]Output) map[string]string {
	groups := map[string][]pan115.File{}
	names := map[string]string{}
	used := map[string]bool{}
	for _, f := range files {
		if f.Directory || !organize.IsVideo(f.Name) {
			continue
		}
		name := strings.TrimSuffix(f.Name, filepath.Ext(f.Name)) + ".strm"
		key := strings.ToLower(name)
		used[key] = true
		groups[key] = append(groups[key], f)
	}
	for _, group := range groups {
		sort.Slice(group, func(i, j int) bool { return group[i].ID < group[j].ID })
		owner := 0
		for i, f := range group {
			name := strings.TrimSuffix(f.Name, filepath.Ext(f.Name)) + ".strm"
			if previous[filepath.Join(dir, name)].File.ID == f.ID {
				owner = i
				break
			}
		}
		for i, f := range group {
			base := strings.TrimSuffix(f.Name, filepath.Ext(f.Name))
			if i != owner {
				base = f.Name
				for used[strings.ToLower(base+".strm")] {
					base += "-" + f.ID
				}
				used[strings.ToLower(base+".strm")] = true
			}
			names[f.ID] = base + ".strm"
		}
	}
	return names
}

func (s *Service) source(ctx context.Context, c Config) (string, pan115.FileReader, error) {
	if s.Quark {
		cookie, err := s.Store.ReadSecret("quark", "quark.cookie")
		if err != nil {
			return "", nil, fmt.Errorf("读取夸克凭据失败")
		}
		client, err := quark.New(cookie)
		if err != nil {
			return "", nil, err
		}
		if client.AccountID() != c.AccountID {
			return "", nil, fmt.Errorf("夸克账号与整理目录不匹配")
		}
		files := client.Files(ctx)
		if err := files.ValidateLibrary(c.SourceID); err != nil {
			return "", nil, err
		}
		return c.AccountID, files, nil
	}
	cookie, err := s.Store.ReadSecret("115", "115.cookie")
	if err != nil {
		return "", nil, fmt.Errorf("读取 115 凭据失败")
	}
	account, err := pan115.AccountID(cookie)
	if err != nil {
		return "", nil, err
	}
	gateway, err := s.Factory(ctx, cookie)
	if err != nil {
		return "", nil, pan115.SafeError(err)
	}
	return account, gateway, nil
}
