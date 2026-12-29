package execution

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

// Keep fixture, warm-up and sample counts stable across storage versions.
func TestHistoryMarkOneRead(t *testing.T) {
	for _, count := range []int{100, 1000, 10000} {
		for _, peer := range []bool{false, true} {
			t.Run(fmt.Sprintf("history_%d/peer_%t", count, peer), func(t *testing.T) {
				a := workApp(t)
				var conv string
				err := a.store.Update("fixture", "", "", func(st *state.State) error {
					conv = st.Conversations[0].ID
					st.Sync.Enabled = false
					st.Sync.PeerEnabled = peer
					st.Messages = nil
					for i := 0; i < count; i++ {
						st.Messages = append(st.Messages, chat.Message{ID: fmt.Sprintf("%032d", i), ConversationID: conv, Role: "assistant", Text: strings.Repeat("x", 256), Created: state.Now(), Unread: true})
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				var lat []time.Duration
				_, seq := a.store.ReadOnly()
				for i := 0; i < 13; i++ {
					input := chat.MarkMessagesReadInput{MessageIDs: []string{fmt.Sprintf("%032d", count-1-i)}}
					start := time.Now()
					err := a.MarkMessagesRead(conv, input)
					elapsed := time.Since(start)
					if err != nil {
						t.Fatal(err)
					}
					st, after := a.store.ReadOnly()
					if after != seq+1 || st.Messages[count-1-i].Unread {
						t.Fatal("write not committed")
					}
					seq = after
					if i >= 2 {
						lat = append(lat, elapsed)
					}
				}
				slices.Sort(lat)
				t.Logf("n=%d median=%v min=%v max=%v", len(lat), lat[len(lat)/2], lat[0], lat[len(lat)-1])
			})
		}
	}
}
