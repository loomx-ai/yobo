package state

import (
	"strconv"
	"strings"
)

const timelinePositionDigits = 20

// Allocate in the order the local transcript displays. Known positions survive
// edits and deletions, and an inserted reply extends a position between neighbors.
func updateTimelinePositions(next *State) {
	prior := next.Sync.MessagePositions
	if len(next.Messages) == 0 {
		next.Sync.MessagePositions = nil
		return
	}
	rights := map[string]string{}
	nextKnown := map[string]string{}
	for i := len(next.Messages) - 1; i >= 0; i-- {
		m := next.Messages[i]
		if position := prior[m.ID]; position != "" {
			rights[m.ConversationID] = position
		} else if right := rights[m.ConversationID]; right != "" {
			nextKnown[m.ID] = right
		}
	}
	lefts := map[string]string{}
	positions := make(map[string]string, len(next.Messages))
	for _, m := range next.Messages {
		position := prior[m.ID]
		if position == "" {
			left := lefts[m.ConversationID]
			if right := nextKnown[m.ID]; right != "" {
				position = timelinePositionBetween(left, right)
			} else {
				var base uint64
				if left != "" {
					base, _ = strconv.ParseUint(left[:timelinePositionDigits], 10, 64)
				}
				digits := strconv.FormatUint(base+1, 10)
				position = strings.Repeat("0", timelinePositionDigits-len(digits)) + digits
			}
		}
		lefts[m.ConversationID], positions[m.ID] = position, position
	}
	next.Sync.MessagePositions = positions
}

func timelinePositionBetween(left, right string) string {
	var prefix strings.Builder
	for i := 0; ; i++ {
		low, high := byte('0'), byte('9')
		if i < len(left) {
			low = left[i]
		}
		if i < len(right) {
			high = right[i]
		}
		if high > low+1 {
			prefix.WriteByte(low + (high-low)/2)
			for prefix.Len() < timelinePositionDigits {
				prefix.WriteByte('0')
			}
			return prefix.String()
		}
		prefix.WriteByte(low)
		if low < high {
			// The prefix is now below the upper bound.
			right = ""
		}
	}
}
