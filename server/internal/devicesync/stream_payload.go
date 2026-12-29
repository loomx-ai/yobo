package devicesync

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

const (
	eventPartBytes       = 256 << 10
	eventPartFrameBytes  = (eventPartBytes+2)/3*4 + 64
	maxJSONFragmentBytes = 256 << 10
	jsonFragmentOverhead = 512
	jsonStringChunkBytes = 4 << 10
)

type streamPayload func(streamPayloadWriter) error

type streamPayloadWriter struct {
	write      func([]byte) error
	noteBuffer func(int)
	preflight  bool
}

func (w streamPayloadWriter) marshal(value any, stringBytes int, omitClose bool) error {
	// JSON can escape each input byte to six bytes. Leave room for the fixed fields.
	if stringBytes > (maxJSONFragmentBytes-jsonFragmentOverhead)/6 {
		return errSendBufferOverflow
	}
	data, err := json.Marshal(value)
	if err != nil {
		return errReset
	}
	if cap(data) > maxSendBufferBytes-eventPartBytes-eventPartFrameBytes {
		return errSendBufferOverflow
	}
	w.noteBuffer(cap(data))
	if omitClose {
		data = data[:len(data)-1]
	}
	return w.write(data)
}

func (w streamPayloadWriter) array(header any, headerStringBytes int, opening string, count int, item func(int) error) error {
	if err := w.marshal(header, headerStringBytes, true); err != nil {
		return err
	}
	if err := w.write([]byte(opening)); err != nil {
		return err
	}
	for i := range count {
		if i > 0 {
			if err := w.write([]byte(",")); err != nil {
				return err
			}
		}
		if err := item(i); err != nil {
			return err
		}
	}
	return w.write([]byte("]}"))
}

func (w streamPayloadWriter) stringValue(value string) error {
	if err := w.write([]byte(`"`)); err != nil {
		return err
	}
	for len(value) != 0 {
		end := min(len(value), jsonStringChunkBytes)
		// Preserve complete UTF-8 runes across chunks and let json.Marshal handle invalid bytes.
		if end < len(value) && !utf8.RuneStart(value[end]) {
			for start := end - 1; start > end-utf8.UTFMax; start-- {
				if utf8.RuneStart(value[start]) {
					if _, width := utf8.DecodeRuneInString(value[start:]); start+width > end {
						end = start
					}
					break
				}
			}
		}
		data, _ := json.Marshal(value[:end])
		w.noteBuffer(cap(data))
		if err := w.write(data[1 : len(data)-1]); err != nil {
			return err
		}
		value = value[end:]
	}
	return w.write([]byte(`"`))
}

func (b batch) writePayload(w streamPayloadWriter) error {
	header := struct {
		Scope     string            `json:"scope"`
		From      Cursor            `json:"fromCursor"`
		Through   Cursor            `json:"throughCursor"`
		BotGroups *state.SyncObject `json:"botGroups,omitempty"`
	}{b.Scope, b.From, b.Through, b.BotGroups}
	cursorStrings := func(c Cursor) int { return len(c.EnvironmentID) + len(c.DataEpoch) + len(c.Scope) }
	headerStrings := len(b.Scope) + cursorStrings(b.From) + cursorStrings(b.Through)
	if b.BotGroups != nil {
		headerStrings += len(b.BotGroups.Value)
	}
	return w.array(header, headerStrings, `,"changes":[`, len(b.Changes), func(i int) error {
		row := b.Changes[i]
		value := row.Value
		row.Value = nil
		stringBytes := len(row.Kind) + len(row.ID) + len(row.BotID) + len(row.ConversationID) + len(row.Position) + len(row.CommandID)
		if row.TextReference != nil {
			stringBytes += len(row.TextReference.Checksum) + len(row.TextReference.Snapshot)
		}
		// State and the message preview projection produce compact json.Marshal values.
		if w.preflight && len(value) != 0 && (bytes.IndexAny(value, "\r\n") >= 0 || !json.Valid(value)) {
			return errReset
		}
		if err := w.marshal(row, stringBytes, len(value) != 0); err != nil || len(value) == 0 {
			return err
		}
		if err := w.write([]byte(`,"value":`)); err != nil {
			return err
		}
		if err := w.write(value); err != nil {
			return err
		}
		return w.write([]byte("}"))
	})
}

type outgoingLiveFrame liveFrame

func (f outgoingLiveFrame) writePayload(w streamPayloadWriter) error {
	header := struct {
		Scope        string `json:"scope"`
		LiveRevision int64  `json:"liveRevision"`
	}{f.Scope, f.LiveRevision}
	return w.array(header, len(f.Scope), `,"runs":[`, len(f.Runs), func(i int) error {
		run := f.Runs[i]
		steps := run.Steps
		run.Steps = nil
		stringBytes := len(run.RunID) + len(run.ParentID) + len(run.AttemptEpoch) + len(run.Text) + len(run.Status) +
			len(run.Position.ID) + len(run.Position.Created) + len(run.Position.BeforeMessageID)
		if len(steps) == 0 {
			return w.marshal(run, stringBytes, false)
		}
		return w.array(run, stringBytes, `,"steps":[`, len(steps), func(i int) error {
			return w.progressStep(steps[i])
		})
	})
}

func (w streamPayloadWriter) progressStep(step chat.ProgressStep) error {
	header := struct {
		Kind   string `json:"kind"`
		Target string `json:"target,omitempty"`
		Status string `json:"status"`
	}{step.Kind, step.Target, step.Status}
	if err := w.marshal(header, len(step.Kind)+len(step.Target)+len(step.Status), true); err != nil {
		return err
	}
	if err := w.write([]byte(`,"id":`)); err != nil {
		return err
	}
	if err := w.stringValue(step.ID); err != nil {
		return err
	}
	return w.write([]byte("}"))
}

func (p streamPayload) size(limit int, noteBuffer func(int)) (int, error) {
	var size int
	err := p(streamPayloadWriter{
		write: func(data []byte) error {
			if len(data) > limit-size {
				return errReset
			}
			size += len(data)
			return nil
		},
		noteBuffer: noteBuffer,
		preflight:  true,
	})
	return size, err
}

func (p streamPayload) writeParts(size int, noteBuffer func(int), send func([]byte) error) error {
	// 256 KiB raw, its base64 frame, and one JSON fragment fit below the 1 MiB send limit.
	raw := make([]byte, 0, eventPartBytes)
	frame := make([]byte, 0, eventPartFrameBytes)
	bufferBytes := cap(raw) + cap(frame)
	noteBuffer(bufferBytes)
	var index int64
	err := p(streamPayloadWriter{
		write: func(data []byte) error {
			if len(data) > size {
				return errReset
			}
			for len(data) != 0 {
				take := min(cap(raw)-len(raw), len(data))
				raw = append(raw, data[:take]...)
				data, size = data[take:], size-take
				if len(raw) < cap(raw) && size != 0 {
					continue
				}
				frame = append(frame[:0], `{"index":`...)
				frame = strconv.AppendInt(frame, index, 10)
				frame = append(frame, `,"final":`...)
				frame = strconv.AppendBool(frame, size == 0)
				frame = append(frame, `,"data":"`...)
				frame = base64.StdEncoding.AppendEncode(frame, raw)
				frame = append(frame, `"}`...)
				if err := send(frame); err != nil {
					return err
				}
				raw = raw[:0]
				index++
			}
			return nil
		},
		noteBuffer: func(bytes int) { noteBuffer(bufferBytes + bytes) },
	})
	if err == nil && size != 0 {
		return errReset
	}
	return err
}
