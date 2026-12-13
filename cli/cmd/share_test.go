package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/SheltonZhu/115driver/pkg/driver"
)

type snapTransport string

func (fixture snapTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	pass := "p4ss"
	if fixture == "public" {
		pass = ""
	}
	if r.Method != "GET" || r.URL.Scheme+"://"+r.URL.Host+r.URL.Path != "https://webapi.115.com/share/snap" ||
		len(q) != 5 || len(q["receive_code"]) != 1 || q.Get("cid") == "" || q.Get("offset") == "" || q.Get("limit") == "" ||
		q.Get("share_code") != "secretLink" || q.Get("receive_code") != pass ||
		r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
		panic("unexpected endpoint, redirect, credentials or share parameters")
	}
	status := 200
	headers := make(http.Header)
	body := string(fixture)
	switch fixture {
	case "traverse", "duplicate":
		switch q.Get("cid") + ":" + q.Get("offset") + ":" + q.Get("limit") {
		case "0:0:100":
			body = `{"state":true,"data":{"count":"2","list":[{"cid":21,"fid":"","fc":"0","n":"剧集"}]}}`
		case "0:1:100":
			name := "other"
			if fixture == "duplicate" {
				name = "剧集"
			}
			body = fmt.Sprintf(`{"state":true,"data":{"count":2,"offset":1,"list":[{"cid":"22","n":%q}]}}`, name)
		case "21:2:10":
			body = `{"state":true,"data":{"cid":"21","count":5,"offset":"2","list":[{"fid":9007199254740993,"fc":"1","s":"9007199254740995","n":"a"},{"fid":"99","s":0,"n":"b"}]}}`
		default:
			panic("unexpected traversal request")
		}
	case "redirect":
		status = 302
		headers.Set("Location", "https://example.invalid/")
	case "public":
		if q.Get("cid") != "0" || q.Get("limit") != "20" || q.Get("offset") != "0" {
			panic("unexpected root page query")
		}
		body = `{"state":true,"data":{"count":0,"list":[]}}`
	case "network":
		return nil, fmt.Errorf("refused %s", r.URL)
	case "dns":
		return nil, &net.DNSError{Err: "not found", Name: r.URL.String(), IsNotFound: true}
	case "timeout":
		return nil, fmt.Errorf("%s: %w", r.URL, context.DeadlineExceeded)
	case "forbidden":
		status, body = 403, "secretLink p4ss"
	case "not-found":
		status, body = 404, "secretLink p4ss"
	case "method":
		status, body = 405, "secretLink p4ss"
	case "limited":
		status, body = 429, "secretLink p4ss"
	}
	return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// Run the same Execute as cmd/115driver in isolated processes so Cobra flag
// state and os.Stdout/stderr match an actual invocation, including failures.
func TestShareCLI(t *testing.T) {
	if fixture := os.Getenv("TEST_115_SHARE_FIXTURE"); fixture != "" {
		newShareClient = func() *driver.Pan115Client {
			c := driver.New()
			c.Client.SetTransport(snapTransport(fixture))
			return c
		}
		os.Args = append([]string{"115driver"}, os.Args[3:]...)
		os.Exit(Execute())
	}
	url := "https://115.com/s/secretLink"
	run := func(t *testing.T, fixture string, code int, args ...string) driver.SharePage {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestShareCLI$", "--", "share", "list", "--json"}, args...)...)
		cmd.Env = append(os.Environ(), "TEST_115_SHARE_FIXTURE="+fixture, "DRIVER115_SHARE_PASSWORD=p4ss", "DRIVER115_COOKIE=ignoreme")
		if fixture == "public" {
			cmd.Env = append(cmd.Env, "DRIVER115_SHARE_PASSWORD=")
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		var env struct {
			Success bool
			Data    driver.SharePage
			Code    int
			Error   string
		}
		expected := map[string]string{
			"network":   "connection or response read error",
			"dns":       "DNS lookup",
			"timeout":   "timed out",
			"redirect":  "HTTP 302",
			"forbidden": "HTTP 403",
			"not-found": "HTTP 404",
			"limited":   "HTTP 429",
			"method":    "HTTP 405",
			"non-json":  "response format not recognized",
		}[fixture]
		if cmd.ProcessState.ExitCode() != code || stderr.Len() > 0 ||
			bytes.Contains(out, []byte("p4ss")) || bytes.Contains(out, []byte("secretLink")) ||
			json.Unmarshal(out, &env) != nil || env.Success != (code == 0) || env.Code != code || (code != 0 && env.Error == "") || !strings.Contains(env.Error, expected) {
			t.Fatalf("unexpected exit/output: %v %s %s", cmd.ProcessState, out, stderr.String())
		}
		return env.Data
	}
	if page := run(t, "public", 0, url); page.Items == nil || len(page.Items) != 0 || page.NextOffset != nil {
		t.Fatal("expected empty page")
	}
	page := run(t, "traverse", 0, url, "--path", "剧集", "--offset", "2", "--limit", "10")
	if page.DirID != "21" || page.NextOffset == nil || *page.NextOffset != 4 || len(page.Items) != 2 ||
		page.Items[0].FileID != "9007199254740993" || page.Items[0].Size != 9007199254740995 || page.Items[1].Size != 0 || page.Items[0].ParentID != "21" {
		t.Fatalf("%+v", page)
	}
	end := run(t, `{"state":true,"data":{"cid":21,"count":"1","list":[{"cid":"50","n":"sub"}]}}`, 0, "https://115cdn.com/s/secretLink", "--dir-id", "21")
	if end.NextOffset != nil || len(end.Items) != 1 || !end.Items[0].IsDir || end.Items[0].FileID != "50" {
		t.Fatalf("%+v", end)
	}
	run(t, "duplicate", 1, url, "--path", "剧集")
	run(t, "traverse", 3, url, "--path", "missing")
	for _, fixture := range []string{
		"network", "dns", "timeout", "redirect", "forbidden", "not-found", "method", "limited", "non-json",
		`{"state":false,"error":"p4ss"}`,
		`{"state":true,"error":"secretLink","data":{"count":0,"list":[]}}`,
		`{"state":true,"data":{"count":1,"list":[]}}`,
		`{"state":true,"data":{"count":1,"list":[{"fid":"2","n":"a"}]}}`,
		`{"state":true,"data":{"count":1,"list":[{"fid":"2","n":"a","s":null}]}}`,
		`{"state":true,"data":{"count":1,"list":[{"cid":"2","n":"../a"}]}}`,
	} {
		run(t, fixture, 1, url)
	}
	for _, args := range [][]string{
		{url, "--debug"},
		{url, "--path", "../a"},
		{url, "--path", "/absolute"},
		{"https://115.com.evil/s/secretLink"},
		{url + "?password=p4ss"},
		{url, "--limit", "0"},
		{url, "--offset", "-1"},
	} {
		run(t, "invalid", 5, args...)
	}
}
