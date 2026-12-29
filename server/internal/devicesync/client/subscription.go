package client

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"yobo/server/internal/devicesync/internal/protocol"
)

const StreamScopes = 12

type Activity struct {
	Scope   string
	Pending int
}

// Reserve a slot for the shell and one for a foreground conversation.
func BackgroundScopes(bots map[string]Activity) []string {
	ranked := make([]Activity, 0, len(bots))
	for _, item := range bots {
		ranked = append(ranked, item)
	}
	slices.SortFunc(ranked, func(a, b Activity) int {
		if a.Pending != b.Pending {
			return cmp.Compare(b.Pending, a.Pending)
		}
		return cmp.Compare(a.Scope, b.Scope)
	})
	scopes := []string{}
	for _, item := range ranked {
		if !slices.Contains(scopes, item.Scope) {
			scopes = append(scopes, item.Scope)
		}
		if len(scopes) == StreamScopes-2 {
			break
		}
	}
	return scopes
}

func MergeLive(current *protocol.LiveFrame, next protocol.LiveFrame, snapshot bool) bool {
	if snapshot {
		*current = next
		return true
	}
	if next.LiveRevision != current.LiveRevision+1 || current.LiveRevision == 0 {
		return false
	}
	// Validate a whole revision before publishing any of its deltas.
	runs := slices.Clone(current.Runs)
	for _, delta := range next.Runs {
		index := slices.IndexFunc(runs, func(run protocol.LiveRun) bool { return run.RunID == delta.RunID })
		if index < 0 {
			return false
		}
		prior := runs[index]
		trim := delta.StartByte - prior.StartByte
		if prior.AttemptEpoch != delta.AttemptEpoch || trim < 0 || trim > len(prior.Text) ||
			delta.FromByte != prior.ThroughByte || delta.ThroughByte-delta.FromByte != len(delta.Text) {
			return false
		}
		delta.Text = prior.Text[trim:] + delta.Text
		delta.FromByte = delta.StartByte
		runs[index] = delta
	}
	current.Runs = runs
	current.LiveRevision = next.LiveRevision
	return true
}

func ReadEvents(body io.Reader, receive func(string, []byte) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 16<<10), protocol.MaxSendBufferBytes)
	var event, multipart string
	var index int
	var pending []byte
	for scanner.Scan() {
		line := scanner.Bytes()
		if name, ok := bytes.CutPrefix(line, []byte("event: ")); ok {
			event = string(name)
			continue
		}
		data, ok := bytes.CutPrefix(line, []byte("data: "))
		if !ok || event == "" {
			continue
		}
		name, partial := strings.CutSuffix(event, "_part")
		event = ""
		if partial {
			var part protocol.EventPart
			if json.Unmarshal(data, &part) != nil || part.Index != index || len(part.Data) == 0 ||
				len(part.Data) > protocol.MaxReplayBytes-len(pending) || (multipart != "" && multipart != name) {
				return protocol.ErrReset
			}
			multipart, index = name, index+1
			pending = append(pending, part.Data...)
			if !part.Final {
				continue
			}
			data, pending = pending, nil
			multipart, index = "", 0
		} else if multipart != "" {
			return protocol.ErrReset
		}
		if err := receive(name, data); err != nil {
			return err
		}
	}
	if multipart != "" {
		return protocol.ErrReset
	}
	return scanner.Err()
}
