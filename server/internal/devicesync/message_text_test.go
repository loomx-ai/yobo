package devicesync

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func TestLongMessageTextAcrossDetailStreamAndOfflineSnapshot(t *testing.T) {
	f, d, other := newFixture(t), newTestDevice(), newTestDevice()
	for _, device := range []testDevice{d, other} {
		f.addDevice(t, device, []string{state.SyncView})
	}
	const talk = "/sync/v1/conversations/talk"
	request := func(device testDevice, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return call(f.remote, device.request(method, path, f.environment, body))
	}
	var before Cursor
	if err := json.Unmarshal(f.detail(t, d)["cursor"], &before); err != nil {
		t.Fatal(err)
	}
	original := strings.Repeat("\u754c🌍\n<&\x00", 450000) + "private tail"
	setText := func(text string) {
		t.Helper()
		if err := f.store.Update("test.message_text", "talk", "", func(st *state.State) error {
			for i := range st.Messages {
				if st.Messages[i].ID == "long-text" {
					st.Messages[i].Text = text
					return nil
				}
			}
			st.Messages = append(st.Messages, chat.Message{ID: "long-text", ConversationID: "talk", Role: "assistant", Text: text, Created: state.Now()})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setText(original)
	find := func(rows []state.SyncObject) state.SyncObject {
		t.Helper()
		for _, row := range rows {
			if row.ID == "long-text" {
				return row
			}
		}
		t.Fatal("missing long message")
		return state.SyncObject{}
	}
	checkRef := func(row state.SyncObject, want, snapshot string, replay bool) {
		t.Helper()
		ref := row.TextReference
		if ref == nil || ref.Bytes != len(want) || ref.Checksum != digest([]byte(want)) || ref.Snapshot != snapshot || ref.Replay != replay || len(row.Value) > 16<<10 {
			t.Fatalf("invalid reference or unbounded row: %v, row bytes %d", ref, len(row.Value))
		}
	}
	type detailResponse struct{ Messages []state.SyncObject }
	for _, path := range []string{talk + "?text_refs=1", talk + "/history?at=long-text&text_refs=1"} {
		response := request(d, "GET", path, nil)
		wantStatus(t, response, 200)
		if response.Body.Len() > 256<<10 {
			t.Fatalf("page exceeded budget: %d", response.Body.Len())
		}
		checkRef(find(parseResponse[detailResponse](t, response).Messages), original, "", false)
	}
	previous := request(d, "GET", talk, nil)
	wantStatus(t, previous, 200)
	if row := find(parseResponse[detailResponse](t, previous).Messages); row.TextReference != nil || len(row.Value) < len(original) {
		t.Fatal("unnegotiated client lost inline text")
	}
	sub := request(d, "POST", "/sync/v1/subscriptions?multipart=1&text_refs=1", map[string]any{"scopes": []Cursor{before}})
	wantStatus(t, sub, 200)
	server := httptest.NewServer(f.remote)
	t.Cleanup(server.Close)
	stream := streamScanner(t, server, f, d, "/sync/v1/subscriptions/"+parseResponse[map[string]string](t, sub)["id"]+"/events")
	var commit batch
	if err := json.Unmarshal(streamFrame(t, stream, "commit"), &commit); err != nil {
		t.Fatal(err)
	}
	live := find(commit.Changes)
	checkRef(live, original, "", false)
	textPath := func(row state.SyncObject, offset int, c Cursor) string {
		query := url.Values{"dataEpoch": {c.DataEpoch}, "authorizationVersion": {strconv.FormatUint(c.AuthorizationVersion, 10)},
			"revision": {strconv.FormatInt(row.Revision, 10)}, "offset": {strconv.Itoa(offset)}}
		if row.TextReference.Snapshot != "" {
			query.Set("snapshot", row.TextReference.Snapshot)
		}
		if row.TextReference.Replay {
			query.Set("replay", "1")
		}
		return talk + "/messages/long-text/text?" + query.Encode()
	}
	read := func(row state.SyncObject, want string, limit int) {
		t.Helper()
		var got strings.Builder
		for offset := 0; offset < limit; {
			response := request(d, "GET", textPath(row, offset, before), nil)
			wantStatus(t, response, 200)
			part := parseResponse[state.SyncMessageTextChunk](t, response)
			if part.NextOffset != offset+len(part.Text) || part.NextOffset <= offset || len(part.Text) > state.SyncMessageTextChunkBytes || !utf8.ValidString(part.Text) {
				t.Fatalf("invalid chunk at byte %d", offset)
			}
			got.WriteString(part.Text)
			offset = part.NextOffset
		}
		if got.Len() > len(want) || got.String() != want[:got.Len()] {
			t.Fatal("read returned the wrong text revision")
		}
	}
	read(live, original, 1)
	wantStatus(t, request(d, "GET", textPath(live, 1, before), nil), 400)
	wrongEpoch := before
	wrongEpoch.DataEpoch = "old"
	wantStatus(t, request(d, "GET", textPath(live, 0, wrongEpoch), nil), 409)
	wrongAuth := before
	wrongAuth.AuthorizationVersion++
	wantStatus(t, request(d, "GET", textPath(live, 0, wrongAuth), nil), 403)
	wantStatus(t, request(d, "GET", strings.Replace(textPath(live, 0, before), "/talk/", "/secret/", 1), nil), 403)

	input := map[string]string{"expectedDataEpoch": before.DataEpoch}
	created := request(d, "POST", talk+"/history-snapshots", input)
	wantStatus(t, created, 201)
	snapshot := parseResponse[state.SyncHistory](t, created)
	path := talk + "/history-snapshots/" + snapshot.ID
	nextText := strings.Repeat("\u7f16\u8f91🙂\n", 12000)
	setText(nextText)
	wantStatus(t, request(d, "GET", textPath(live, 0, before), nil), 409)
	baseline := request(d, "GET", path+"?text_refs=1", nil)
	wantStatus(t, baseline, 200)
	baselineRow := find(parseResponse[struct{ Items []state.SyncObject }](t, baseline).Items)
	checkRef(baselineRow, original, snapshot.ID, false)
	var otherCursor Cursor
	if err := json.Unmarshal(f.detail(t, other)["cursor"], &otherCursor); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, request(other, "GET", textPath(baselineRow, 0, otherCursor), nil), 410)
	read(baselineRow, original, state.SyncMessageTextChunkBytes+1)
	wantStatus(t, request(d, "POST", path, input), 200)
	replay := request(d, "GET", path+"?text_refs=1&after="+strconv.FormatInt(snapshot.Sequence, 10), nil)
	wantStatus(t, replay, 200)
	replayRow := find(parseResponse[struct{ Items []state.SyncObject }](t, replay).Items)
	checkRef(replayRow, nextText, snapshot.ID, true)
	setText("changed after the completion watermark")
	read(replayRow, nextText, len(nextText))
	wantStatus(t, request(d, "POST", path, map[string]any{"expectedDataEpoch": before.DataEpoch, "release": true}), 200)
	wantStatus(t, request(d, "GET", textPath(baselineRow, 0, before), nil), 410)
	setText(nextText)
	current := request(d, "GET", talk+"?text_refs=1", nil)
	wantStatus(t, current, 200)
	currentRow := find(parseResponse[detailResponse](t, current).Messages)
	first := request(d, "GET", textPath(currentRow, 0, before), nil)
	wantStatus(t, first, 200)
	nextOffset := parseResponse[state.SyncMessageTextChunk](t, first).NextOffset
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+d.id, nil)), 200)
	wantStatus(t, request(d, "GET", textPath(currentRow, nextOffset, before), nil), 403)
}
