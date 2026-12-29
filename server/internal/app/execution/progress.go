package execution

import (
	"slices"
	"sync"

	"yobo/server/internal/chat"
)

// Lives with one engine attempt. Snapshots include only the most recent steps,
// independently of reply streaming and durable tool evidence.
type runProgress struct {
	mu    sync.Mutex
	steps []chat.ProgressStep
}

func (p *runProgress) snapshot() []chat.ProgressStep {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.steps)
}

// New user-visible reply text supersedes earlier milestones. A worker's
// private output must never dismiss the progress shown in its conversation.
func (p *runProgress) resumeReply() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = slices.DeleteFunc(p.steps, func(step chat.ProgressStep) bool { return step.Status != "running" })
}

func (p *runProgress) update(id, kind, target, status string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.steps {
		if p.steps[i].ID == id {
			step := p.steps[i]
			if step.Status != "running" {
				return
			}
			if kind != "" && (kind != "tool" || step.Kind == "tool") {
				step.Kind = kind
			}
			if target != "" {
				step.Target = target
			}
			step.Status = status
			p.steps = append(slices.Delete(p.steps, i, i+1), step)
			return
		}
	}
	if kind == "" {
		return
	}
	if kind == "note" {
		p.steps = slices.DeleteFunc(p.steps, func(step chat.ProgressStep) bool { return step.Kind == "note" })
	}
	if len(p.steps) == 8 {
		drop := slices.IndexFunc(p.steps, func(step chat.ProgressStep) bool {
			return step.Kind != "note" && step.Status != "running"
		})
		if drop < 0 {
			drop = slices.IndexFunc(p.steps, func(step chat.ProgressStep) bool { return step.Kind != "note" })
		}
		p.steps = slices.Delete(p.steps, drop, drop+1)
	}
	p.steps = append(p.steps, chat.ProgressStep{ID: id, Kind: kind, Target: target, Status: status})
}
