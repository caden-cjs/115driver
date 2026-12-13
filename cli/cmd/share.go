package cmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SheltonZhu/115driver/cli/internal/output"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/go-resty/resty/v2"
	"github.com/spf13/cobra"
)

var (
	shareURL      = regexp.MustCompile(`^https://(?:115|115cdn)\.com/s/([A-Za-z0-9_-]{1,128})/?$`)
	shareDirID    = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})$`)
	drivePrefix   = regexp.MustCompile(`^[a-zA-Z]:`)
	sharePassword = regexp.MustCompile(`^[a-zA-Z0-9]{0,32}$`)
)

type silentShareLogger struct{}

func (silentShareLogger) Errorf(string, ...any) {}
func (silentShareLogger) Warnf(string, ...any)  {}
func (silentShareLogger) Debugf(string, ...any) {}

var newShareClient = func() *driver.Pan115Client { return driver.New() }

func init() {
	var path, id string
	var offset, limit int
	share := &cobra.Command{Use: "share", Short: "Inspect shared links or save selected files"}
	list := &cobra.Command{
		Use: "list URL", Short: "List one page of an anonymous 115 share (passcode: DRIVER115_SHARE_PASSWORD)",
		Args: cobra.ExactArgs(1),
		// Override the root account preflight: this command never uses saved cookies.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			printer = output.NewPrinter(jsonOutput)
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			match := shareURL.FindStringSubmatch(args[0])
			if match == nil {
				return &exitError{output.ExitArgs, "expected https://115.com/s/CODE or https://115cdn.com/s/CODE without query or fragment"}
			}
			if debugMode || cookieFlag != "" || profile != "" || configPath != "" {
				return &exitError{output.ExitArgs, "anonymous share listing does not support debug or account flags"}
			}
			if _, err := strconv.ParseUint(id, 10, 64); err != nil || !shareDirID.MatchString(id) || offset < 0 || limit < 1 || limit > 500 {
				return &exitError{output.ExitArgs, "invalid directory ID, offset or limit"}
			}
			if cmd.Flags().Changed("path") && (!fs.ValidPath(path) || path == "." || drivePrefix.MatchString(path) || strings.Contains(path, "\\") || strings.IndexFunc(path, unicode.IsControl) >= 0) {
				return &exitError{output.ExitArgs, "expected a safe relative directory path"}
			}
			password := os.Getenv("DRIVER115_SHARE_PASSWORD")
			if !sharePassword.MatchString(password) {
				return &exitError{output.ExitArgs, "invalid share passcode format"}
			}
			c := newShareClient()
			c.Client.SetLogger(silentShareLogger{}).SetRedirectPolicy(resty.NoRedirectPolicy()).SetTimeout(15 * time.Second).SetResponseBodyLimit(8 << 20)
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
			defer cancel()
			dir := id
			for _, component := range strings.Split(path, "/") {
				if component == "" {
					break
				}
				var err error
				dir, err = findShareDir(ctx, c, match[1], password, dir, component)
				if err != nil {
					return err
				}
			}
			page, err := c.GetSharePage(ctx, match[1], password, dir, offset, limit)
			if err != nil {
				return err
			}
			if jsonOutput {
				printer.PrintSuccess(page)
				return nil
			}
			for _, f := range page.Items {
				kind := "file"
				if f.IsDir {
					kind = "dir"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d\t%q\n", kind, f.FileID, f.Size, f.Name)
			}
			if page.NextOffset != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Next page: --dir-id %s --offset %d\n", dir, *page.NextOffset)
			}
			return nil
		},
	}
	list.Flags().StringVar(&id, "dir-id", "0", "Share directory ID")
	list.Flags().StringVar(&path, "path", "", "Exact relative directory path")
	list.MarkFlagsMutuallyExclusive("dir-id", "path")
	list.Flags().IntVar(&offset, "offset", 0, "Zero-based offset")
	list.Flags().IntVar(&limit, "limit", 20, "Page size (1-500)")
	share.AddCommand(list, newShareSaveCommand())
	rootCmd.AddCommand(share)
}

// Search every page to detect duplicate directory names. Fail closed if
// listings change or the server ignores offsets during traversal.
func findShareDir(ctx context.Context, c *driver.Pan115Client, code, password, parent, name string) (string, error) {
	var found string
	seen := map[string]bool{}
	total := -1
	for offset := 0; ; {
		page, err := c.GetSharePage(ctx, code, password, parent, offset, 100)
		if err != nil {
			return "", err
		}
		if total >= 0 && total != page.Total {
			return "", fmt.Errorf("share listing changed; retry with --dir-id")
		}
		total = page.Total
		for _, item := range page.Items {
			if seen[item.FileID] {
				return "", fmt.Errorf("repeated share entry; retry with --dir-id")
			}
			seen[item.FileID] = true
			if item.IsDir && item.Name == name {
				if found != "" {
					return "", fmt.Errorf("ambiguous directory name; use --dir-id")
				}
				found = item.FileID
			}
		}
		if page.NextOffset == nil {
			break
		}
		offset = *page.NextOffset
	}
	if found == "" {
		return "", &exitError{output.ExitNotFound, "share directory not found"}
	}
	return found, nil
}
