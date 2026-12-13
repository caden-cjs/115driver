package driver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"unicode"
)

// SharePage is the minimal, metadata-free view of a share snapshot.
// Unlike the legacy ShareSnapResp, it accepts both string and numeric IDs,
// flags and counts. Do not decode IDs or byte sizes through float64.
type SharePage struct {
	DirID      string       `json:"dir_id"`
	Offset     int          `json:"offset"`
	Limit      int          `json:"limit"`
	Total      int          `json:"total"`
	NextOffset *int         `json:"next_offset"`
	Items      []ShareEntry `json:"items"`
}

type ShareEntry struct {
	FileID   string `json:"file_id"`
	ParentID string `json:"parent_id"`
	Name     string `json:"name"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size"`
}

var errSharePage = errors.New("invalid or incomplete share page")

// GetSharePage uses the share listing endpoint directly, without the
// legacy CDN route or a passcode-bearing Referer. Never propagate the
// request URL or response body in errors; both may contain credentials.
func (c *Pan115Client) GetSharePage(ctx context.Context, code, password, dirID string, offset, limit int) (*SharePage, error) {
	if isCalledByAlistV3() {
		return nil, ErrorNotSupportAlist
	}
	if offset < 0 || limit < 1 {
		return nil, errSharePage
	}
	resp, err := c.NewRequest().SetContext(ctx).
		SetQueryParams(map[string]string{
			"share_code":   code,
			"receive_code": password,
			"cid":          dirID,
			"offset":       strconv.Itoa(offset),
			"limit":        strconv.Itoa(limit),
		}).Get("https://webapi.115.com/share/snap")
	// On redirect the HTTP client can return both a response and an error.
	if resp != nil && resp.StatusCode() >= 300 && resp.StatusCode() <= 599 {
		return nil, shareHTTPError(resp.StatusCode())
	}
	if err != nil {
		return nil, shareTransportError(err)
	}
	if resp == nil || !resp.IsSuccess() {
		return nil, errors.New("share request failed: no valid HTTP response")
	}
	var snap struct {
		Error string `json:"error"`
		State bool   `json:"state"`
		Data  struct {
			CID    json.Number `json:"cid"`
			Count  json.Number `json:"count"`
			Offset json.Number `json:"offset"`
			List   []struct {
				FileID     *IntString  `json:"fid"`
				CategoryID json.Number `json:"cid"`
				Name       string      `json:"n"`
				FileFlag   json.Number `json:"fc"`
				Size       json.Number `json:"s"`
			} `json:"list"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.Body(), &snap) != nil {
		return nil, errors.New("share response format not recognized")
	}
	if !snap.State || snap.Error != "" {
		return nil, errors.New("share unavailable: check link, passcode and anonymous access")
	}
	d := snap.Data
	if dirID != "0" && d.CID != "" && d.CID.String() != dirID {
		return nil, errSharePage
	}
	total, err := strconv.Atoi(d.Count.String())
	if err != nil || total < 0 || d.List == nil || len(d.List) > limit || (d.Offset != "" && d.Offset.String() != strconv.Itoa(offset)) {
		return nil, errSharePage
	}
	n := len(d.List)
	if (n == 0 && offset < total) || (n > 0 && offset > total-n) {
		return nil, errSharePage
	}
	p := &SharePage{DirID: dirID, Offset: offset, Limit: limit, Total: total, Items: make([]ShareEntry, 0, n)}
	if next := offset + n; next < total {
		p.NextOffset = &next
	}
	seen := make(map[string]bool)
	for _, r := range d.List {
		id := ""
		if r.FileID != nil {
			id = string(*r.FileID)
		}
		dir := id == "" || id == "0"
		if dir {
			id = r.CategoryID.String()
		}
		if _, err := strconv.ParseUint(id, 10, 64); err != nil || strings.HasPrefix(id, "0") || id == dirID || seen[id] {
			return nil, errSharePage
		}
		if r.Name == "" || r.Name == "." || r.Name == ".." || strings.ContainsAny(r.Name, "/\\") || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
			return nil, errSharePage
		}
		seen[id] = true
		if r.FileFlag != "" && !(dir && r.FileFlag == "0" || !dir && r.FileFlag == "1") {
			return nil, errSharePage
		}
		var size int64
		if !dir || r.Size != "" {
			size, err = r.Size.Int64()
			if err != nil || size < 0 {
				return nil, errSharePage
			}
		}
		p.Items = append(p.Items, ShareEntry{FileID: id, ParentID: dirID, Name: r.Name, IsDir: dir, Size: size})
	}
	return p, nil
}

// Classify without returning the transport error, which may include the
// complete request URL and passcode, or the HTTP response body.
func shareTransportError(err error) error {
	var dns *net.DNSError
	var timeout net.Error
	var tlsVerification *tls.CertificateVerificationError
	var certAuthority x509.UnknownAuthorityError
	var certHostname x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	var tlsHeader tls.RecordHeaderError
	switch {
	case errors.Is(err, context.Canceled):
		return errors.New("share request canceled")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("share request timed out")
	case errors.As(err, &dns):
		return errors.New("share request failed: DNS lookup")
	case errors.As(err, &tlsVerification), errors.As(err, &certAuthority), errors.As(err, &certHostname), errors.As(err, &certInvalid), errors.As(err, &tlsHeader):
		return errors.New("share request failed: TLS connection")
	default:
		return errors.New("share request failed: connection or response read error")
	}
}

func shareHTTPError(status int) error {
	reason := "unexpected HTTP response"
	switch {
	case status >= 300 && status <= 399:
		reason = "redirect not followed"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		reason = "anonymous request not authorized or blocked"
	case status == http.StatusMethodNotAllowed:
		reason = "share endpoint did not accept the request method"
	case status == http.StatusNotFound:
		reason = "share listing endpoint did not return a resource"
	case status == http.StatusTooManyRequests:
		reason = "request rate limited"
	case status >= 500:
		reason = "upstream server error"
	}
	return fmt.Errorf("share request failed: HTTP %d (%s)", status, reason)
}
