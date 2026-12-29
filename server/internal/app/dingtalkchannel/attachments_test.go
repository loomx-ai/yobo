package dingtalkchannel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func TestDingTalkDriveCardAndGroupQuote(t *testing.T) {
	for _, group := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct card", true: "group quote"}[group], func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot")
			if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
				t.Fatal(err)
			}
			m := channeltest.Message(account, "drive", group, "owner", "org", "")
			m.MsgType, m.Content = "interactiveCard", json.RawMessage(`{"title":"Shared doc","biz_custom_action_url":"https://alidocs.dingtalk.com/share?route=previewDentry&type=file&spaceId=space&fileId=file"}`)
			if group {
				m.Mention = true
				if err := json.Unmarshal([]byte(`{"msgtype":"text","content":null,"text":{"content":"Read the file","isReplyMsg":true,"repliedMsg":{"msgType":"file","createdAt":1760000000000,"content":{"fileName":"notes.txt"}}}}`), &m); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Accept(s.Context, account, m); err != nil {
				t.Fatal(err)
			}
			s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/v1.0/oauth2/accessToken":
					return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
				case "/topapi/v2/user/get":
					return channeltest.Response(200, `{"errcode":0,"result":{"unionid":"fixture-user"}}`), nil
				case "/v1.0/convFile/conversations/spaces/query":
					return channeltest.Response(200, `{"space":{"spaceId":"space"}}`), nil
				case "/v1.0/storage/spaces/space/dentries/listAll":
					return channeltest.Response(200, `{"dentries":[{"type":"FILE","createTime":"1760000000000","name":"other.txt","id":"wrong"},{"type":"FILE","createTime":"1760000000000","name":"notes.txt","id":"file"}]}`), nil
				case "/v1.0/storage/spaces/space/dentries/file/downloadInfos/query":
					return channeltest.Response(200, `{"headerSignatureInfo":{"resourceUrls":["https://media.dingtalk.com/f"],"headers":{"x-oss-security-token":"signed-token"}}}`), nil
				case "/f":
					if r.Header.Get("x-oss-security-token") != "signed-token" || r.Header.Get("x-acs-dingtalk-access-token") != "" {
						t.Fatal("unexpected download headers")
					}
					return channeltest.Response(200, "Shared document content"), nil
				default:
					t.Fatalf("unexpected request: %s", r.URL.Path)
					return nil, context.Canceled
				}
			})
			s.PrepareMedia()
			st, _ := a.Store.Snapshot()
			if len(st.Files) != 1 || st.Files[0].DingTalkExcerpt != "Shared document content" || st.Runs[0].Status != "queued" {
				t.Fatalf("Drive content not available: %+v", st.Runs)
			}
		})
	}
}

func TestDingTalkNativeAudioAndVideoPayloads(t *testing.T) {
	audioPath, videoPath := os.Getenv("YOBO_TEST_DINGTALK_AUDIO"), os.Getenv("YOBO_TEST_DINGTALK_VIDEO")
	if audioPath == "" || videoPath == "" {
		t.Skip("provide local audio and MP4 fixtures to check native DingTalk payloads with ffmpeg")
	}
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	if err := s.Accept(s.Context, account, channeltest.Message(account, "av", true, "owner", "org", "Send a voice message and video")); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Store.Snapshot()
	r := st.Runs[0]
	if err := a.Store.Update("test", "", "", func(st *state.State) error {
		st.Run(r.ID).Status = "completed"
		for _, file := range []struct{ id, name, path string }{
			{"audio", "voice.wav", audioPath}, {"video", "clip.mp4", videoPath},
		} {
			data, err := os.ReadFile(file.path)
			if err != nil {
				return err
			}
			st.Files = append(st.Files, state.StoredFile{File: workspace.File{ID: file.id, Name: file.name, Kind: "artifact", RunID: r.ID, ConversationID: r.ConversationID, Checksum: hash(string(data))}, LocalPath: file.path, DingTalkVoice: file.id == "audio"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Store.Snapshot()
	p := *dingtalkchannel.Receipt(&st, r.DingTalkReceipt)
	var kinds, keys []string
	s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/media/upload":
			kind := req.URL.Query().Get("type")
			kinds = append(kinds, kind)
			return channeltest.Response(200, marshal(object{"errcode": 0, "media_id": "fixture-" + kind})), nil
		case "/v1.0/robot/groupMessages/send":
			var payload object
			_ = json.NewDecoder(req.Body).Decode(&payload)
			key := str(payload, "msgKey")
			keys = append(keys, key)
			var param object
			if err := json.Unmarshal([]byte(str(payload, "msgParam")), &param); err != nil {
				t.Fatal(err)
			}
			if str(payload, "openConversationId") != p.Target.Conversation || str(param, "duration") == "" {
				t.Fatalf("wrong conversation or missing duration: %v", payload)
			}
			if key == "sampleAudio" && str(param, "mediaId") != "fixture-voice" || key == "sampleVideo" && (str(param, "picMediaId") != "fixture-image" || str(param, "videoMediaId") != "fixture-file") {
				t.Fatalf("wrong media IDs: %v", param)
			}
			return channeltest.Response(200, `{"processQueryKey":"sent"}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.Path)
			return nil, context.Canceled
		}
	})
	for _, id := range []string{"audio", "video"} {
		if state := deliverPart(t, s, p, "", dingtalk.Delivery{Kind: "artifact", FileID: id}); state != "sent" {
			t.Fatalf("%s: %s", id, state)
		}
	}
	if strings.Join(kinds, ",") != "voice,image,file" || strings.Join(keys, ",") != "sampleAudio,sampleVideo" {
		t.Fatalf("wrong media routes: %v %v", kinds, keys)
	}
}
