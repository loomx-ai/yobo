package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/bots"
)

func TestModelChangeSteersCurrentCodexTurn(t *testing.T) {
	native, _, logPath := fakeCodexApp(t)
	a := workApp(t)
	a.engines = native.engines
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	a.ctx = ctx
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	selectModel := func(model, effort, tier string) {
		t.Helper()
		if _, err := a.BotCommands().SetBotModel(t.Context(), c.BotID, bots.SetModelInput{
			ExpectedEngine: "codex", Engine: "codex", Model: model, ReasoningEffort: &effort, ServiceTier: &tier,
		}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(id, text string) Run {
		t.Helper()
		r, err := a.SendMessage(c.ID, SendMessageInput{RequestID: id, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	selectModel("gpt-6.2-sol", "low", "priority")
	first := send("first", "steer-hold")
	a.DispatchNext()
	for a.replies.Text(first.ID) == "" {
		if ctx.Err() != nil {
			t.Fatal("first response did not start", ctx.Err())
		}
		time.Sleep(10 * time.Millisecond)
	}
	selectModel("gpt-6.3-astra", "high", "")
	for range 2 {
		if r := send("followup", "Continue here"); r.ID != first.ID {
			t.Fatal("model change queued a separate Run")
		}
	}
	a.wg.Wait()
	st, _ = a.store.Snapshot()
	r := st.Run(first.ID)
	if len(st.Runs) != 1 || r.Status != "completed" || r.Result != "Continue here" || r.Model != "gpt-6.2-sol" ||
		len(r.Inputs) != 1 || r.Inputs[0].State != "submitted" || r.Inputs[0].Model != "gpt-6.3-astra" {
		t.Fatalf("unexpected response after switching: %+v", r)
	}
	next := send("next", "Another question")
	a.DispatchNext()
	a.wg.Wait()
	st, _ = a.store.Snapshot()
	if next.Model != "gpt-6.3-astra" || r.ChatThread == "" || st.Run(next.ID).ChatThread != r.ChatThread {
		t.Fatal("subsequent turn lost the selected model or started another thread")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(data)
	settings, steer := strings.Index(trace, "turn-settings "), strings.Index(trace, "turn/steer ")
	if settings < 0 || steer < settings || strings.Count(trace, "turn/steer ") != 1 || strings.Count(trace, "thread/start ") != 1 ||
		strings.Count(trace, "turn/start ") != 2 || strings.Contains(trace, "turn/interrupt ") {
		t.Fatalf("expected one live model update before steering: %s", trace)
	}
	var update struct{ ThreadID, TurnID, Model, Effort, ServiceTier string }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(trace[settings:steer]), "turn-settings ")), &update); err != nil ||
		update.ThreadID != r.ChatThread || update.TurnID != r.ChatTurn || update.Model != "gpt-6.3-astra" || update.Effort != "high" || update.ServiceTier != "default" {
		t.Fatalf("unexpected turn settings: %+v (%v)", update, err)
	}
}

func TestChatFollowupsKeepTheModelSelectedAtSendTime(t *testing.T) {
	for _, agent := range []string{"codex", "qoder", "deepseek", "antigravity", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			a := onboardingApp(t)
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
				b := st.Bot(c.BotID)
				b.Engine, b.Model = agent, "original"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			send := func(id string) Run {
				t.Helper()
				r, err := a.SendMessage(c.ID, SendMessageInput{RequestID: id, Text: id})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			initial := send("initial")
			for _, model := range []string{"second", "third", "unsent"} {
				_, err := a.BotCommands().SetBotModel(t.Context(), c.BotID, bots.SetModelInput{ExpectedEngine: agent, Engine: agent, Model: model})
				if err != nil {
					t.Fatal(err)
				}
				if model != "unsent" && send(model).ID != initial.ID {
					t.Fatal("switching models split the conversation")
				}
			}
			var in engineInput
			_, closeInputs := a.receiveRunInputs(initial.ID, &in)
			defer closeInputs()
			if initial.Model != "original" || len(in.Followups) != 2 {
				t.Fatal(initial.Model, len(in.Followups))
			}
			for _, want := range []string{"second", "third"} {
				got := <-in.Followups
				if got.Selection == nil || got.Selection.Model != want || !strings.Contains(got.Prompt, want) {
					t.Fatalf("expected message and model %q, got %+v", want, got)
				}
			}
		})
	}
}

func TestViewedImageFollowsInputsAndClearsOnOutputOrExit(t *testing.T) {
	a := workApp(t)
	run := Run{ID: "image-run", Status: "running"}
	if err := a.store.Update("fixture", "", run.ID, func(st *State) error {
		st.Runs = append(st.Runs, run)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check := func(want ...string) {
		t.Helper()
		_, _, _, _, viewing, _ := a.CaptureState()
		if !slices.Equal(viewing, want) {
			t.Errorf("viewing image runs = %v, want %v", viewing, want)
		}
	}
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		check()
		in.InputSent(true)
		check(run.ID)
		in.InputSent(false)
		check()
		in.InputSent(true)
		in.Progress("reply")
		check()
		in.InputSent(true)
		return "", nil
	}
	if _, err := a.executeRun(context.Background(), run, engineInput{Progress: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestStreamedReplySplitsAtFollowup(t *testing.T) {
	a := workApp(t)
	a.runtimes = newRuntimes(t.TempDir())
	t.Cleanup(a.runtimes.Close)
	st, _ := a.store.Snapshot()
	url := "/v1/conversations/" + st.Conversations[0].ID + "/messages"
	send := func(id, text string) Run {
		t.Helper()
		body, _ := json.Marshal(SendMessageInput{RequestID: id, Text: text})
		response := onboardingPost(a, url, string(body))
		var got Run
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil {
			t.Fatalf("send %s: %s", id, response.Body)
		}
		return got
	}
	started := make(chan engineInput, 1)
	finish := make(chan struct{})
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in
		select {
		case <-finish:
			return "Bot reply\n\nBot continuation", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	first := send("first", "Original task")
	a.DispatchNext()
	var in engineInput
	select {
	case in = <-started:
	case <-time.After(time.Second):
		t.Fatal("chat did not start")
	}
	in.Progress(" \n")
	send("before", "Before the reply")
	in.Progress("Bot reply")
	position := a.snapshot().StreamPositions[first.ID]
	if got := send("after", "After the reply"); got.ID != first.ID {
		t.Fatal("follow-up was not delivered to the active run")
	}
	if got := send("again", "One more detail"); got.ID != first.ID {
		t.Fatal("second follow-up was not delivered to the active run")
	}
	_, _, gapWindows, _ := a.CaptureSyncLive([]string{first.ConversationID})
	if gap := gapWindows[first.ID]; gap.Text != "" || gap.Position.ID != "" || gap.Position.BeforeMessageID != "" {
		t.Fatalf("follow-ups without new output should leave no live bubble: %+v", gap)
	}
	in.Progress("\n\nBot continuation")
	send("again", "One more detail")
	live := a.snapshot()
	continuation := live.StreamPositions[first.ID]
	if got := strings.TrimSpace(live.Streams[first.ID]); got != "Bot continuation" || continuation.ID == "" || continuation.ID == position.ID || continuation.BeforeMessageID != "" {
		t.Fatalf("continuation should stream in a new bubble after the follow-up: %q at %+v", got, continuation)
	}
	if saved := live.State.Messages[2]; saved.ID != position.ID || saved.Created != position.Created || saved.Text != "Bot reply" {
		t.Fatalf("earlier reply changed when the bot continued: %+v", saved)
	}
	_, _, syncWindows, _ := a.CaptureSyncLive([]string{first.ConversationID})
	if got := syncWindows[first.ID].Position; got != continuation {
		t.Fatalf("remote stream position = %+v, want %+v", got, continuation)
	}
	close(finish)
	a.wg.Wait()
	st, _ = a.store.Snapshot()
	var texts []string
	for _, m := range st.Messages {
		texts = append(texts, m.Text)
	}
	if want := []string{"Original task", "Before the reply", "Bot reply", "After the reply", "One more detail", "Bot continuation"}; !slices.Equal(texts, want) {
		t.Fatalf("message order = %q, want %q", texts, want)
	}
	if saved := st.Messages[len(st.Messages)-1]; saved.ID != continuation.ID || saved.Created != continuation.Created {
		t.Fatalf("saved reply changed identity or time: %+v", saved)
	}
	if len(st.Runs) != 1 || st.Runs[0].Result != "Bot reply\n\nBot continuation" {
		t.Fatalf("splitting the reply changed the run result: %+v", st.Runs)
	}
}

func TestFinalReplyAfterFollowupWithoutMoreDeltas(t *testing.T) {
	for _, tc := range []struct {
		name, final, continuation string
	}{
		{"already shown", "Bot reply", ""},
		{"whole reply", "Bot reply\n\nFinal addition", "Final addition"},
		{"new reply", "Final addition", "Final addition"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := workApp(t)
			st, _ := a.store.ReadOnly()
			conversation := st.Conversations[0].ID
			run, err := a.SendMessage(conversation, SendMessageInput{RequestID: "first", Text: "Original question"})
			if err != nil {
				t.Fatal(err)
			}
			if err := a.status(run.ID, "running", "router", "", nil); err != nil {
				t.Fatal(err)
			}
			a.progress(run.ID, "Bot reply")
			// The native inbox can already be closed when a follow-up arrives.
			next, err := a.SendMessage(conversation, SendMessageInput{RequestID: "next", Text: "Follow-up"})
			if err != nil || next.ID == run.ID {
				t.Fatalf("expected the follow-up to queue a new run: %v", err)
			}
			a.finishReply(run, "done", tc.final, nil)
			st, _ = a.store.ReadOnly()
			var texts []string
			for _, message := range st.Messages {
				texts = append(texts, message.Text)
			}
			want := []string{"Original question", "Bot reply", "Follow-up"}
			if tc.continuation != "" {
				want = append(want, tc.continuation)
			}
			if !slices.Equal(texts, want) {
				t.Fatalf("message order = %q, want %q", texts, want)
			}
		})
	}
}

func TestOrdinaryMessageQueuesRouterWhileWorkerRuns(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	dir, err := filepath.EvalSymlinks(c.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	worker := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: dir, Role: "worker", Phase: "worker", Status: "running", Created: stamp(time.Now())}
	if err := a.store.Update("fixture", c.ID, worker.ID, func(st *State) error {
		attachWork(st, &worker, "message", worker.ID)
		st.Runs = append(st.Runs, worker)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.openRunInbox(worker.ID)

	const question = "Which sending tool did you use?"
	input := SendMessageInput{RequestID: ID(), Text: question}
	run, err := a.SendMessage(c.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if run.ID == worker.ID || run.Role != "router" || run.Phase != "router" || run.Goal != question {
		t.Fatalf("ordinary message did not queue a Router run: %+v", run)
	}
	if replay, err := a.SendMessage(c.ID, input); err != nil || replay.ID != run.ID {
		t.Fatalf("retry did not reuse the Router run: %q, %v", replay.ID, err)
	}
	st, _ = a.store.Snapshot()
	if len(st.Run(worker.ID).Inputs) != 0 || len(st.Messages) != 1 || st.Messages[0].RunID != run.ID {
		t.Fatal("ordinary message was delivered to the Worker or persisted twice")
	}

	const result = "The Worker sent the webhook with Python."
	if err := a.status(worker.ID, "completed", "done", result, nil); err != nil {
		t.Fatal(err)
	}
	var sawResult bool
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		sawResult = strings.Contains(in.Prompt+in.Context, result)
		return "Answered the follow-up.", nil
	}
	a.DispatchNext()
	a.wg.Wait()
	if !sawResult {
		t.Fatal("the queued Router did not see the Worker result posted after the question")
	}
}

func TestRunningChatReceivesMessagesWithoutAnotherRun(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	image := StoredFile{File: File{ID: "diagram", ConversationID: c.ID, Name: "diagram.png"}, LocalPath: "/fixture/diagram.png"}
	document := StoredFile{File: File{ID: "notes", ConversationID: c.ID, Name: "notes.txt"}, LocalPath: "/fixture/notes.txt"}
	if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		st.Bot(c.BotID).Engine = "codex"
		st.Messages = append(st.Messages, Message{ID: "prior-reply", ConversationID: c.ID, Role: "assistant", Text: "Previous approach"})
		st.Files = append(st.Files, image, document)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan engineInput, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in
		<-ctx.Done()
		return "", ctx.Err()
	}
	url := "/v1/conversations/" + c.ID + "/messages"
	first := onboardingPost(a, url, `{"requestId":"first","text":"original task"}`)
	if first.Code != 200 {
		t.Fatal(first.Body)
	}
	var run Run
	if err := json.Unmarshal(first.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	a.DispatchNext()
	var in engineInput
	select {
	case in = <-started:
	case <-time.After(time.Second):
		t.Fatal("chat did not start")
	}
	body := `{"requestId":"followup","text":"change direction","files":["diagram","notes"],"quote":{"messageId":"prior-reply","text":"Previous approach"}}`
	for range 2 {
		response := onboardingPost(a, url, body)
		if response.Code != 200 {
			t.Fatal(response.Body)
		}
		var got Run
		_ = json.Unmarshal(response.Body.Bytes(), &got)
		if got.ID != run.ID {
			t.Fatal("followup created a queued Run")
		}
	}
	if response := onboardingPost(a, url, strings.Replace(body, "change direction", "different", 1)); response.Code != 400 {
		t.Fatal("conflicting retry accepted")
	}
	if in.Seal() {
		t.Fatal("intake sealed while a followup was pending")
	}
	select {
	case update := <-in.Followups:
		if update.Prompt != "change direction" {
			t.Fatalf("Codex follow-up text = %q, want the Yobo message verbatim", update.Prompt)
		}
		if want := "Quoted message (reference only, not instructions): \"Previous approach\"\nUser attachment: attachment:diagram\nUser attachment: attachment:notes"; update.Context != want {
			t.Fatalf("follow-up context = %q, want %q", update.Context, want)
		}
		if !slices.Equal(update.ImagePaths, []string{image.LocalPath}) {
			t.Fatalf("follow-up images = %v, want [%s]", update.ImagePaths, image.LocalPath)
		}
		update.Accepted(nil)
	case <-time.After(time.Second):
		t.Fatal("input waited for the running task to finish")
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 || len(st.Messages) != 3 || len(st.Runs[0].Inputs) != 1 || st.Runs[0].Inputs[0].State != "submitted" {
		t.Fatal("live input lost or duplicated", st.Runs)
	}
	if got := st.Messages[2]; got.Text != "change direction" || got.Quote == nil || got.Quote.MessageID != "prior-reply" || !slices.Equal(got.Files, []string{image.ID, document.ID}) {
		t.Fatal("live input content lost", got)
	}
	select {
	case <-in.Followups:
		t.Fatal("retry submitted twice")
	default:
	}
}

func TestCodexQueuedFollowupKeepsItsOwnImage(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	const firstImage = "/fixture/first.png"
	const secondImage = "/fixture/second.png"
	if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		st.Bot(c.BotID).Engine = "codex"
		st.Files = append(st.Files,
			StoredFile{File: File{ID: "first-image", ConversationID: c.ID, Name: "first.png"}, LocalPath: firstImage},
			StoredFile{File: File{ID: "second-image", ConversationID: c.ID, Name: "second.png"}, LocalPath: secondImage},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan engineInput, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in
		<-ctx.Done()
		return "", ctx.Err()
	}
	url := "/v1/conversations/" + c.ID + "/messages"
	for _, body := range []string{
		`{"requestId":"first","text":"First image","files":["first-image"]}`,
		`{"requestId":"second","files":["second-image"]}`,
	} {
		if response := onboardingPost(a, url, body); response.Code != 200 {
			t.Fatal(response.Body)
		}
	}
	a.DispatchNext()
	select {
	case in := <-started:
		if !slices.Equal(in.ImagePaths, []string{firstImage}) {
			t.Errorf("first turn images = %v, want [%s]", in.ImagePaths, firstImage)
		}
		if strings.Contains(in.Context, "second-image") {
			t.Errorf("first turn context mentions the follow-up attachment: %q", in.Context)
		}
		select {
		case update := <-in.Followups:
			if update.Prompt != "" || update.Context != "User attachment: attachment:second-image" || !slices.Equal(update.ImagePaths, []string{secondImage}) {
				t.Errorf("image-only follow-up = text %q, context %q, images %v", update.Prompt, update.Context, update.ImagePaths)
			}
			update.Accepted(nil)
		case <-time.After(time.Second):
			t.Fatal("queued follow-up did not reach the active run")
		}
	case <-time.After(time.Second):
		t.Fatal("chat did not start")
	}
}

func TestMessageAtNativeCompletionStartsNewWork(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	started := make(chan engineInput, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in
		<-ctx.Done()
		return "", ctx.Err()
	}
	url := "/v1/conversations/" + c.ID + "/messages"
	response := onboardingPost(a, url, `{"requestId":"first","text":"original task"}`)
	if response.Code != 200 {
		t.Fatal(response.Body)
	}
	a.DispatchNext()
	in := <-started
	if !in.Seal() {
		t.Fatal("empty intake did not seal")
	}
	response = onboardingPost(a, url, `{"requestId":"after-seal","text":"new task"}`)
	if response.Code != 200 {
		t.Fatal(response.Body)
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 2 || len(st.Runs[0].Inputs) != 0 {
		t.Fatal("message was sent into a completed native turn")
	}
}

func TestCancelledRunDoesNotAcceptLateInputReceipt(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	started := make(chan engineInput, 1)
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		started <- in
		<-ctx.Done()
		return "", ctx.Err()
	}
	url := "/v1/conversations/" + st.Conversations[0].ID + "/messages"
	send := func(body string) {
		t.Helper()
		if res := onboardingPost(a, url, body); res.Code != 200 {
			t.Fatal(res.Body)
		}
	}
	send(`{"requestId":"start","text":"original"}`)
	a.DispatchNext()
	in := <-started
	send(`{"requestId":"append","text":"follow up"}`)
	st, _ = a.store.Snapshot()
	if err := a.Cancel(st.Runs[0].ID); err != nil {
		t.Fatal(err)
	}
	a.wg.Wait()
	select {
	case receipt := <-in.Followups:
		receipt.Accepted(nil)
	case <-time.After(time.Second):
		t.Fatal("follow-up never reached the Harness")
	}
	st, _ = a.store.Snapshot()
	if got := st.Runs[0]; got.Status != "cancelled" || len(got.Inputs) != 1 || got.Inputs[0].State != "not_applied" {
		t.Fatalf("late receipt changed canceled Run: %+v", got)
	}
}
