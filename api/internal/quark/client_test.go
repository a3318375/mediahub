package quark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestShareLinks(t *testing.T) {
	const base = "https://pan.quark.cn/s/share123"
	for _, tc := range []struct{ url, password, want string }{
		{base + "?pwd=1234#/list/share", "", "1234"},
		{base + "?pwd=1234", " abcd ", "abcd"},
		{base + "/", "", ""},
	} {
		id, password, err := ParseShare(tc.url, tc.password)
		if err != nil || id != "share123" || password != tc.want {
			t.Fatalf("unexpected share %q, %q, %v", id, password, err)
		}
	}
	for _, raw := range []string{"https://115.com/s/share123", "https://example.org@pan.quark.cn/s/share123", base + "#/list/share/subfolder", "https://pan.quark.cn/not-a-share"} {
		if _, _, err := ParseShare(raw, ""); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDedicatedShareDestinationAndTaskReceipt(t *testing.T) {
	client, err := New("example=value")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var raw string
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/token":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["passcode"] != "abcd" {
				t.Fatal("missing passcode")
			}
			raw = `{"code":0,"data":{"stoken":"token"}}`
		case "/1/clouddrive/share/sharepage/dir":
			raw = `{"code":0,"data":{"pdir_fid":"special","pdir_name":"来自：分享"}}`
		case "/1/clouddrive/share/sharepage/save":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["to_pdir_fid"] != "inbox" || body["pdir_save_all"] != true || body["stoken"] != "token" {
				t.Fatal("wrong transfer selection or destination")
			}
			raw = `{"code":0,"data":{"task_id":"task1"}}`
		case "/1/clouddrive/task":
			if r.URL.Query().Get("task_id") != "task1" {
				t.Fatal("wrong remote task")
			}
			raw = `{"code":0,"data":{"status":2,"save_as":{"save_as_select_top_fids":["saved"]}}}`
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	ctx := context.Background()
	dest, err := client.SystemFolder(ctx)
	if err != nil || dest.Name != "来自：分享" {
		t.Fatalf("prepare: %+v, %v", dest, err)
	}
	token, err := client.ShareToken(ctx, "share123", "abcd")
	if err != nil {
		t.Fatal(err)
	}
	task, err := client.Submit(ctx, "share123", token, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Status(ctx, task)
	if err != nil || *result.Status != 2 || len(result.SavedIDs()) != 1 || calls != 4 {
		t.Fatalf("receipt: %+v, %v", result, err)
	}
}

func TestMissingDefaultDirectoryNeverSubmits(t *testing.T) {
	client, _ := New("example=value")
	client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		raw := `{"code":0,"data":{}}`
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/token":
			raw = `{"code":0,"data":{"stoken":"token"}}`
		case "/1/clouddrive/share/sharepage/dir":
		default:
			t.Fatal("unexpected write")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	if _, err := client.SystemFolder(context.Background()); err == nil {
		t.Fatal("missing default destination accepted")
	}
}

func TestCredentialAndTaskRejections(t *testing.T) {
	client, _ := New("example=value")
	for _, tc := range []struct {
		body       string
		httpStatus int
		definite   bool
	}{
		{`{"code":31001}`, 401, true},
		{`{"code":32003}`, 200, true},
		{`{}`, 200, false},
		{`{"code":0,"data":{}}`, 200, false},
	} {
		client.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.httpStatus, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		_, err := client.Submit(context.Background(), "share", "token", "folder")
		var rejected *Rejected
		if err == nil || errors.As(err, &rejected) != tc.definite {
			t.Fatalf("incorrect submission outcome: %v", err)
		}
		if err := client.CheckFolder(context.Background(), "0"); err == nil {
			t.Fatal("invalid folder response accepted")
		}
	}
}

func TestPlaybackUsesProviderURL(t *testing.T) {
	c, _ := New("example=value")
	c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var payload map[string]string
		if r.URL.Path != "/1/clouddrive/file/v2/play/project" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["fid"] != "abc123" {
			t.Fatal("unexpected playback request")
		}
		raw := `{"code":0,"data":{"video_list":[{"video_info":{"url":""}},{"video_info":{"url":"https://example.org/stream"}}]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	link, err := c.Playback(context.Background(), "abc123")
	if err != nil || link != "https://example.org/stream" {
		t.Fatal(link, err)
	}
}

func TestInboxScope(t *testing.T) {
	c, _ := New("example=value")
	parents := map[string]string{"system": "personal", "personal": "0", "inbox": "root", "library": "root", "nested": "inbox", "root": "0"}
	c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var data any
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/dir":
			data = Destination{ID: "system"}
		case "/1/clouddrive/file/info":
			id := r.URL.Query().Get("fid")
			data = entry{ID: id, Parent: parents[id], Dir: true, Name: id}
		default:
			t.Fatal("unexpected request", r.URL.Path)
		}
		raw, _ := json.Marshal(map[string]any{"code": 0, "data": data})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})
	f := c.Files(context.Background())
	for _, tc := range []struct {
		source, target string
		valid          bool
	}{{"system", "library", false}, {"inbox", "system", false}, {"inbox", "personal", false}, {"personal", "library", false}, {"inbox", "nested", false}, {"nested", "inbox", false}, {"inbox", "library", true}, {"inbox", "", true}} {
		if err := f.ValidateDirectories(tc.source, tc.target); (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestRenameAcknowledgementWithoutData(t *testing.T) {
	client, _ := New("example=value")
	client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/1/clouddrive/file/rename" {
			t.Fatal("unexpected path", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
	})
	if err := client.Files(context.Background()).RenameFile("video", "movie.mkv"); err != nil {
		t.Fatal(err)
	}
}

func TestRecycleReplacedFileChecksIdentityAndReceipt(t *testing.T) {
	for _, directory := range []bool{false, true} {
		client, err := New("example=value")
		if err != nil {
			t.Fatal(err)
		}
		var sent, confirmed bool
		client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			var raw string
			switch r.URL.Path {
			case "/1/clouddrive/file/info":
				if r.URL.Query().Get("fid") != "old" {
					t.Fatal("wrong file id")
				}
				raw = `{"code":0,"data":{"fid":"old","file_name":"Show.mkv","pdir_fid":"target","dir":false}}`
				if directory {
					raw = `{"code":0,"data":{"fid":"old","file_name":"folder","pdir_fid":"target","dir":true}}`
				}
			case "/1/clouddrive/file/delete":
				var body struct {
					IDs    []string `json:"filelist"`
					Action int      `json:"action_type"`
				}
				if directory || json.NewDecoder(r.Body).Decode(&body) != nil || body.Action != 1 || len(body.IDs) != 1 || body.IDs[0] != "old" {
					t.Fatal("unexpected recycle request")
				}
				sent = true
				raw = `{"code":0,"data":{"task_id":"job"}}`
			case "/1/clouddrive/task":
				if !sent || r.URL.Query().Get("task_id") != "job" {
					t.Fatal("unexpected task")
				}
				confirmed = true
				raw = `{"code":0,"data":{"status":2}}`
			case "/1/clouddrive/file/sort":
				if !confirmed || r.URL.Query().Get("pdir_fid") != "target" {
					t.Fatal("unexpected verification")
				}
				raw = `{"code":0,"data":{"list":[]},"metadata":{"_total":0}}`
			default:
				t.Fatal("unexpected endpoint", r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		err = client.Files(context.Background()).DeleteFile("old")
		if (err != nil) != directory || sent == directory || confirmed == directory {
			t.Fatalf("directory %t, sent %t, confirmed %t, err %v", directory, sent, confirmed, err)
		}
	}
}
