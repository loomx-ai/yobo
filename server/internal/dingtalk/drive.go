package dingtalk

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (c *Client) downloadDrive(ctx context.Context, token string, p Destination, m Media, limit int64) ([]byte, string, error) {
	if p.Staff == "" {
		return nil, "", errFileUnavailable
	}
	user, err := c.Staff(ctx, token, p.Staff)
	if err != nil || user.UnionID == "" {
		return nil, "", errFileUnavailable
	}
	union := user.UnionID
	if (m.Space == "" || m.File == "") && p.Kind == "group" && m.CreatedAt > 0 {
		var group struct{ Space struct{ SpaceID string } }
		err = c.request(ctx, http.MethodPost, api+"/v1.0/convFile/conversations/spaces/query", token, object{"openConversationId": p.Conversation, "unionId": union}, &group)
		if err != nil || group.Space.SpaceID == "" {
			return nil, "", errFileUnavailable
		}
		m.Space = group.Space.SpaceID
		m.File, m.Name, err = c.matchGroupFile(ctx, token, union, m)
		if err != nil {
			return nil, "", err
		}
	}
	if !validDriveID(m.Space) || !validDriveID(m.File) {
		return nil, "", errFileUnavailable
	}
	var info struct {
		HeaderSignatureInfo struct {
			ResourceURLs []string
			Headers      map[string]string
		}
	}
	endpoint := api + "/v1.0/storage/spaces/" + url.PathEscape(m.Space) + "/dentries/" + url.PathEscape(m.File) + "/downloadInfos/query?unionId=" + url.QueryEscape(union)
	err = c.request(ctx, http.MethodPost, endpoint, token, object{}, &info)
	if err != nil || len(info.HeaderSignatureInfo.ResourceURLs) == 0 {
		return nil, "", errFileUnavailable
	}
	data, err := c.fetchMedia(ctx, info.HeaderSignatureInfo.ResourceURLs[0], info.HeaderSignatureInfo.Headers, limit)
	return data, m.Name, err
}

func validDriveID(id string) bool {
	return id != "" && len(id) <= 256 && id != "." && id != ".." && !strings.ContainsAny(id, "/\\%")
}

func (c *Client) matchGroupFile(ctx context.Context, token, union string, m Media) (string, string, error) {
	if !validDriveID(m.Space) {
		return "", "", errFileUnavailable
	}
	endpoint := api + "/v1.0/storage/spaces/" + url.PathEscape(m.Space) + "/dentries/listAll?unionId=" + url.QueryEscape(union)
	var id, name, cursor string
	for range 3 {
		var result struct {
			NextToken string
			Dentries  []struct {
				ID, Name, Type, CreateTime string
			}
		}
		option := object{"maxResults": 50}
		if cursor != "" {
			option["nextToken"] = cursor
		}
		if err := c.request(ctx, http.MethodPost, endpoint, token, object{"option": option}, &result); err != nil {
			return "", "", err
		}
		for _, f := range result.Dentries {
			if f.Type != "FILE" || !validDriveID(f.ID) {
				continue
			}
			when, err := time.Parse(time.RFC3339Nano, f.CreateTime)
			ms := when.UnixMilli()
			if err != nil {
				ms, _ = strconv.ParseInt(f.CreateTime, 10, 64)
			}
			// Without a filename, only an exact timestamp is strong enough to attach a group file.
			delta := ms - m.CreatedAt
			if m.Name == "attachment" && delta != 0 || m.Name != "attachment" && (f.Name != m.Name || delta < -10000 || delta > 10000) {
				continue
			}
			if id != "" && id != f.ID {
				return "", "", errFileUnavailable
			}
			id, name = f.ID, f.Name
		}
		cursor = result.NextToken
		if cursor == "" {
			break
		}
	}
	if id == "" {
		return "", "", errFileUnavailable
	}
	return id, name, nil
}
