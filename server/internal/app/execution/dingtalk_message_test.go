package execution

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
)

func TestDingTalkQuotedAttachmentsReachBot(t *testing.T) {
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot")
	if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/v1.0/robot/messageFiles/download":
			var payload object
			_ = json.NewDecoder(r.Body).Decode(&payload)
			return channeltest.Response(200, marshal(object{"downloadUrl": "https://media.dingtalk.com/" + str(payload, "downloadCode")})), nil
		case "/file":
			return channeltest.Response(200, "Attachment evidence from the original file."), nil
		case "/picture":
			return channeltest.Response(200, "\x89PNG\r\n\x1a\nfixture"), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL.Path)
			return nil, context.Canceled
		}
	})
	m := channeltest.Message(account, "original", false, "owner", "org", "")
	m.MsgType, m.Content = "file", json.RawMessage(`{"downloadCode":"file","fileName":"notes.txt"}`)
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	s.PrepareMedia()

	m = channeltest.Message(account, "quote", false, "owner", "org", "")
	if err := json.Unmarshal([]byte(`{"msgtype":"reply","text":{"content":"Compare the attachments","repliedMsg":{"msgType":"richText","content":{"richText":[{"msgType":"picture","downloadCode":"picture"},{"type":"picture","pictureDownloadCode":"picture"}],"repliedMsg":{"msgType":"text","content":{"text":"Earlier context"}}}}}}`), &m); err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	s.PrepareMedia()
	st, _ := a.store.Snapshot()
	r := st.Runs[1]
	if r.Status != "queued" || len(r.Files) != 1 || !strings.Contains(r.Goal, "Earlier context") {
		t.Fatalf("nested quote lost its text or image: %+v", r)
	}

	m = channeltest.Message(account, "cached-quote", false, "owner", "org", "Summarize the file")
	m.QuoteMessage = json.RawMessage(`{"msgId":"original","msgtype":"file"}`)
	if err := s.Accept(s.Context, account, m); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	r = st.Runs[2]
	if r.Status != "queued" || len(r.Files) != 1 || r.Files[0] != st.Runs[0].Files[0] {
		t.Fatalf("exact cached quote did not recover the file: %+v", r)
	}
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		if !strings.Contains(in.Prompt, "Attachment evidence from the original file.") {
			t.Fatal("attachment excerpt not given to the model")
		}
		return "ok", nil
	}
	a.process(s.Context, r)
}

func TestDingTalkSendsOnlyReportedArtifactsToOrigin(t *testing.T) {
	for _, name := range []string{"separate media", "file fallback", "structured card", "ambiguous card update"} {
		t.Run(name, func(t *testing.T) { testDingTalkReportedArtifacts(t, name) })
	}
}

func testDingTalkReportedArtifacts(t *testing.T, mode string) {
	a, s := newDingTalkTest(t)
	account, primary, _ := s.Pair(t, "robot")
	cardMode := mode == "structured card" || mode == "ambiguous card update"
	if cardMode {
		if err := s.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: primary, Reply: dingtalk.ReplySettings{Mode: "card", Template: dingtalk.StructuredTemplate}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Accept(s.Context, account, channeltest.Message(account, "media-reply", false, "owner", "org", "Send the results")); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	root := st.Runs[0]
	if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Update("test", "", "", func(st *State) error {
		r := st.Run(root.ID)
		r.Role, r.Status, r.Phase = "worker", "completed", "done"
		r.Report = &WorkReport{Outcome: "result", Summary: "Here are the files", ArtifactIDs: []string{"image", "notes", "foreign"}}
		for _, f := range []struct{ id, name, body, conv string }{
			{"image", "photo.png", "\x89PNG\r\n\x1a\nfixture", r.ConversationID},
			{"notes", "notes.txt", "test notes", r.ConversationID},
			{"private", "private.txt", "not reported", r.ConversationID},
			{"foreign", "foreign.txt", "another conversation", "elsewhere"},
		} {
			path := filepath.Join(a.dataDir, "files", f.id)
			if err := os.WriteFile(path, []byte(f.body), 0600); err != nil {
				return err
			}
			st.Files = append(st.Files, StoredFile{File: File{ID: f.id, ConversationID: f.conv, RunID: r.ID, Name: f.name, Kind: "artifact", Checksum: hash(f.body)}, LocalPath: path})
		}
		w := WorkItem{ID: "work", ActiveRunID: r.ID, RunIDs: []string{r.ID}, Status: "completed", ConversationID: r.ConversationID, Result: r.Report.Summary}
		d := newWorkDelivery(st, &w)
		st.Deliveries = append(st.Deliveries, d)
		dingtalkchannel.QueueArtifacts(st, r, d)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var sent, imageUploads []string
	s.Client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		case "/media/upload":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			uploaded, header, err := r.FormFile("media")
			if uploaded != nil {
				_ = uploaded.Close()
			}
			if err != nil || (header.Filename != "photo.png" && header.Filename != "notes.txt") {
				t.Fatalf("unexpected upload: %v %v", header, err)
			}
			if header.Filename == "photo.png" {
				kind := r.URL.Query().Get("type")
				imageUploads = append(imageUploads, kind)
				if mode == "file fallback" && kind == "image" {
					return channeltest.Response(400, `{"errcode":1}`), nil
				}
			}
			return channeltest.Response(200, `{"errcode":0,"media_id":"fixture"}`), nil
		case "/v1.0/card/streaming", "/v1.0/card/instances/deliver":
			return channeltest.Response(200, `{"success":true}`), nil
		case "/v1.0/card/instances":
			if r.Method == http.MethodPut {
				var payload object
				_ = json.NewDecoder(r.Body).Decode(&payload)
				blocks := str(obj(obj(payload, "cardData"), "cardParamMap"), "blockList")
				if !strings.Contains(blocks, `"mediaId":"fixture"`) {
					t.Fatalf("structured card lost the image: %s", blocks)
				}
				sent = append(sent, "cardImage")
				if mode == "ambiguous card update" {
					return nil, context.DeadlineExceeded
				}
			}
			return channeltest.Response(200, `{"success":true}`), nil
		case "/v1.0/robot/oToMessages/batchSend":
			var payload object
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if !strings.Contains(marshal(payload["userIds"]), "owner") {
				t.Fatalf("unexpected destination: %v", payload["userIds"])
			}
			sent = append(sent, str(payload, "msgKey"))
			key := "sent-" + str(payload, "msgKey")
			if str(decode([]byte(str(payload, "msgParam"))), "fileName") == "photo.png" {
				key = "sent-fallback-image"
			}
			return channeltest.Response(200, marshal(object{"processQueryKey": key})), nil
		default:
			t.Fatalf("unexpected delivery request: %s", r.URL.Path)
			return nil, context.Canceled
		}
	})
	for range 5 {
		s.Deliver()
	}
	want := "sampleText,sampleImageMsg,sampleFile"
	if cardMode {
		want = "cardImage,sampleFile"
	} else if mode == "file fallback" {
		if strings.Join(imageUploads, ",") != "image,file" {
			t.Fatalf("image was not retried as an ordinary file: %v", imageUploads)
		}
		want = "sampleText,sampleFile,sampleFile"
	}
	if strings.Join(sent, ",") != want {
		t.Fatalf("unexpected deliveries: %v", sent)
	}
	reply := channeltest.Message(account, "media-reply-quote", false, "owner", "org", "Review your file")
	reply.OriginalProcessQueryKey = "sent-sampleFile"
	if err := s.Accept(s.Context, account, reply); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	if got := st.Runs[len(st.Runs)-1].Files; len(got) != 1 || got[0] != "notes" {
		t.Fatalf("quoted outbound artifact was not restored: %v", got)
	}
}

func TestDingTalkImageDownloadAndFollowup(t *testing.T) {
	for _, variant := range []string{"OSS HTTP link", "wrapped URL", "CDN redirect"} {
		t.Run(variant, func(t *testing.T) {
			a, s := newDingTalkTest(t)
			account, _, _ := s.Pair(t, "robot-image")
			if err := os.MkdirAll(filepath.Join(a.dataDir, "files"), 0700); err != nil {
				t.Fatal(err)
			}
			s.Client.HTTP.Transport = channeltest.Transport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v1.0/oauth2/accessToken":
					return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
				case "/v1.0/robot/messageFiles/download":
					var body object
					_ = json.NewDecoder(req.Body).Decode(&body)
					if str(body, "downloadCode") != "fixture-code" {
						t.Fatal("fallback download code used despite a valid primary code")
					}
					if variant == "OSS HTTP link" {
						return channeltest.Response(200, `{"downloadUrl":"http://dingding-file-zjk.oss-cn-zhangjiakou.aliyuncs.com/oss/a%2Bb?Expires=123&Signature=a%2Bb%3D"}`), nil
					}
					if variant == "wrapped URL" {
						return channeltest.Response(200, `{"data":{"downloadUrl":"https://static.dingtalk.com/photo"}}`), nil
					}
					return channeltest.Response(200, `{"downloadUrl":"https://down.dingtalk.com/media/photo"}`), nil
				case "/media/photo":
					resp := channeltest.Response(http.StatusFound, "")
					resp.Header.Set("Location", "https://static.dingtalk.com/photo?signature=fixture")
					return resp, nil
				case "/oss/a+b", "/photo":
					if variant == "OSS HTTP link" && (req.URL.Scheme != "https" || req.URL.RequestURI() != "/oss/a%2Bb?Expires=123&Signature=a%2Bb%3D") {
						t.Fatal("OSS link must use TLS and keep its signed path and query intact")
					}
					if req.Header.Get("x-acs-dingtalk-access-token") != "" || req.Header.Get("Referer") != "" {
						t.Fatal("credentials or signed redirect URL leaked to the CDN")
					}
					return channeltest.Response(200, "\x89PNG\r\n\x1a\nfixture"), nil
				default:
					t.Fatalf("unexpected request %s", req.URL.Path)
					return nil, context.Canceled
				}
			})
			first := channeltest.Message(account, "photo", false, "owner", "org", "")
			first.MsgType, first.Content = "picture", json.RawMessage(`{"downloadCode":"fixture-code","pictureDownloadCode":"alternate-code"}`)
			if err := s.Accept(s.Context, account, first); err != nil {
				t.Fatal(err)
			}
			s.PrepareMedia()
			st, _ := a.store.Snapshot()
			if r := st.Runs[0]; r.Status != "queued" || len(r.Files) != 1 || filepath.Ext(st.Files[0].Name) != ".png" {
				t.Fatalf("direct image failed to reach the Bot: status=%s, files=%d", r.Status, len(r.Files))
			}
			seen := 0
			a.execute = func(_ context.Context, in engineInput) (string, error) {
				if len(in.ImagePaths) != 1 || filepath.Ext(in.ImagePaths[0]) != ".png" {
					t.Fatal("Bot received no image input")
				}
				seen++
				return "Image seen", nil
			}
			a.process(s.Context, st.Runs[0])
			for _, followup := range []dingtalk.Message{
				channeltest.Message(account, "followup", false, "owner", "org", "What is in the image?"),
				channeltest.Message(account, "quoted", false, "owner", "org", "What does this show?"),
			} {
				if followup.ID == "quoted" {
					followup.OriginalMsgID = first.ID
				}
				if err := s.Accept(s.Context, account, followup); err != nil {
					t.Fatal(err)
				}
				st, _ := a.store.Snapshot()
				a.process(s.Context, st.Runs[len(st.Runs)-1])
			}
			if seen != 3 {
				t.Fatalf("expected three executions with images, got %d", seen)
			}
		})
	}
}
