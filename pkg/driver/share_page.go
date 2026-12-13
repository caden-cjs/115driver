package driver

import (
	"context"
	"encoding/json"
	"errors"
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

// GetSharePage performs a single read using the same endpoint and headers
// as GetShareSnapWithUA. Never propagate a URL, response body or referer
// in the returned error; all three may contain credentials.
func (c *Pan115Client) GetSharePage(ctx context.Context, code, password, dirID string, offset, limit int) (*SharePage, error) {
	if isCalledByAlistV3() {
		return nil, ErrorNotSupportAlist
	}
	if offset < 0 || limit < 1 {
		return nil, errSharePage
	}
	resp, err := c.shareSnapRequest(UA115Browser, code, password, dirID, QueryOffset(offset), QueryLimit(limit)).SetContext(ctx).Get(ApiShareSnap)
	if err != nil || !resp.IsSuccess() {
		return nil, errors.New("share request failed")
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
		return nil, errSharePage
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
