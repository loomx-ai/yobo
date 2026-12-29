package devicesync

import (
	"encoding/json"
	"slices"
	"strings"

	"yobo/server/internal/routines"
	"yobo/server/internal/work"
)

// The Go input supplies field types. Variants describe which fields travel
// together on the wire, before any permission or current-state checks.
type PayloadVariant struct {
	Required, Optional []string
}

type PayloadContract struct {
	Input    any
	Variants []PayloadVariant
}

func (v PayloadVariant) NonEmpty(key string) bool {
	return slices.Contains(v.Required, key) && (strings.HasSuffix(key, "Id") || key == "attemptEpoch" || key == "workspaceRef")
}

func PayloadContracts() map[string]PayloadContract {
	keys := func(required, optional string) PayloadVariant {
		return PayloadVariant{strings.Fields(required), strings.Fields(optional)}
	}
	const message = "text workspaceRef"
	const options = "executionRevision files quote"
	return map[string]PayloadContract{
		"message.send": {sendInput{}, []PayloadVariant{
			keys(message, options),
			keys(message+" runId attemptEpoch", options),
			keys(message+" questionId", options),
			keys(message+" editMessageId executionRevision messageVersion tailVersion", "files quote"),
		}},
		"handoff.start": {sendInput{}, []PayloadVariant{
			keys(message+" handoffId", "executionRevision reviewedRecoveryId"),
		}},
		"work.answer":     {work.Input{}, []PayloadVariant{keys("questionId text", "")}},
		"routine.control": {routines.RoutineControlInput{}, []PayloadVariant{keys("action expectedVersion", "")}},
		"routine.patch": {routinePatchInput{}, []PayloadVariant{
			keys("name expectedNameRevision", ""),
			keys("instructions expectedInstructionRevision", ""),
			keys("name expectedNameRevision instructions expectedInstructionRevision", ""),
		}},
		"bot.group.rename": {groupRenameInput{}, []PayloadVariant{keys("name", "")}},
	}
}

var payloadContracts = PayloadContracts()

// encoding/json accepts null for scalars and cannot distinguish an omitted
// target from an empty one. Reject both before a targeted send can become a
// different operation. Keep typed decoding for nested and numeric fields.
func (input commandRequest) decodePayload(dst any) bool {
	var fields map[string]json.RawMessage
	if decode(input.Payload, dst) != nil || json.Unmarshal(input.Payload, &fields) != nil {
		return false
	}
	for _, v := range payloadContracts[input.Type].Variants {
		if v.matches(fields) {
			return true
		}
	}
	return false
}

func (v PayloadVariant) matches(fields map[string]json.RawMessage) bool {
	for _, key := range v.Required {
		if fields[key] == nil || v.NonEmpty(key) && string(fields[key]) == `""` {
			return false
		}
	}
	for key, value := range fields {
		if string(value) == "null" || !slices.Contains(v.Required, key) && !slices.Contains(v.Optional, key) {
			return false
		}
	}
	return true
}
