package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SheltonZhu/115driver/cli/internal/auth"
	"github.com/SheltonZhu/115driver/cli/internal/output"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/go-resty/resty/v2"
	"github.com/spf13/cobra"
)

const maxShareRows = 20000

func validSaveIDs(ids []string, allowRoot bool) bool {
	if len(ids) == 0 || len(ids) > 500 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if _, err := strconv.ParseUint(id, 10, 64); err != nil || !shareDirID.MatchString(id) || (!allowRoot && id == "0") || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func newShareSaveCommand() *cobra.Command {
	var ids, sources, targets []string
	cmd := &cobra.Command{
		Use:   "save URL",
		Short: "Submit selected share files to a non-root directory using DRIVER115_COOKIE",
		Args:  cobra.ExactArgs(1),
		// Do not use implicit profile selection or the root debug/auth preflight.
		PersistentPreRunE: func(*cobra.Command, []string) error {
			printer = output.NewPrinter(jsonOutput)
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			match := shareURL.FindStringSubmatch(args[0])
			password := os.Getenv("DRIVER115_SHARE_PASSWORD")
			if debugMode || cookieFlag != "" || configPath != "" || profile != "" || match == nil || !sharePassword.MatchString(password) {
				return &exitError{output.ExitArgs, "use a canonical share link and environment credentials only; debug is disabled"}
			}
			if len(sources) == 0 {
				sources = []string{"0"}
			}
			if !validSaveIDs(ids, false) || !validSaveIDs(sources, true) || len(targets) != 1 || !validSaveIDs(targets, false) {
				return &exitError{output.ExitArgs, "provide unique file IDs and source directory IDs, and exactly one non-root destination ID"}
			}
			var cr driver.Credential
			raw := strings.TrimSuffix(strings.TrimSpace(os.Getenv(auth.EnvCookie)), ";")
			if cr.FromCookie(raw) != nil || strings.ContainsAny(raw, "\r\n") {
				return &exitError{output.ExitAuth, "valid DRIVER115_COOKIE required; save not submitted"}
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			c := newShareClient()
			c.Client.SetLogger(silentShareLogger{}).SetRedirectPolicy(resty.NoRedirectPolicy()).SetTimeout(15 * time.Second).SetResponseBodyLimit(8 << 20)
			names, err := selectedShareFiles(ctx, c, match[1], password, sources, ids)
			if err != nil {
				return err
			}
			// Share only the transport, never the anonymous client's cookies, hooks or retry policy.
			acct := shareAccount{cookie: cr.Cookie(), client: &http.Client{
				Transport: c.Client.GetClient().Transport, Timeout: 30 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}}
			if err := acct.save(ctx, match[1], password, ids, targets[0], names); err != nil {
				return err
			}
			if jsonOutput {
				printer.PrintSuccess(map[string]any{"accepted": true, "file_ids": ids, "to_dir_id": targets[0], "completed": false, "verified": false})
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "Save request accepted. Check the destination to verify completion.")
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&ids, "file-id", nil, "Selected regular file ID (repeat for each file)")
	cmd.Flags().StringArrayVar(&sources, "source-dir-id", nil, "Immediate parent in the share (repeat per directory; default 0)")
	cmd.Flags().StringArrayVar(&targets, "to-dir-id", nil, "Existing non-root destination directory ID (required)")
	return cmd
}

// The receive API also accepts directory IDs. Verify the full selection
// before using any account credentials; do not recurse or expand directories.
func selectedShareFiles(ctx context.Context, c *driver.Pan115Client, code, password string, dirs, ids []string) (map[string]bool, error) {
	wanted, seen, names := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	invalid := errors.New("share selection missing, ambiguous or not regular files; save not submitted")
	for _, dir := range dirs {
		total := -1
		for offset := 0; ; {
			p, err := c.GetSharePage(ctx, code, password, dir, offset, 100)
			if err != nil {
				return nil, err
			}
			if p.Total > maxShareRows || total >= 0 && p.Total != total {
				return nil, invalid
			}
			total = p.Total
			for _, item := range p.Items {
				if seen[item.FileID] || len(seen) >= maxShareRows {
					return nil, invalid
				}
				seen[item.FileID] = true
				if !wanted[item.FileID] {
					continue
				}
				if item.IsDir || names[item.Name] {
					return nil, invalid
				}
				names[item.Name] = true
			}
			if p.NextOffset == nil {
				break
			}
			offset = *p.NextOffset
		}
	}
	if len(names) != len(ids) {
		return nil, invalid
	}
	return names, nil
}

type shareAccount struct {
	client *http.Client
	cookie string
}

// A failed read stops before the POST. A failed POST is never replayed,
// even if a redirect, timeout or broken connection hides the acknowledgement.
func (a shareAccount) request(ctx context.Context, endpoint string, form url.Values, target any) bool {
	method := http.MethodGet
	var body io.Reader
	var encoded string
	if form != nil {
		method = http.MethodPost
		encoded = form.Encode()
		body = io.NopCloser(strings.NewReader(encoded)) // no GetBody
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return false
	}
	req.Header.Set("Cookie", a.cookie)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.ContentLength = int64(len(encoded))
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	const max = 8 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	return err == nil && len(b) <= max && json.Unmarshal(b, target) == nil
}

type saveStatus struct {
	State *bool       `json:"state"`
	Error string      `json:"error"`
	Errno json.Number `json:"errno"`
}

func (s saveStatus) ok() bool {
	return s.State != nil && *s.State && s.Error == "" && (s.Errno == "" || s.Errno == "0")
}

func (a shareAccount) save(ctx context.Context, code, password string, ids []string, dest string, names map[string]bool) error {
	var account struct {
		saveStatus
		Data struct {
			UserID json.Number `json:"user_id"`
		} `json:"data"`
	}
	if !a.request(ctx, driver.ApiUserInfo+"&_="+strconv.FormatInt(time.Now().Unix(), 10), nil, &account) || !account.ok() || !validSaveIDs([]string{account.Data.UserID.String()}, false) {
		return &exitError{output.ExitAuth, "could not verify account; save not submitted"}
	}
	if err := a.checkDestination(ctx, dest, names); err != nil {
		return err
	}
	form := url.Values{"user_id": {account.Data.UserID.String()}, "share_code": {code}, "receive_code": {password}, "file_id": {strings.Join(ids, ",")}, "cid": {dest}}
	var ack saveStatus
	if a.request(ctx, "https://webapi.115.com/share/receive", form, &ack) {
		if ack.ok() {
			return nil
		}
		if ack.State != nil && !*ack.State {
			return errors.New("share save rejected by provider")
		}
	}
	return &exitError{output.ExitNetwork, "save outcome unknown; check destination before retrying"}
}

func (a shareAccount) checkDestination(ctx context.Context, dest string, names map[string]bool) error {
	invalid := errors.New("could not verify destination; save not submitted")
	total := -1
	seen := map[string]bool{}
	for offset := 0; ; {
		q := url.Values{"aid": {"1"}, "cid": {dest}, "offset": {strconv.Itoa(offset)}, "limit": {"100"}, "show_dir": {"1"}, "o": {"user_ptime"}, "asc": {"1"}, "snap": {"0"}, "natsort": {"0"}, "format": {"json"}, "fc_mix": {"0"}}
		var p struct {
			saveStatus
			CID    json.Number `json:"cid"`
			Count  json.Number `json:"count"`
			Offset json.Number `json:"offset"`
			Data   []struct {
				Name string `json:"n"`
			} `json:"data"`
		}
		if !a.request(ctx, driver.ApiFileList+"?"+q.Encode(), nil, &p) || !p.ok() || p.CID.String() != dest || p.Offset.String() != strconv.Itoa(offset) || p.Data == nil {
			return invalid
		}
		count, err := strconv.Atoi(p.Count.String())
		if err != nil || count < 0 || count > maxShareRows || total >= 0 && count != total || len(p.Data) > 100 || offset+len(p.Data) > count || len(p.Data) == 0 && offset < count {
			return invalid
		}
		total = count
		for _, f := range p.Data {
			if f.Name == "" || seen[f.Name] {
				return invalid
			}
			seen[f.Name] = true
			if names[f.Name] {
				return errors.New("name already exists at destination; save not submitted")
			}
		}
		offset += len(p.Data)
		if offset == total {
			return nil
		}
	}
}
