package execution

import (
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

const maxRunInputs = 20

type runInbox struct {
	progress     runProgress
	updates      chan engine.Followup
	sent         map[string]bool
	viewingImage atomic.Bool
}

// The dispatcher, message intake, and Harness sealing share Service.mu.
func (a *Service) openRunInbox(id string) *runInbox {
	if a.liveInputs == nil {
		a.liveInputs = map[string]*runInbox{}
	}
	if a.liveInputs[id] == nil {
		a.liveInputs[id] = &runInbox{updates: make(chan engine.Followup, maxRunInputs), sent: map[string]bool{}}
	}
	return a.liveInputs[id]
}

func (a *Service) closeRunInbox(id string) {
	delete(a.liveInputs, id)
}

func (a *Service) appendChatInput(st *state.State, botID, conversationID, workdir string, p chat.SendMessageInput, digest string, hasTargets bool) (*state.Run, error) {
	if p.EditMessageID != "" || hasTargets || p.QuestionID != "" || len(p.AppRefs) != 0 {
		return nil, nil
	}
	for i := range st.Runs {
		r := &st.Runs[i]
		if a.canAppendChatInput(r, botID, conversationID, workdir) {
			return r, appendRunInput(st, r, p, digest, "live_input")
		}
	}
	return nil, nil
}

func (a *Service) canAppendChatInput(r *state.Run, botID, conversationID, workdir string) bool {
	return r.Role == "router" && r.Phase == "router" && a.canAppendRunInput(r, botID, conversationID, workdir)
}

func (a *Service) canAppendRunInput(r *state.Run, botID, conversationID, workdir string) bool {
	return r.BotID == botID && r.ConversationID == conversationID && r.Workdir == workdir &&
		r.Role != "router_summary" && r.Source != "handoff" && r.Source != eventWorkSource && len(delegationTargets(*r)) == 0 &&
		!terminal(r.Status) && r.Status != "cancelling" && (r.Status == "queued" || a.liveInputs[r.ID] != nil)
}

func appendRunInput(st *state.State, r *state.Run, p chat.SendMessageInput, digest, source string) error {
	if len(r.Inputs) >= maxRunInputs {
		return errors.New("This work has reached its additional instruction limit.")
	}
	m := chat.Message{ID: state.ID(), ConversationID: r.ConversationID, RunID: r.ID, Role: "user", Text: p.Text, Files: p.Files, Mentions: p.Mentions, AppRefs: p.AppRefs, Source: source, Created: state.Now(), Quote: p.Quote}
	st.Messages = append(st.Messages, m)
	input := state.RunInput{RequestID: p.RequestID, Digest: digest, MessageID: m.ID, State: "pending"}
	// A queued or busy Router can receive several messages before the Harness
	// reads them. Capture each selection here, never at delivery time.
	if source == "live_input" && r.Role == "router" {
		if b := st.Bot(r.BotID); b != nil && b.Engine == r.Engine {
			input.Engine, input.Model = b.Engine, st.BotModel(*b)
			input.ReasoningEffort, input.ServiceTier = b.ReasoningEffort, b.ServiceTier
		}
	}
	r.Inputs = append(r.Inputs, input)
	r.Files = append(r.Files, p.Files...)
	r.Report, r.ReportError, r.Updated = nil, "", state.Now()
	return nil
}

// The caller holds mu through persistence and intake. Sealing the native turn
// takes the same lock, so a late message is either included or starts new work.
func (a *Service) pumpRunInputs(id string) {
	inbox := a.liveInputs[id]
	if inbox == nil {
		return
	}
	st, _ := a.store.Snapshot()
	r := st.Run(id)
	if r == nil || terminal(r.Status) || r.Status == "cancelling" {
		return
	}
	nativeChat := usesNativeChatInput(*r)
	for _, input := range r.Inputs {
		if input.State != "pending" || inbox.sent[input.RequestID] {
			continue
		}
		var update engine.Followup
		if input.Engine != "" && input.Engine == r.Engine {
			update.Selection = &engine.ModelSelection{Model: input.Model, ReasoningEffort: input.ReasoningEffort, ServiceTier: input.ServiceTier}
		}
		var routedInstruction string
		if strings.HasPrefix(input.RequestID, routerInstructionRoot) {
			if w := st.WorkItem(r.WorkItemID); w != nil {
				for _, instruction := range w.Inputs {
					if instruction.RequestID == input.RequestID {
						routedInstruction = "User follow-up for the current work:\n" + instruction.Text
						break
					}
				}
			}
			update.Prompt = routedInstruction
		}
		for _, m := range st.Messages {
			if m.ID != input.MessageID {
				continue
			}
			var references string
			for _, fid := range m.Files {
				references += "\nUser attachment: attachment:" + fid
				for _, f := range st.Files {
					if f.ID != fid {
						continue
					}
					switch strings.ToLower(filepath.Ext(f.Name)) {
					case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".ico", ".svg":
						update.ImagePaths = append(update.ImagePaths, f.LocalPath)
					}
					break
				}
			}
			if routedInstruction != "" {
				update.Prompt += references
			} else if nativeChat {
				update.Prompt = m.Text
				update.Context = strings.TrimPrefix(chat.WithQuote("", m.Quote)+references, "\n")
			} else {
				update.Prompt = "User follow-up for the current work:\n" + chat.WithQuote(m.Text, m.Quote) + references
			}
			break
		}
		requestID := input.RequestID
		update.Accepted = func(err error) {
			_ = a.store.Update("run.input", "", id, func(st *state.State) error {
				r := st.Run(id)
				if r == nil || terminal(r.Status) || r.Status == "cancelling" {
					return nil
				}
				for i := range r.Inputs {
					input := &r.Inputs[i]
					if input.RequestID != requestID || input.State != "pending" {
						continue
					}
					if err != nil {
						input.State, input.Error = "not_applied", err.Error()
						if errors.Is(err, engine.ErrModelUnavailable) {
							inbox.progress.update(input.MessageID, "model_change", "", "failed")
						}
						return nil
					}
					input.State = "submitted"
					if w := st.WorkItem(r.WorkItemID); w != nil {
						for i := range w.Inputs {
							if w.Inputs[i].RequestID == requestID {
								w.Inputs[i].State, w.Inputs[i].AppliedRunID = "included", id
							}
						}
					}
					// A report produced before the new input must not settle this work.
					r.Report, r.ReportError = nil, ""
					break
				}
				return nil
			})
		}
		inbox.sent[input.RequestID] = true
		inbox.updates <- update
	}
}

func (a *Service) receiveRunInputs(id string, in *engine.Input) (*runProgress, func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	inbox := a.openRunInbox(id)
	a.pumpRunInputs(id)
	in.Followups = inbox.updates
	in.InputSent = inbox.viewingImage.Store
	in.Seal = func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.pumpRunInputs(id)
		if len(inbox.updates) > 0 {
			return false
		}
		a.closeRunInbox(id)
		return true
	}
	return &inbox.progress, func() {
		a.mu.Lock()
		a.closeRunInbox(id)
		a.mu.Unlock()
	}
}
