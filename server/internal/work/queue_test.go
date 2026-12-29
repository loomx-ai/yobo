package work

import "testing"

func TestNextKeepsFIFOWithinPriorityAndDoesNotStarveRoutines(t *testing.T) {
	queue := []Candidate{
		{RunIndex: 2, Background: true},
		{RunIndex: 5},
		{RunIndex: 7},
		{RunIndex: 9, Background: true},
	}
	for _, tc := range []struct {
		name       string
		queue      []Candidate
		before     int
		wantRun    int
		wantStreak int
	}{
		{"foreground cuts ahead of background", queue, 0, 5, 1},
		{"fifth foreground stays FIFO", queue, 4, 5, 5},
		{"routine gets the next available turn", queue, 5, 2, 0},
		{"no waiting chat", queue[:1], 1, 2, 0},
		{"no waiting routine", queue[1:3], 5, 5, 6},
		{"no eligible work", nil, 5, -1, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if run, streak := Next(tc.queue, tc.before); run != tc.wantRun || streak != tc.wantStreak {
				t.Fatalf("run=%d, streak=%d; want run=%d, streak=%d", run, streak, tc.wantRun, tc.wantStreak)
			}
		})
	}
}
