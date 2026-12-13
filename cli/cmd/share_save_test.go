package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/SheltonZhu/115driver/pkg/driver"
)

type saveTransport struct {
	scenario string
	posts    int
	reads    int
}

func (f *saveTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	reply := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
	key := r.Method + " " + r.URL.Host + r.URL.Path
	if r.URL.Scheme != "https" || f.posts != 0 || r.Header.Get("Referer") != "" {
		panic("replay or unexpected credential scope")
	}
	if key == "GET webapi.115.com/share/snap" {
		if r.Header.Get("Cookie") != "" || q.Get("share_code") != "privateLink" || q.Get("receive_code") != "p4ss" {
			panic("unsafe snapshot")
		}
		f.reads++
		switch q.Get("cid") + ":" + q.Get("offset") {
		case "0:0":
			return reply(`{"state":true,"data":{"count":3,"list":[{"cid":70,"n":"dir"},{"fid":"19","n":"skip","s":"1"}]}}`)
		case "0:2":
			return reply(`{"state":true,"data":{"count":"3","list":[{"fid":"9007199254740993","n":"one","s":0}]}}`)
		case "70:0":
			if f.scenario == "duplicate-name" {
				return reply(`{"state":true,"data":{"count":1,"list":[{"fid":21,"n":"one","s":10}]}}`)
			}
			return reply(`{"state":true,"data":{"count":1,"list":[{"fid":21,"n":"two","s":10}]}}`)
		}
		panic("unexpected share path")
	}
	if r.Header.Get("Cookie") != "UID=42;CID=privateCID;SEID=privateSession;KID=privateKID" || f.reads != 3 {
		panic("unexpected account call")
	}
	switch key {
	case "GET my.115.com/":
		if q.Get("ct") != "ajax" || q.Get("ac") != "nav" {
			panic("wrong account operation")
		}
		if f.scenario == "expired" {
			return reply(`{"state":false,"error":"privateSession"}`)
		}
		return reply(`{"state":true,"data":{"user_id":"42"}}`)
	case "GET webapi.115.com/files":
		if q.Get("cid") != "90" || q.Has("record_open_time") {
			panic("wrong destination or side effects")
		}
		if f.scenario == "wrong-dir" {
			return reply(`{"state":true,"cid":"0","offset":0,"count":0,"data":[]}`)
		}
		if q.Get("offset") == "0" {
			return reply(`{"state":true,"cid":"90","offset":0,"count":2,"data":[{"n":"unrelated"}]}`)
		}
		if q.Get("offset") != "1" {
			panic("wrong destination paging")
		}
		if f.scenario == "collision" {
			return reply(`{"state":true,"cid":90,"offset":"1","count":"2","data":[{"n":"two"}]}`)
		}
		return reply(`{"state":true,"cid":90,"offset":"1","count":"2","data":[{"n":"other"}]}`)
	case "POST webapi.115.com/share/receive":
		f.posts++
		if r.GetBody != nil || r.URL.RawQuery != "" || r.ParseForm() != nil || len(r.PostForm) != 5 ||
			r.PostForm.Get("file_id") != "21,9007199254740993" || r.PostForm.Get("cid") != "90" ||
			r.PostForm.Get("share_code") != "privateLink" || r.PostForm.Get("receive_code") != "p4ss" || r.PostForm.Get("user_id") != "42" {
			panic("wrong or replayable transfer")
		}
		switch f.scenario {
		case "ok":
			return reply(`{"state":true,"errno":"0","data":"privateSession"}`)
		case "denied":
			return reply(`{"state":false,"error":"privateSession p4ss privateLink"}`)
		case "contradictory":
			return reply(`{"state":true,"errno":10001}`)
		case "invalid":
			return reply(`{"data":"privateSession"}`)
		case "lost":
			return nil, errors.New("lost privateSession p4ss privateLink")
		case "redirect":
			r, _ := reply("privateSession")
			r.StatusCode = 302
			r.Header.Set("Location", "https://example.invalid/")
			return r, nil
		}
	}
	panic("unexpected network call")
}

func TestShareSaveCLI(t *testing.T) {
	if scenario := os.Getenv("TEST_115_SAVE"); scenario != "" {
		fixture := &saveTransport{scenario: scenario}
		newShareClient = func() *driver.Pan115Client {
			c := driver.New()
			c.Client.SetTransport(fixture)
			return c
		}
		os.Args = append([]string{"115driver"}, os.Args[3:]...)
		status := Execute()
		if (fixture.posts == 1) != (os.Getenv("EXPECT_POST") == "yes") {
			panic("wrong submission count")
		}
		os.Exit(status)
	}
	const largeID = "9007199254740993"
	standard := []string{"--file-id", "21", "--file-id", largeID, "--source-dir-id", "0", "--source-dir-id", "70", "--to-dir-id", "90"}
	tests := []struct {
		scenario string
		code     int
		send     bool
		args     []string
	}{
		{"ok", 0, true, standard}, {"denied", 1, true, standard}, {"lost", 4, true, standard}, {"invalid", 4, true, standard},
		{"contradictory", 4, true, standard}, {"redirect", 4, true, standard},
		{"expired", 2, false, standard}, {"missing-cookie", 2, false, standard}, {"collision", 1, false, standard},
		{"duplicate-name", 1, false, standard}, {"wrong-dir", 1, false, standard},
		{"folder", 1, false, []string{"--file-id", "70", "--to-dir-id", "90"}},
		{"missing", 1, false, []string{"--file-id", "21", "--to-dir-id", "90"}},
		{"empty", 5, false, []string{"--to-dir-id", "90"}},
		{"root", 5, false, []string{"--file-id", "21", "--to-dir-id", "0"}},
		{"duplicate", 5, false, append(standard, "--file-id", "21")},
		{"second-target", 5, false, append(standard, "--to-dir-id", "99")},
		{"debug", 5, false, append(standard, "--debug")},
		{"cookie-flag", 5, false, append(standard, "--cookie", "privateSession")},
		{"injection", 5, false, append(standard, "--file-id", "22,23")},
	}
	for _, tc := range tests {
		t.Run(tc.scenario, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestShareSaveCLI$", "--", "share", "save", "https://115.com/s/privateLink", "--json"}, tc.args...)...)
			cookie := "UID=42; CID=privateCID; SEID=privateSession; KID=privateKID"
			if tc.scenario == "missing-cookie" {
				cookie = ""
			}
			cmd.Env = append(os.Environ(), "TEST_115_SAVE="+tc.scenario, "DRIVER115_COOKIE="+cookie, "DRIVER115_SHARE_PASSWORD=p4ss", "EXPECT_POST=no")
			if tc.send {
				cmd.Env = append(cmd.Env, "EXPECT_POST=yes")
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if cmd.ProcessState == nil {
				t.Fatal(err)
			}
			var env struct {
				Success bool
				Code    int
				Error   string
				Data    struct {
					Accepted  bool
					Verified  *bool
					Completed *bool
					FileIDs   []string `json:"file_ids"`
					Dir       string   `json:"to_dir_id"`
				}
			}
			if stderr.Len() != 0 || bytes.Contains(out, []byte("private")) || bytes.Contains(out, []byte("p4ss")) || json.Unmarshal(out, &env) != nil ||
				cmd.ProcessState.ExitCode() != tc.code || env.Code != tc.code || env.Success != (tc.code == 0) || env.Data.Accepted != env.Success || (tc.code != 0 && env.Error == "") {
				t.Fatalf("unexpected CLI result: %v %s %s", err, stderr.String(), out)
			}
			if tc.code == 4 && !strings.Contains(env.Error, "unknown") {
				t.Fatal("uncertain outcome not surfaced")
			}
			if env.Success && (strings.Join(env.Data.FileIDs, ",") != "21,"+largeID || env.Data.Dir != "90" || env.Data.Verified == nil || *env.Data.Verified || env.Data.Completed == nil || *env.Data.Completed) {
				t.Fatal("submission receipt changed")
			}
		})
	}
}
